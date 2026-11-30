package main

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"localaiserver/installer/internal/bundle"
	"localaiserver/installer/internal/gobuild"
	"localaiserver/installer/internal/progress"
)

func TestParseOptionsRequiresAllPaths(t *testing.T) {
	cases := [][]string{
		{},
		{"-source", "s", "-go", "g"},
		{"-source", "s", "-cache", "c"},
		{"-go", "g", "-cache", "c"},
		{"-source", "s", "-go", "g", "-cache", "c", "extra"},
	}
	for _, args := range cases {
		if _, err := parseOptions(args, io.Discard); err == nil {
			t.Errorf("parseOptions(%q) succeeded, want error", args)
		}
	}
	o, err := parseOptions([]string{"-source", "s", "-go", "g", "-cache", "c", "-unattended"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !o.unattended || o.sourceDir != "s" || o.goBinary != "g" || o.cacheDir != "c" {
		t.Fatalf("parsed %+v", o)
	}
}

func TestReportersForwardToConsoleAndTracker(t *testing.T) {
	components := []bundle.Component{{ID: "core", Title: "KI-Basis bauen", Target: gobuild.Target{}}}
	tracker := progress.New(bundle.Steps(components))
	var console strings.Builder
	r := reporters{tracker, newConsoleReporter(&console, components)}

	r.Start("core")
	r.Fail("core", "line one\nline two\n")

	if got := tracker.Snapshot().Steps[0]; got.Status != progress.Failed || got.Detail != "line one\nline two\n" {
		t.Fatalf("tracker step %+v", got)
	}
	want := "[läuft]  KI-Basis bauen …\n[Fehler] KI-Basis bauen\n         line one\n         line two\n"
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

// fakeState lets the interactive loop run without real builds.
type fakeState struct{}

func (fakeState) Snapshot() progress.Snapshot { return progress.Snapshot{Phase: progress.InProgress} }

func TestInteractiveStopsPreparationOnCancel(t *testing.T) {
	t.Setenv("PATH", "") // keep browser.Open from launching anything during tests
	ctx, cancel := context.WithCancel(context.Background())
	prepareStopped := make(chan struct{})
	prepare := func(ctx context.Context) error {
		cancel() // simulate Ctrl+C while preparation runs
		<-ctx.Done()
		close(prepareStopped)
		return ctx.Err()
	}
	err := runInteractive(ctx, prepare, fakeState{}, io.Discard)
	if !errors.Is(err, errCancelled) {
		t.Fatalf("error %v, want errCancelled", err)
	}
	select {
	case <-prepareStopped:
	default:
		t.Fatal("runInteractive returned before preparation stopped")
	}
}
