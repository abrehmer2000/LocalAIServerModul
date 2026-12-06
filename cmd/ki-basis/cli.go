package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"localaiserver/internal/catalog"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// cliApp holds what the client commands need, so tests can run them against a fake Zentrale.
type cliApp struct {
	conn        *cliConn
	in          io.Reader
	inBuf       *bufio.Reader // shared by all questions, so piped answers are not lost between them
	out, errOut io.Writer
	interactive bool           // stdin is a terminal: show the prompt and chat
	sigs        chan os.Signal // Ctrl+C; injectable for tests
	now         func() time.Time
	loadHint    time.Duration // how long a preload may take before "Modell wird geladen" appears
	pollEvery   time.Duration // how often pull asks for the deploy status
	stallLimit  time.Duration // how long pull waits without progress (0: defaultStallLimit)
}

// cliOpts are the flags of the commands; each command accepts only its own.
type cliOpts struct {
	yes, licenseOK, approveOnly bool
	file, device                string
}

// maxStdinPrompt bounds a prompt that is piped in.
const maxStdinPrompt = 16 << 20

// cliCommand returns the handler of one of ls, ps, run, stop, pull, rm, show.
func cliCommand(name string) func([]string) error {
	return func(args []string) error {
		flags := flag.NewFlagSet(name, flag.ContinueOnError)
		var opts cliOpts
		dir := flags.String("dir", "", "Datenverzeichnis der Zentrale (Standard: Dienstverzeichnis oder KI_BASIS_DIR)")
		if name == "pull" || name == "rm" {
			flags.BoolVar(&opts.yes, "yes", false, "Rückfrage überspringen")
		}
		if name == "pull" {
			flags.StringVar(&opts.file, "datei", "", "genauer GGUF-Dateiname, wenn mehrere passen")
			flags.BoolVar(&opts.licenseOK, "lizenz-unbekannt-ok", false, "auch ein Modell mit unbekannter Lizenz freigeben")
			flags.StringVar(&opts.device, "geraet", "", "Server, auf dem das Modell bereitgestellt wird (bei mehreren Servern)")
			flags.BoolVar(&opts.approveOnly, "nur-freigeben", false, "nur freigeben, nicht bereitstellen")
		}
		pos, err := parseInterspersed(flags, args)
		if err != nil {
			return err
		}
		if err = checkCLIArgs(name, pos); err != nil {
			return err
		}
		conn, err := cliConnect(*dir, os.Getenv, os.Stderr)
		if err != nil {
			return err
		}
		stat, _ := os.Stdin.Stat()
		app := &cliApp{conn: conn, in: os.Stdin, out: os.Stdout, errOut: os.Stderr, now: time.Now, loadHint: 500 * time.Millisecond,
			pollEvery:   time.Second,
			interactive: stat != nil && stat.Mode()&os.ModeCharDevice != 0, sigs: make(chan os.Signal, 1)}
		signal.Notify(app.sigs, os.Interrupt)
		defer signal.Stop(app.sigs)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if name != "run" { // run handles Ctrl+C itself: it ends one answer, not the session
			go func() {
				select {
				case <-app.sigs:
					cancel()
				case <-ctx.Done():
				}
			}()
		}
		err = app.dispatch(ctx, name, pos, opts)
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr)
			return nil
		}
		return err
	}
}

func (a *cliApp) dispatch(ctx context.Context, name string, pos []string, opts cliOpts) error {
	switch name {
	case "ls":
		return a.list(ctx)
	case "ps":
		return a.processes(ctx)
	case "stop":
		return a.stop(ctx, pos[0])
	case "pull":
		return a.pull(ctx, pos[0], opts)
	case "rm":
		return a.remove(ctx, pos[0], opts.yes)
	case "show":
		return a.show(ctx, pos[0])
	}
	return a.run(ctx, pos[0], strings.Join(pos[1:], " "))
}

func checkCLIArgs(name string, pos []string) error {
	usage := map[string]string{"ls": "ki-basis ls", "ps": "ki-basis ps",
		"run":  "ki-basis run <modell> [prompt]  (ein Prompt mit führendem „-“ nach „--“, z. B. run m -- \"-1 plus 1\")",
		"stop": "ki-basis stop <modell>", "show": "ki-basis show <modell>", "rm": "ki-basis rm <modellname> [--yes]",
		"pull": "ki-basis pull <katalogmodell>|hf.co/<konto>/<repo>[:quant] [--yes] [--geraet <server>] [--nur-freigeben] " +
			"[--datei <name.gguf>] [--lizenz-unbekannt-ok]"}[name]
	switch {
	case (name == "ls" || name == "ps") && len(pos) != 0, slices.Contains([]string{"stop", "pull", "rm", "show"}, name) && len(pos) != 1,
		name == "run" && len(pos) == 0:
		return errors.New("Aufruf: " + usage) //nolint:staticcheck // German usage line
	}
	return nil
}

