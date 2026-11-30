package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/webui"
)

func TestParseOptions(t *testing.T) {
	install := []string{"-source", "s", "-go", "g", "-cache", "c"}
	valid := [][]string{
		install,
		append(install, "-unattended"),
		{"-uninstall"},
		{"-uninstall", "-unattended", "-remove-data"},
		append(install, "-unattended", "-role", "agent"),
	}
	for _, args := range valid {
		if _, err := parseOptions(args, io.Discard); err != nil {
			t.Errorf("parseOptions(%q): %v", args, err)
		}
	}
	invalid := [][]string{
		{},
		{"-source", "s", "-go", "g"},
		append(install, "extra"),
		{"-uninstall", "-remove-data"}, // interactively the dialogue asks
		append(install, "-unattended", "-remove-data"),
		append(install, "-role", "agent"),                     // interactively the dialogue asks
		append(install, "-unattended", "-role", "everything"), // unknown role
	}
	for _, args := range invalid {
		if _, err := parseOptions(args, io.Discard); err == nil {
			t.Errorf("parseOptions(%q) succeeded, want error", args)
		}
	}
}

func TestReportersForwardToConsoleAndTracker(t *testing.T) {
	steps := []progress.Step{{ID: "engine", Title: "KI-Laufzeit laden"}}
	tracker := progress.New(steps)
	var console strings.Builder
	r := reporters{tracker, newConsoleReporter(&console, steps)}

	r.Start("engine")
	r.Note("engine", "12 von 24 MB")
	r.Note("engine", "llama.cpp b1 · Prozessor")
	r.Succeed("engine")
	r.Start("engine")
	r.Fail("engine", "line one\nline two\n")

	if got := tracker.Snapshot().Steps[0]; got.Status != progress.Failed || got.Detail != "line one\nline two\n" {
		t.Fatalf("tracker step %+v", got)
	}
	want := "[läuft]  KI-Laufzeit laden …\n" +
		"[fertig] KI-Laufzeit laden (llama.cpp b1 · Prozessor)\n" +
		"[läuft]  KI-Laufzeit laden …\n" +
		"[Fehler] KI-Laufzeit laden\n         line one\n         line two\n"
	if console.String() != want {
		t.Fatalf("console output\n%q\nwant\n%q", console.String(), want)
	}
}

func TestRunRejectsIncompleteSourceTree(t *testing.T) {
	err := run(context.Background(), []string{"-source", t.TempDir(), "-go", "go", "-cache", t.TempDir(), "-unattended"}, io.Discard)
	if err == nil {
		t.Fatal("run accepted an empty directory as source tree")
	}
}

// idleDialogue never ends on its own.
type idleDialogue struct{ done chan struct{} }

func (idleDialogue) View() webui.View              { return webui.View{Title: "Test"} }
func (idleDialogue) Act(string, webui.Input) error { return webui.ErrUnavailable }
func (d idleDialogue) Done() <-chan struct{}       { return d.done }

func TestDialogueStopsWorkOnCancel(t *testing.T) {
	t.Setenv("PATH", "") // keep browser.Open from launching anything during tests
	ctx, cancel := context.WithCancel(context.Background())
	workStopped := make(chan struct{})
	work := func(ctx context.Context) error {
		cancel() // simulate Ctrl+C while work runs
		<-ctx.Done()
		close(workStopped)
		return ctx.Err()
	}
	err := runDialogue(ctx, io.Discard, idleDialogue{done: make(chan struct{})}, false, work)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want context.Canceled", err)
	}
	select {
	case <-workStopped:
	default:
		t.Fatal("runDialogue returned before work stopped")
	}
}

func TestDialogueKeepsResultUntilClosed(t *testing.T) {
	t.Setenv("PATH", "")
	d := idleDialogue{done: make(chan struct{})}
	boom := errors.New("boom")
	result := make(chan error, 1)
	go func() {
		result <- runDialogue(context.Background(), io.Discard, d, false, func(context.Context) error { return boom })
	}()
	select {
	case err := <-result:
		t.Fatalf("returned %v before the user closed the dialogue", err)
	default:
	}
	close(d.done)
	if err := <-result; !errors.Is(err, boom) {
		t.Fatalf("result %v, want the work's error", err)
	}
}
