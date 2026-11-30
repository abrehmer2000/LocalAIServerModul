package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"localaiserver/installer/internal/browser"
	"localaiserver/installer/internal/webui"
)

var errCancelled = errors.New("vom Benutzer abgebrochen")

// runInteractive serves the browser interface while prepare runs, and keeps
// serving after it finished until the user closes the installer there.
// On every exit path it cancels prepare and waits for it, so no compiler
// process outlives the installer.
func runInteractive(ctx context.Context, prepare func(context.Context) error, state webui.StateSource, out io.Writer) error {
	server, err := webui.Listen(state)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	served := make(chan error, 1)
	go func() { served <- server.Serve(ctx) }()

	fmt.Fprintf(out, "Der Installer öffnet sich im Browser. Falls nicht, diese Adresse öffnen:\n  %s\n\n", server.URL())
	if err := browser.Open(server.URL()); err != nil {
		fmt.Fprintln(out, "Der Browser konnte nicht automatisch geöffnet werden.")
	}

	prepared := make(chan error, 1)
	go func() { prepared <- prepare(ctx) }()

	// result is what the installer reports when it ends: errCancelled until
	// preparation has finished, then preparation's own outcome.
	result := errCancelled
	running := prepared
	for {
		select {
		case err := <-running:
			running = nil // finished; a nil channel is never selected again
			result = err
			announce(out, err)
		case <-server.QuitRequested():
			return shutdown(cancel, running, served, result)
		case <-ctx.Done():
			return shutdown(cancel, running, served, errCancelled)
		case err := <-served:
			cancel()
			if running != nil {
				<-running
			}
			return fmt.Errorf("lokale Browseroberfläche: %w", err)
		}
	}
}

func shutdown(cancel context.CancelFunc, running <-chan error, served <-chan error, result error) error {
	cancel()
	if running != nil {
		<-running
	}
	if err := <-served; err != nil {
		return err
	}
	return result
}

func announce(out io.Writer, err error) {
	if err != nil {
		fmt.Fprintln(out, "\nDie Vorbereitung ist fehlgeschlagen. Details stehen im Browser.")
		return
	}
	fmt.Fprintln(out, "\nDie Vorbereitung ist abgeschlossen. Der Installer kann im Browser beendet werden.")
}
