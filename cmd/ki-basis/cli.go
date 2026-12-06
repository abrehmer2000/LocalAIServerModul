package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"
)

// cliApp holds what the client commands need, so tests can run them against a fake Zentrale.
type cliApp struct {
	conn        *cliConn
	in          io.Reader
	out, errOut io.Writer
	interactive bool // stdin is a terminal: show the prompt
	now         func() time.Time
	loadHint    time.Duration // how long a preload may take before "Modell wird geladen" appears
}

// cliCommand returns the handler of one of ls, ps, run, stop, pull.
func cliCommand(name string) func([]string) error {
	return func(args []string) error {
		flags := flag.NewFlagSet(name, flag.ContinueOnError)
		dir := flags.String("dir", "", "Datenverzeichnis der Zentrale (Standard: Dienstverzeichnis oder KI_BASIS_DIR)")
		yes := flags.Bool("yes", false, "pull: Rückfrage überspringen")
		file := flags.String("datei", "", "pull: genauer GGUF-Dateiname, wenn mehrere passen")
		pos, err := parseInterspersed(flags, args)
		if err != nil {
			return err
		}
		if err = checkCLIArgs(name, pos); err != nil {
			return err
		}
		conn, err := cliConnect(*dir, os.Getenv)
		if err != nil {
			return err
		}
		stat, _ := os.Stdin.Stat()
		app := &cliApp{conn: conn, in: os.Stdin, out: os.Stdout, errOut: os.Stderr, now: time.Now, loadHint: 500 * time.Millisecond,
			interactive: stat != nil && stat.Mode()&os.ModeCharDevice != 0}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		err = app.dispatch(ctx, name, pos, *yes, *file)
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr)
			return nil
		}
		return err
	}
}

func (a *cliApp) dispatch(ctx context.Context, name string, pos []string, yes bool, file string) error {
	switch name {
	case "ls":
		return a.list(ctx)
	case "ps":
		return a.processes(ctx)
	case "stop":
		return a.stop(ctx, pos[0])
	case "pull":
		return a.pull(ctx, pos[0], file, yes)
	}
	return a.run(ctx, pos[0], strings.Join(pos[1:], " "))
}

func checkCLIArgs(name string, pos []string) error {
	usage := map[string]string{"ls": "ki-basis ls", "ps": "ki-basis ps", "run": "ki-basis run <modell> [prompt]",
		"stop": "ki-basis stop <modell>", "pull": "ki-basis pull hf.co/<konto>/<repo>[:quant] [--yes] [--datei <name.gguf>]"}[name]
	switch {
	case (name == "ls" || name == "ps") && len(pos) != 0, (name == "stop" || name == "pull") && len(pos) != 1,
		name == "run" && len(pos) == 0:
		return errors.New("Aufruf: " + usage) //nolint:staticcheck // German usage line
	}
	return nil
}

// parseInterspersed lets flags follow the positional arguments ("pull hf.co/x/y --yes"), which package flag does not.
func parseInterspersed(flags *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return pos, nil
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

// run answers one prompt, or chats interactively when there is none.
func (a *cliApp) run(ctx context.Context, model, prompt string) error {
	if err := a.preload(ctx, model); err != nil {
		return err
	}
	if prompt != "" {
		_, err := a.chat(ctx, model, []chatMessage{{Role: "user", Content: prompt}})
		return err
	}
	var history []chatMessage
	lines := bufio.NewScanner(a.in)
	lines.Buffer(nil, 1<<20)
	for {
		if a.interactive {
			fmt.Fprint(a.out, ">>> ")
		}
		if !lines.Scan() {
			if a.interactive {
				fmt.Fprintln(a.out)
			}
			return lines.Err()
		}
		line := strings.TrimSpace(lines.Text())
		if line == "/bye" {
			return nil
		}
		if line == "" {
			continue
		}
		answer, err := a.chat(ctx, model, append(history, chatMessage{Role: "user", Content: line}))
		switch {
		case err == nil:
			history = append(history, chatMessage{Role: "user", Content: line}, chatMessage{Role: "assistant", Content: answer})
		case a.interactive && !errors.Is(err, context.Canceled):
			fmt.Fprintln(a.errOut, "Fehler:", err) // the chat goes on; the failed line is not part of the history
		default:
			return err
		}
	}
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

// chat streams one answer to a.out and returns its full text.
func (a *cliApp) chat(ctx context.Context, model string, messages []chatMessage) (string, error) {
	resp, err := a.conn.call(ctx, "POST", "/api/chat", map[string]any{"model": model, "messages": messages, "stream": true})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var answer strings.Builder
	dec := json.NewDecoder(resp.Body)
	for {
		var line struct {
			Message struct{ Content string } `json:"message"`
			Error   string                   `json:"error"`
			Done    bool                     `json:"done"`
		}
		if err = dec.Decode(&line); err != nil {
			if errors.Is(err, io.EOF) && answer.Len() > 0 {
				break
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", errors.New("die Antwort wurde unterbrochen")
		}
		if line.Error != "" {
			return "", &cliError{msg: line.Error}
		}
		answer.WriteString(line.Message.Content)
		fmt.Fprint(a.out, line.Message.Content)
		if line.Done {
			break
		}
	}
	fmt.Fprintln(a.out)
	return answer.String(), nil
}

// stop unloads a model (keep_alive 0). The Zentrale ignores it while a client's keep_alive still runs.
func (a *cliApp) stop(ctx context.Context, model string) error {
	body := map[string]any{"model": model, "keep_alive": 0, "stream": false}
	if err := a.conn.callJSON(ctx, "POST", "/api/generate", body, nil); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Entladen angefordert: %s\n", model)
	return nil
}
