package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"localaiserver/internal/config"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// userAccess is the per-user access file written by "ki-basis login", so the client commands need neither sudo
// nor environment variables.
type userAccess struct {
	URL    string `json:"url"`
	Key    string `json:"api_key"`
	CAFile string `json:"ca_file,omitempty"`
}

// userConfigDir is the configuration directory of the user. Under sudo it is the one of the calling user, so the
// file lands where that user will look for it. Tests replace it.
var userConfigDir = func() (string, error) {
	if u := sudoUser(); u != nil {
		if runtime.GOOS == "darwin" {
			return filepath.Join(u.HomeDir, "Library", "Application Support"), nil
		}
		return filepath.Join(u.HomeDir, ".config"), nil
	}
	return os.UserConfigDir()
}

// sudoUser is the user who started the command with sudo (nil without sudo).
func sudoUser() *user.User {
	name := os.Getenv("SUDO_USER")
	if name == "" || os.Geteuid() != 0 || name == "root" {
		return nil
	}
	u, err := user.Lookup(name)
	if err != nil {
		return nil
	}
	return u
}

func userAccessDir() (string, error) {
	base, err := userConfigDir()
	if err != nil {
		return "", fmt.Errorf("das Benutzerverzeichnis ist unbekannt: %w", err)
	}
	return filepath.Join(base, "ki-basis"), nil
}

