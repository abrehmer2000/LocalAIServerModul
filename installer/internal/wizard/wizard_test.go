package wizard

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"localaiserver/installer/internal/hardware"
	"localaiserver/installer/internal/launcher"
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

func prepared(context.Context) (Prepared, error) {
	return Prepared{Assessment: goodMachine, Role: launcher.RoleAllInOne}, nil
}

func noInstall(context.Context, launcher.Role) error { return nil }

func TestInstallWaitsForConfirmationThenInstalls(t *testing.T) {
	launched := false
	w := NewInstall(tracker(), "Im Startmenü.", func() error { launched = true; return nil })
	installedCalled := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- w.Run(context.Background(), prepared,
			func(context.Context, launcher.Role) error { close(installedCalled); return nil },
			true, "")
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
	if err := w.Act("open", webui.Input{}); !errors.Is(err, webui.ErrUnavailable) {
		t.Fatalf("open before installation: %v", err)
	}
	if err := w.Act("install", webui.Input{}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if v := w.View(); v.Title != "KI-Basis ist installiert" || !strings.HasSuffix(v.Summary, "Im Startmenü.") {
		t.Fatalf("final view %+v", v)
	}
	if err := w.Act("open", webui.Input{}); err != nil || !launched {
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
		result <- w.Run(context.Background(), prepared,
			func(context.Context, launcher.Role) error { t.Error("installed after cancel"); return nil },
			true, "")
	}()
	eventually(t, "ready view", func() bool { return len(w.View().Actions) > 0 })
	if err := w.Act("quit", webui.Input{}); err != nil {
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
		func(context.Context) (Prepared, error) { return Prepared{}, boom }, nil, false, "")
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
	go w.Run(context.Background(), func(ctx context.Context) (Prepared, error) {
		<-release
		return prepared(ctx)
	}, noInstall, false, "")
	v := w.View()
	if !v.Busy || len(v.Actions) != 0 {
		t.Fatalf("view while preparing %+v", v)
	}
	if err := w.Act("quit", webui.Input{}); !errors.Is(err, webui.ErrUnavailable) {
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
	if err := w.Act("uninstall", webui.Input{}); err != nil {
		t.Fatal(err)
	}
	if <-got {
		t.Fatal("data removed although the box was not ticked (the unattended default must not apply)")
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if err := w.Act("uninstall", webui.Input{}); !errors.Is(err, webui.ErrUnavailable) {
		t.Fatalf("second uninstall: %v", err)
	}
}

func TestUninstallRemovesDataWhenTicked(t *testing.T) {
	w := NewUninstall(tracker())
	got := make(chan bool, 1)
	go w.Run(context.Background(), func(_ context.Context, removeData bool) error { got <- removeData; return nil }, true, false)
	if err := w.Act("uninstall", webui.Input{Options: map[string]bool{OptionRemoveData: true}}); err != nil {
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
	if err := w.Act("quit", webui.Input{}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrCancelled) {
		t.Fatalf("result %v", err)
	}
}

func TestChosenRoleReachesTheInstallation(t *testing.T) {
	w := NewInstall(tracker(), "", nil)
	got := make(chan launcher.Role, 1)
	go w.Run(context.Background(), prepared, func(_ context.Context, role launcher.Role) error { got <- role; return nil }, true, "")
	eventually(t, "role choice", func() bool { return len(w.View().Choices) == 1 })
	choice := w.View().Choices[0]
	if choice.Selected != string(launcher.RoleAllInOne) || len(choice.Alternatives) != 2 {
		t.Fatalf("choice %+v", choice)
	}
	if err := w.Act("install", webui.Input{Choices: map[string]string{"role": "agent"}}); err != nil {
		t.Fatal(err)
	}
	if role := <-got; role != launcher.RoleAgent {
		t.Fatalf("installed role %q", role)
	}
}

func TestUnknownRoleFallsBackToPreselection(t *testing.T) {
	w := NewInstall(tracker(), "", nil)
	got := make(chan launcher.Role, 1)
	go w.Run(context.Background(), prepared, func(_ context.Context, role launcher.Role) error { got <- role; return nil }, true, "")
	eventually(t, "ready", func() bool { return len(w.View().Actions) > 0 })
	w.Act("install", webui.Input{Choices: map[string]string{"role": "root-shell"}})
	if role := <-got; role != launcher.RoleAllInOne {
		t.Fatalf("installed role %q", role)
	}
}

func TestExistingInstallationIsOfferedAsUpdate(t *testing.T) {
	w := NewInstall(tracker(), "", nil)
	go w.Run(context.Background(), func(context.Context) (Prepared, error) {
		return Prepared{Assessment: goodMachine, Role: launcher.RoleAgent, Installed: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}, nil
	}, noInstall, true, "")
	eventually(t, "ready", func() bool { return len(w.View().Actions) > 0 })
	v := w.View()
	if v.Title != "Bereit zum Aktualisieren" || v.Actions[0].Label != "Jetzt aktualisieren" || v.Choices[0].Selected != "agent" {
		t.Fatalf("update view %+v", v)
	}
	w.Act("quit", webui.Input{})
}

type restored struct{ error }

func (restored) UserHint() string { return "Die vorherige Version läuft wieder." }

func TestFailureShowsTheErrorsHint(t *testing.T) {
	w := NewInstall(tracker(), "", nil)
	w.Run(context.Background(), prepared, func(context.Context, launcher.Role) error {
		return fmt.Errorf("start: %w", restored{errors.New("boom")})
	}, false, "")
	if v := w.View(); !strings.HasPrefix(v.Summary, "Die vorherige Version läuft wieder.") {
		t.Fatalf("summary %q", v.Summary)
	}
}