// parseInterspersed lets flags follow the positional arguments ("pull hf.co/x/y --yes"), which package flag does not.
// Everything after "--" is positional, so a prompt may start with "-".
func parseInterspersed(flags *flag.FlagSet, args []string) ([]string, error) {
	var rest []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, rest = args[:i], args[i+1:]
	}
	var pos []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return append(pos, rest...), nil
		}
		pos = append(pos, flags.Arg(0))
		args = flags.Args()[1:]
	}
}

type modelList struct {
	Models []struct {
		Name      string `json:"name"`
		Size      int64  `json:"size"`
		ExpiresAt string `json:"expires_at"`
	} `json:"models"`
}

func (a *cliApp) table(rows [][]string) {
	w := tabwriter.NewWriter(a.out, 0, 0, 3, ' ', 0)
	for _, r := range rows {
		fmt.Fprintln(w, strings.Join(r, "\t"))
	}
	_ = w.Flush()
}

// list shows the served models. /api/tags knows no size, so it comes from /api/ps for loaded models.
func (a *cliApp) list(ctx context.Context) error {
	var tags, loaded modelList
	if err := a.conn.callJSON(ctx, "GET", "/api/tags", nil, &tags); err != nil {
		return err
	}
	if err := a.conn.callJSON(ctx, "GET", "/api/ps", nil, &loaded); err != nil {
		return err
	}
	if len(tags.Models) == 0 {
		fmt.Fprintln(a.out, "Keine Modelle bereit. Modelle werden im Dashboard hinzugefügt.")
		return nil
	}
	sizes := map[string]int64{}
	for _, m := range loaded.Models {
		sizes[m.Name] = m.Size
	}
	rows := [][]string{{"NAME", "GRÖSSE", "STATUS"}}
	for _, m := range tags.Models {
		size, status := "-", "Bereitschaft"
		if s, ok := sizes[m.Name]; ok {
			size, status = humanSize(s), "bereit"
		}
		rows = append(rows, []string{m.Name, size, status})
	}
	a.table(rows)
	return nil
}

// processes shows the loaded models like `ollama ps`.
func (a *cliApp) processes(ctx context.Context) error {
	var loaded modelList
	if err := a.conn.callJSON(ctx, "GET", "/api/ps", nil, &loaded); err != nil {
		return err
	}
	if len(loaded.Models) == 0 {
		fmt.Fprintln(a.out, "Kein Modell geladen.")
		return nil
	}
	rows := [][]string{{"NAME", "GRÖSSE", "ENTLÄDT UM"}}
	for _, m := range loaded.Models {
		rows = append(rows, []string{m.Name, humanSize(m.Size), a.unloadText(m.ExpiresAt)})
	}
	a.table(rows)
	return nil
}

// unloadText is the planned unload time; the gateway reports year 2099 for "stays loaded".
func (a *cliApp) unloadText(expires string) string {
	t, err := time.Parse(time.RFC3339, expires)
	if err != nil {
		return "-"
	}
	if t.Year() >= 2099 {
		return "bleibt geladen"
	}
	d := t.Sub(a.now())
	switch {
	case d <= 0:
		return "gleich"
	case d < time.Minute:
		return "in <1 Min."
	case d < time.Hour:
		return fmt.Sprintf("in %d Min.", int(d.Minutes()))
	}
	return fmt.Sprintf("in %d Std. %d Min.", int(d.Hours()), int(d.Minutes())%60)
}

// humanSize prints decimal units with a German decimal comma, like Ollama's sizes.
func humanSize(n int64) string {
	switch {
	case n >= 1e9:
		return strings.Replace(fmt.Sprintf("%.1f GB", float64(n)/1e9), ".", ",", 1)
	case n >= 1e6:
		return fmt.Sprintf("%d MB", n/1e6)
	case n > 0:
		return fmt.Sprintf("%d KB", n/1e3)
	}
	return "-"
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// interruptible runs f with a context that Ctrl+C cancels, so it ends one answer (or load) and not the session.
func (a *cliApp) interruptible(ctx context.Context, f func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-a.sigs:
			cancel()
		case <-done:
		}
	}()
	return f(ctx)
}