// readUserAccess reads the per-user file. A missing file is no error; one that other users can read is refused,
// because it holds the API key.
func readUserAccess() (userAccess, error) {
	var a userAccess
	dir, err := userAccessDir()
	if err != nil {
		return a, nil // without a user directory there is simply no file
	}
	path := filepath.Join(dir, "access.json")
	info, err := os.Stat(path)
	if err != nil {
		return a, nil
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return a, fmt.Errorf("die Zugangsdatei %s ist für andere Benutzer lesbar (Rechte %04o) und wird nicht verwendet. "+
			"Setzen Sie die Rechte mit „chmod 600 %s“ oder melden Sie sich mit „ki-basis login“ neu an", path, info.Mode().Perm(), path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return a, fmt.Errorf("die Zugangsdatei %s ist nicht lesbar: %w", path, err)
	}
	if err = json.Unmarshal(raw, &a); err != nil {
		return userAccess{}, fmt.Errorf("die Zugangsdatei %s ist beschädigt. Mit „ki-basis login“ neu anlegen", path)
	}
	return a, nil
}

// chownToSudoUser gives the files to the user who ran sudo; Lchown never follows a link the user may have planted.
func chownToSudoUser(paths ...string) {
	u := sudoUser()
	if u == nil {
		return
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 != nil || err2 != nil {
		return
	}
	for _, p := range paths {
		if p != "" {
			_ = os.Lchown(p, uid, gid)
		}
	}
}

// loginEnv is what login needs from its surroundings, so tests can run it without a terminal.
type loginEnv struct {
	in          io.Reader
	out, errOut io.Writer
	getenv      func(string) string
}

type loginOpts struct {
	url, ca, dir string
	newKey       bool
}

const loginUsage = "ki-basis login [--url <https-url>] [--ca <datei>] [--neuer-schluessel]"

func loginCommand(args []string) error {
	flags := flag.NewFlagSet("login", flag.ContinueOnError)
	var opts loginOpts
	flags.StringVar(&opts.url, "url", "", "Adresse der Zentrale (https://host:port); ohne Angabe die lokale Zentrale")
	flags.StringVar(&opts.ca, "ca", "", "CA-Zertifikat der Zentrale (Datei)")
	flags.StringVar(&opts.dir, "dir", "", "Datenverzeichnis der lokalen Zentrale (Standard: Dienstverzeichnis oder KI_BASIS_DIR)")
	flags.BoolVar(&opts.newKey, "neuer-schluessel", false, "mit Administratorrechten einen neuen Benutzerschlüssel anlegen")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("Aufruf: " + loginUsage) //nolint:staticcheck // German usage line
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return doLogin(ctx, opts, loginEnv{in: os.Stdin, out: os.Stdout, errOut: os.Stderr, getenv: os.Getenv})
}

// doLogin checks the key against the Zentrale and only then stores it for the user.
func doLogin(ctx context.Context, opts loginOpts, env loginEnv) error {
	dir := firstNonEmpty(opts.dir, env.getenv("KI_BASIS_DIR"), defaultZentraleDir())
	acc := cliAccess{base: strings.TrimRight(opts.url, "/"), caPath: opts.ca, explicitURL: opts.url != "", explicitCA: opts.ca != ""}
	if acc.base == "" {
		acc.base = "https://" + localGatewayAddress(dir)
	} else if err := checkBaseURL(acc.base, env.errOut); err != nil {
		return err
	}
	if acc.caPath == "" {
		acc.caPath = filepath.Join(dir, "pki", "ca.crt")
	}
	var err error
	if opts.newKey {
		acc.key = readAdminKey(dir)
		if acc.key == "" {
			return fmt.Errorf("für --neuer-schluessel muss die Zugangsdatei in %s lesbar sein: starten Sie den Befehl %s", dir, elevateHint())
		}
		if acc.key, err = createUserKey(ctx, acc, env.getenv); err != nil {
			return err
		}
		fmt.Fprintln(env.out, "Neuer Benutzerschlüssel angelegt (ohne Administratorrechte).")
	} else if acc.key, err = promptKey(env.in, env.out); err != nil {
		return err
	}
	conn, err := acc.connect()
	if err != nil {
		return err
	}
	if err = conn.callJSON(ctx, "GET", "/v1/models", nil, nil); err != nil {
		return fmt.Errorf("der Schlüssel wurde nicht gespeichert, die Prüfung bei %s schlug fehl: %w", acc.base, err)
	}
	target, err := userAccessDir()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	access := userAccess{URL: acc.base, Key: acc.key}
	if raw, rerr := os.ReadFile(acc.caPath); rerr == nil {
		access.CAFile = filepath.Join(target, "ca.pem")
		if err = writePrivate(access.CAFile, raw); err != nil {
			return err
		}
	}
	raw, _ := json.MarshalIndent(access, "", "  ")
	path := filepath.Join(target, "access.json")
	if err = writePrivate(path, raw); err != nil {
		return err
	}
	chownToSudoUser(target, path, access.CAFile)
	fmt.Fprintf(env.out, "Angemeldet bei %s. Zugangsdaten gespeichert in %s\n", acc.base, path)
	if runtime.GOOS != "windows" && os.Geteuid() == 0 && sudoUser() == nil {
		fmt.Fprintln(env.out, "Hinweis: Sie sind als root angemeldet, die Datei gilt nur für root.")
	}
	return nil
}

// createUserKey asks the Zentrale for a new key of an ordinary user (never an administrator).
func createUserKey(ctx context.Context, admin cliAccess, getenv func(string) string) (string, error) {
	conn, err := admin.connect()
	if err != nil {
		return "", err
	}
	owner := firstNonEmpty(getenv("SUDO_USER"), getenv("USER"), getenv("USERNAME"))
	if !config.ValidID(owner) {
		owner = "cli-benutzer"
	}
	var created struct {
		Key string `json:"key"`
	}
	if err = conn.callJSON(ctx, "POST", "/admin/keys", map[string]any{"owner": owner, "admin": false}, &created); err != nil {
		return "", err
	}
	return created.Key, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// promptKey reads the API key without echo where the terminal allows it (stty on Unix; no new dependency).
func promptKey(in io.Reader, out io.Writer) (string, error) {
	fmt.Fprint(out, "API-Schlüssel (Dashboard, Bereich „API-Schlüssel“): ")
	if f, ok := in.(*os.File); ok {
		if stat, err := f.Stat(); err == nil && stat.Mode()&os.ModeCharDevice != 0 {
			if restore := muteEcho(f); restore != nil {
				defer restore()
			} else {
				fmt.Fprint(out, "\n(Hinweis: Die Eingabe wird angezeigt.) ")
			}
		}
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	fmt.Fprintln(out)
	key := strings.TrimSpace(line)
	if key == "" {
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return "", errors.New("kein API-Schlüssel eingegeben")
	}
	return key, nil
}

// muteEcho switches the echo of the terminal off and returns how to switch it on again (nil if that is impossible).
func muteEcho(tty *os.File) func() {
	if runtime.GOOS == "windows" {
		return nil
	}
	stty := func(arg string) error {
		cmd := exec.Command("stty", arg)
		cmd.Stdin = tty
		return cmd.Run()
	}
	if stty("-echo") != nil {
		return nil
	}
	return func() { _ = stty("echo") }
}

// logoutCommand deletes the per-user access file and the CA copy beside it.
func logoutCommand(args []string) error {
	flags := flag.NewFlagSet("logout", flag.ContinueOnError)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("Aufruf: ki-basis logout") //nolint:staticcheck // German usage line
	}
	return doLogout(os.Stdout)
}

func doLogout(out io.Writer) error {
	dir, err := userAccessDir()
	if err != nil {
		return err
	}
	removed := false
	for _, name := range []string{"access.json", "ca.pem"} {
		err = os.Remove(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		removed = removed || err == nil
	}
	if !removed {
		fmt.Fprintln(out, "Es waren keine gespeicherten Zugangsdaten vorhanden.")
		return nil
	}
	fmt.Fprintln(out, "Zugangsdaten gelöscht:", dir)
	return nil
}

const envUsage = "ki-basis env [--shell bash|powershell|cmd]"

func envCommand(args []string) error {
	flags := flag.NewFlagSet("env", flag.ContinueOnError)
	shell := flags.String("shell", defaultShell(), "bash, powershell oder cmd")
	dir := flags.String("dir", "", "Datenverzeichnis der Zentrale (Standard: Dienstverzeichnis oder KI_BASIS_DIR)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("Aufruf: " + envUsage) //nolint:staticcheck // German usage line
	}
	acc, err := resolveAccess(*dir, os.Getenv, os.Stderr)
	if err != nil {
		return err
	}
	text, err := envLines(acc, *shell)
	if err != nil {
		return err
	}
	fmt.Print(text)
	return nil
}

func defaultShell() string {
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	return "bash"
}

// envLines are the lines that make OpenAI and Ollama clients (editors, agent tools) use the Zentrale.
func envLines(acc cliAccess, shell string) (string, error) {
	vars := [][2]string{{"OPENAI_BASE_URL", acc.base + "/v1"}, {"OPENAI_API_KEY", acc.key}, {"OLLAMA_HOST", acc.base}}
	if _, err := os.Stat(acc.caPath); err == nil {
		vars = append(vars, [2]string{"SSL_CERT_FILE", acc.caPath}, [2]string{"NODE_EXTRA_CA_CERTS", acc.caPath})
	}
	var b strings.Builder
	for _, v := range vars {
		switch shell {
		case "bash":
			fmt.Fprintf(&b, "export %s='%s'\n", v[0], strings.ReplaceAll(v[1], "'", `'\''`))
		case "powershell":
			fmt.Fprintf(&b, "$env:%s = '%s'\n", v[0], strings.ReplaceAll(v[1], "'", "''"))
		case "cmd":
			fmt.Fprintf(&b, "set %s=%s\n", v[0], v[1])
		default:
			return "", fmt.Errorf("unbekannte Shell „%s“ (erlaubt: bash, powershell, cmd)", shell)
		}
	}
	return b.String(), nil
}
