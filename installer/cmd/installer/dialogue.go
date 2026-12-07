package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"localaiserver/installer/internal/browser"
	"localaiserver/installer/internal/webui"
)

// closeGrace is how long the browser interface stays up after the user closed
// the dialogue.
const closeGrace = time.Second

// idleLimit ends a dialogue whose page has been closed or never opened, as
// long as no work is running: otherwise an installer started without a
// visible window (the uninstall menu entry) would wait forever.
const (
	idleLimit = 30 * time.Minute
	idleCheck = time.Minute
)

// dialogue is a wizard: a browser session that ends when the user closes it.
type dialogue interface {
	webui.Session
	Done() <-chan struct{}
}

// runDialogue runs work and, unless unattended, shows d in the browser until
// the user closes it. On every exit path it cancels work and waits for it,
// so that no compiler or download outlives the program.
func runDialogue(ctx context.Context, out io.Writer, d dialogue, unattended bool, work func(context.Context) error) error {
	if unattended {
		return work(ctx)
	}
	server, err := webui.Listen(d)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	served := make(chan error, 1)
	go func() { served <- server.Serve(ctx) }()
	fmt.Fprintf(out, "Die Oberfläche öffnet sich im Browser. Falls nicht, diese Adresse öffnen:\n  %s\n\n", server.URL())
	if err := browser.Open(server.URL()); err != nil {
		fmt.Fprintln(out, "Der Browser konnte nicht automatisch geöffnet werden.")
	}

	finished := make(chan error, 1)
	go func() { finished <- work(ctx) }()

	// running is set to nil once work has returned; a nil channel is never
	// selected again.
	running, result := finished, error(nil)
	idle := time.NewTicker(idleCheck)
	defer idle.Stop()
	for {
		select {
		case <-idle.C:
			if !d.View().Busy && time.Since(server.LastContact()) > idleLimit {
				fmt.Fprintln(out, "Die Oberfläche war lange nicht geöffnet; das Programm wird beendet.")
				return stop(cancel, running, served, result)
			}
		case result = <-running:
			running = nil
			announce(out, result)
		case <-d.Done():
			// The page fetches the final view right after the closing click;
			// a short grace period lets it show that instead of an error.
			select {
			case <-time.After(closeGrace):
			case <-ctx.Done():
			}
			return stop(cancel, running, served, result)
		case <-ctx.Done():
			return stop(cancel, running, served, ctx.Err())
		case err := <-served:
			// Serve also returns without an error when the program is cancelled (Ctrl+C), and then both this case and
			// ctx.Done() are ready; only an end the user did not ask for is a server failure.
			cancelled := ctx.Err()
			cancel()
			if running != nil {
				<-running
			}
			if cancelled != nil {
				return cancelled
			}
			if err == nil {
				err = errors.New("der Server hat sich unerwartet beendet")
			}
			return fmt.Errorf("lokale Browseroberfläche: %w", err)
		}
	}
}

// stop ends the dialogue; if work is still running, its result wins.
func stop(cancel context.CancelFunc, running, served <-chan error, result error) error {
	cancel()
	if running != nil {
		result = <-running
	}
	if err := <-served; err != nil {
		return err
	}
	return result
}

func announce(out io.Writer, err error) {
	if err != nil {
		fmt.Fprintln(out, "\nDer Vorgang wurde nicht abgeschlossen. Details stehen im Browser.")
		return
	}
	fmt.Fprintln(out, "\nFertig. Das Fenster im Browser kann geschlossen werden.")
}