// run answers one prompt, or chats interactively when there is none. Like Ollama, input that is not a terminal is
// one prompt: the whole of stdin, appended to a prompt given as argument.
func (a *cliApp) run(ctx context.Context, model, prompt string) error {
	if !a.interactive {
		raw, err := io.ReadAll(io.LimitReader(a.in, maxStdinPrompt))
		if err != nil {
			return err
		}
		if piped := strings.TrimRight(string(raw), "\r\n"); strings.TrimSpace(piped) != "" {
			prompt = strings.TrimSpace(prompt + "\n\n" + piped)
		}
		if prompt == "" {
			return errors.New("kein Prompt: als Argument angeben oder über die Standardeingabe senden")
		}
	}
	if err := a.interruptible(ctx, func(c context.Context) error { return a.preload(c, model) }); err != nil {
		return err
	}
	if prompt != "" {
		return a.interruptible(ctx, func(c context.Context) error {
			_, err := a.chat(c, model, []chatMessage{{Role: "user", Content: prompt}})
			return err
		})
	}
	return a.chatSession(ctx, model)
}

// chatSession is the interactive chat. Ctrl+C ends the running answer; at the prompt it only shows how to leave, like Ollama.
func (a *cliApp) chatSession(ctx context.Context, model string) error {
	lines, stopReading, scanErr := a.readLines()
	defer stopReading()
	var history []chatMessage
	for {
		text, end := a.nextInput(lines)
		if end {
			fmt.Fprintln(a.out)
			return *scanErr
		}
		if text == "/bye" {
			return nil
		}
		if text == "" {
			continue
		}
		messages := append(slices.Clone(history), chatMessage{Role: "user", Content: text})
		var answer string
		err := a.interruptible(ctx, func(c context.Context) (err error) {
			answer, err = a.chat(c, model, messages)
			return err
		})
		switch {
		case err == nil:
			history = append(messages, chatMessage{Role: "assistant", Content: answer})
		case errors.Is(err, context.Canceled) && ctx.Err() == nil: // Ctrl+C: only this answer ends, it is not kept
		case errors.Is(err, context.Canceled):
			return err
		default:
			fmt.Fprintln(a.errOut, "Fehler:", err) // the chat goes on; the failed line is not part of the history
		}
	}
}

// readLines delivers the lines of a.in on a channel, so waiting for input can be interrupted by Ctrl+C.
// The error is valid once the channel is closed.
func (a *cliApp) readLines() (lines <-chan string, stop func(), scanErr *error) {
	ch, quit, failed := make(chan string), make(chan struct{}), new(error)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(a.in)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			select {
			case ch <- sc.Text():
			case <-quit:
				return
			}
		}
		*failed = sc.Err()
	}()
	return ch, func() { close(quit) }, failed
}

// wait takes the next line; ok is false at the end of the input or after Ctrl+C (interrupted).
func (a *cliApp) wait(lines <-chan string) (line string, ok, interrupted bool) {
	select {
	case line, ok = <-lines:
		return line, ok, false
	case <-a.sigs:
		return "", false, true
	}
}

// nextInput reads one input: a line, or a block between """ and """ like in Ollama. end is true at the end of the
// input; Ctrl+C on the prompt or inside a block drops the input and shows how to leave.
func (a *cliApp) nextInput(lines <-chan string) (text string, end bool) {
	if a.interactive {
		fmt.Fprint(a.out, ">>> ")
	}
	line, ok, interrupted := a.wait(lines)
	if interrupted {
		fmt.Fprintln(a.out, "\nZum Beenden /bye oder Strg+D.")
		return "", false
	}
	if !ok {
		return "", true
	}
	line = strings.TrimSpace(line)
	rest, block := strings.CutPrefix(line, `"""`)
	if !block {
		return line, false
	}
	parts := []string{rest}
	for {
		before, closed := strings.CutSuffix(strings.TrimRight(parts[len(parts)-1], " \t"), `"""`)
		if closed {
			parts[len(parts)-1] = before
			break
		}
		if a.interactive {
			fmt.Fprint(a.out, "... ")
		}
		next, more, interrupted := a.wait(lines)
		if interrupted {
			fmt.Fprintln(a.out)
			return "", false
		}
		if !more {
			break
		}
		parts = append(parts, next)
	}
	return strings.TrimSpace(strings.Join(parts, "\n")), false
}

// preload sends the empty request that loads an on-demand model; it answers when the model is ready.
func (a *cliApp) preload(ctx context.Context, model string) error {
	shown := make(chan struct{})
	timer := time.AfterFunc(a.loadHint, func() {
		fmt.Fprintln(a.errOut, "Modell wird geladen …")
		close(shown)
	})
	err := a.conn.callJSON(ctx, "POST", "/api/generate", map[string]any{"model": model, "stream": false}, nil)
	if !timer.Stop() {
		<-shown
	}
	return err
}

