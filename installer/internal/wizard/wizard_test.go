package wizard

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"localaiserver/installer/internal/hardware"
	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/webui"
)

func tracker() *progress.Tracker {
	return progress.New([]progress.Step{{ID: "a", Title: "A"}})
}

// eventually waits until cond holds, for dialogues running in a goroutine.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func actionIDs(v webui.View) []string {
	var ids []string
	for _, a := range v.Actions {
		ids = append(ids, a.ID)
	}
	return ids
}

var goodMachine = hardware.Assessment{Level: hardware.Good, Findings: []hardware.Finding{{Topic: "Arbeitsspeicher", Level: hardware.Good, Text: "64 GB"}}}

func TestInstallWaitsForConfirmationThenInstalls(t *testing.T) {
	launched := false
	w := NewInstall(tracker(), "Im Startmenü.", func() error { launched = true; return nil })
	installedCalled := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- w.Run(context.Background(),
			func(context.Context) (hardware.Assessment, error) { return goodMachine, nil },
			func(context.Context) error { close(installedCalled); return nil },
			true)
	}()

	eventually(t, "ready view", func() bool { return w.View().Title == "Bereit zur Installation" })
	v := w.View()
	if len(v.Findings) != 1 || v.Findings[0].Level != "good" {
		t.Fatalf("findings %+v", v.Findings)
	}
	select {
	case <-installedCalled:
		t.Fatal("installed before the user confirmed")
	default:
	}
	if err := w.Act("open", nil); !errors.Is(err, webui.ErrUnavailable) {
		t.Fatalf("open before installation: %v", err)
	}
	if err := w.Act("install", nil); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if v := w.View(); v.Title != "KI-Basis ist installiert" || !strings.HasSuffix(v.Summary, "Im Startmenü.") {
		t.Fatalf("final view %+v", v)
	}
	if err := w.Act("open", nil); err != nil || !launched {
		t.Fatalf("open: %v, launched %t", err, launched)
	}
	select {
	case <-w.Done():
	default:
		t.Fatal("opening KI-Basis should close the installer")
	}
	if !w.View().Ended {
		t.Fatal("view after closing is not marked as ended")
	}
}

func TestInstallCancelledBeforeConfirmation(t *testing.T) {
	w := NewInstall(tracker(), "", nil)
	result := make(chan error, 1)
	go func() {
		result <- w.Run(context.Background(),
			func(context.Context) (hardware.Assessment, error) { return goodMachine, nil },
			func(context.Context) error { t.Error("installed after cancel"); return nil },
			true)
	}()
	eventually(t, "ready view", func() bool { return len(w.View().Actions) > 0 })
	if err := w.Act("quit", nil); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrCancelled) {
		t.Fatalf("result %v, want ErrCancelled", err)
	}
}

func TestInstallFailureOffersOnlyClosing(t *testing.T) {
	w := NewInstall(tracker(), "", nil)
	boom := errors.New("boom")
	err := w.Run(context.Background(),
		func(context.Context) (hardware.Assessment, error) { return hardware.Assessment{}, boom }, nil, false)
	if !errors.Is(err, boom) {
		t.Fatalf("result %v", err)
	}
	if ids := actionIDs(w.View()); len(ids) != 1 || ids[0] != "quit" {
		t.Fatalf("actions after failure %v", ids)
	}
}

func TestNoActionsWhileWorking(t *testing.T) {
	w := NewInstall(tracker(), "", nil)
	release := make(chan struct{})
	go w.Run(context.Background(), func(context.Context) (hardware.Assessment, error) {
		<-release
		return goodMachine, nil
	}, func(context.Context) error { return nil }, false)
	v := w.View()
	if !v.Busy || len(v.Actions) != 0 {
		t.Fatalf("view while preparing %+v", v)
	}
	if err := w.Act("quit", nil); !errors.Is(err, webui.ErrUnavailable) {
		t.Fatalf("quit while preparing: %v", err)
	}
	close(release)
}

func TestUninstallKeepsDataByDefault(t *testing.T) {
	w := NewUninstall(tracker())
	v := w.View()
	if len(v.Options) != 1 || v.Options[0].ID != OptionRemoveData || v.Options[0].Checked {
		t.Fatalf("options %+v: deleting data must be opt-in", v.Options)
	}
	got := make(chan bool, 1)
	result := make(chan error, 1)
	go func() {
		result <- w.Run(context.Background(), func(_ context.Context, removeData bool) error { got <- removeData; return nil }, true, true)
	}()
	if err := w.Act("uninstall", map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if <-got {
		t.Fatal("data removed although the box was not ticked (the unattended default must not apply)")
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := w.Act("uninstall", nil); !errors.Is(err, webui.ErrUnavailable) {
		t.Fatalf("second uninstall: %v", err)
	}
}

func TestUninstallRemovesDataWhenTicked(t *testing.T) {
	w := NewUninstall(tracker())
	got := make(chan bool, 1)
	go w.Run(context.Background(), func(_ context.Context, removeData bool) error { got <- removeData; return nil }, true, false)
	if err := w.Act("uninstall", map[string]bool{OptionRemoveData: true}); err != nil {
		t.Fatal(err)
	}
	if !<-got {
		t.Fatal("ticked box ignored")
	}
}

func TestUninstallCancelled(t *testing.T) {
	w := NewUninstall(tracker())
	result := make(chan error, 1)
	go func() {
		result <- w.Run(context.Background(), func(context.Context, bool) error { t.Error("removed after cancel"); return nil }, true, false)
	}()
	if err := w.Act("quit", nil); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrCancelled) {
		t.Fatalf("result %v", err)
	}
}