// chat streams one answer to a.out and returns its full text. Only a stream that ends with done counts as an answer.
func (a *cliApp) chat(ctx context.Context, model string, messages []chatMessage) (string, error) {
	resp, err := a.conn.call(ctx, "POST", "/api/chat", map[string]any{"model": model, "messages": messages, "stream": true})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var answer strings.Builder
	dec := json.NewDecoder(resp.Body)
	for done := false; !done; {
		var line struct {
			Message struct{ Content string } `json:"message"`
			Error   string                   `json:"error"`
			Done    bool                     `json:"done"`
		}
		if err = dec.Decode(&line); err != nil {
			fmt.Fprintln(a.out)
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", errors.New("die Antwort wurde unterbrochen")
		}
		if line.Error != "" {
			fmt.Fprintln(a.out)
			if ctx.Err() != nil { // the Zentrale answers our own Ctrl+C with an error frame; it is no failure
				return "", ctx.Err()
			}
			return "", &cliError{msg: line.Error}
		}
		answer.WriteString(line.Message.Content)
		fmt.Fprint(a.out, line.Message.Content)
		done = line.Done
	}
	fmt.Fprintln(a.out)
	return answer.String(), nil
}

// stop unloads a model (keep_alive 0) and reports what the Zentrale did: it keeps a model that others use or that a
// client's keep_alive holds.
func (a *cliApp) stop(ctx context.Context, model string) error {
	var answer struct {
		Unload string `json:"ki_unload"`
	}
	body := map[string]any{"model": model, "keep_alive": 0, "stream": false}
	if err := a.conn.callJSON(ctx, "POST", "/api/generate", body, &answer); err != nil {
		return err
	}
	text := map[string]string{
		"unloaded":           "Entladen: %s",
		"in_use_by_others":   "%s bleibt geladen: andere nutzen es gerade.",
		"ignored_keep_alive": "%s bleibt geladen: keep_alive ist aktiv.",
		"rate_limited":       "Bitte kurz warten (Begrenzung): %s wurde gerade erst angefragt.",
		"not_loaded":         "%s war nicht geladen.",
	}[answer.Unload]
	if text == "" { // an older Zentrale reports no result
		text = "Entladen angefordert: %s"
	}
	fmt.Fprintf(a.out, text+"\n", model)
	return nil
}

// remove takes a library model out of the catalog (administrator).
func (a *cliApp) remove(ctx context.Context, alias string, yes bool) error {
	if !yes && !a.confirm(ctx, fmt.Sprintf("Modell „%s“ aus der Bibliothek entfernen? [j/N] ", alias)) {
		return errors.New("abgebrochen, nichts entfernt")
	}
	err := a.conn.callJSON(ctx, "DELETE", "/admin/hub/"+url.PathEscape(alias), nil, nil)
	var api *cliError
	if errors.As(err, &api) && len(api.usedBy) > 0 {
		fmt.Fprintln(a.errOut, "Verwendet von:\n  "+strings.Join(api.usedBy, "\n  "))
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Entfernt: %s\n", alias)
	return nil
}

// show prints what the Zentrale knows about a model: the served data of /api/show and, for administrators, its
// catalog entry (source, repository, file, commit and SHA-256).
func (a *cliApp) show(ctx context.Context, model string) error {
	var info struct {
		Capabilities []string       `json:"capabilities"`
		ModelInfo    map[string]any `json:"model_info"`
	}
	if err := a.conn.callJSON(ctx, "POST", "/api/show", map[string]string{"model": model}, &info); err != nil {
		return err
	}
	var overview struct {
		Catalog []catalog.Profile `json:"catalog"`
	}
	_ = a.conn.callJSON(ctx, "GET", "/admin/overview", nil, &overview) // without an admin key only the served data is known
	rows := [][]string{{"Name:", model}}
	alias := strings.TrimSuffix(model, ":latest")
	for _, p := range overview.Catalog {
		if p.Alias != alias {
			continue
		}
		source := "Katalog"
		if p.Source == catalog.HubSource {
			source = "Bibliothek (Hugging Face)"
		}
		rows = append(rows, []string{"Quelle:", source}, []string{"Repository:", p.Repository}, []string{"Datei:", p.Filename},
			[]string{"Quantisierung:", p.Quantization}, []string{"Commit:", p.Commit}, []string{"SHA-256:", p.SHA256},
			[]string{"Lizenz:", p.License})
		if p.MinRAMBytes > 0 {
			rows = append(rows, []string{"Speicherbedarf:", "ab " + humanSize(int64(p.MinRAMBytes)) + " RAM"})
		}
	}
	if n, ok := info.ModelInfo["general.context_length"].(float64); ok {
		rows = append(rows, []string{"Kontext:", fmt.Sprintf("%d Token je Platz", int(n))})
	}
	if len(info.Capabilities) > 0 {
		rows = append(rows, []string{"Fähigkeiten:", strings.Join(info.Capabilities, ", ")})
	}
	for i, r := range rows { // empty values (unpinned entries) are left out
		if r[1] == "" {
			rows[i] = nil
		}
	}
	a.table(slices.DeleteFunc(rows, func(r []string) bool { return r == nil }))
	return nil
}
