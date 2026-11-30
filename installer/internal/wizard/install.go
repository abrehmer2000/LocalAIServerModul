package wizard

import (
	"context"
	"errors"
	"sync"
	"time"

	"localaiserver/installer/internal/hardware"
	"localaiserver/installer/internal/launcher"
	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/webui"
)

type installStage int

const (
	preparing installStage = iota
	readyToInstall
	installing
	installed
	installFailed
)

// Prepared is what the dialogue shows before the user confirms.
type Prepared struct {
	Assessment hardware.Assessment
	// Role is preselected: that of an existing installation, otherwise
	// RoleAllInOne.
	Role launcher.Role
	// Installed is when the existing installation was set up; zero for a
	// new installation. Then the dialogue offers an update.
	Installed time.Time
}

// Install is the installer dialogue: preparation runs on its own, then the
// user sees the assessment, chooses a role and confirms, then the
// installation runs.
type Install struct {
	tracker     *progress.Tracker
	whereToFind string       // where KI-Basis appears once installed
	launch      func() error // opens the installed KI-Basis

	confirmed *signal
	done      *signal

	mu        sync.Mutex
	stage     installStage
	prepared  Prepared
	role      launcher.Role
	failure   error
	launchErr error
}

// NewInstall creates the dialogue. tracker holds all steps of preparation
// and installation; whereToFind tells the user where to find KI-Basis.
func NewInstall(tracker *progress.Tracker, whereToFind string, launch func() error) *Install {
	return &Install{tracker: tracker, whereToFind: whereToFind, launch: launch, confirmed: newSignal(), done: newSignal()}
}

// Done is closed when the user closes the dialogue.
func (w *Install) Done() <-chan struct{} { return w.done.fired() }

// Run prepares, waits for the user's role and go-ahead, and installs. With
// waitForUser false it installs role, or the preselected role if role is
// empty. It returns when the installation finished or failed; the dialogue
// stays open afterwards until Done.
func (w *Install) Run(ctx context.Context, prepare func(context.Context) (Prepared, error),
	install func(context.Context, launcher.Role) error, waitForUser bool, role launcher.Role) error {
	prepared, err := prepare(ctx)
	if err != nil {
		return w.fail(err)
	}
	w.mu.Lock()
	w.prepared, w.stage, w.role = prepared, readyToInstall, prepared.Role
	if role != "" {
		w.role = role
	}
	w.mu.Unlock()

	if waitForUser {
		select {
		case <-w.confirmed.fired():
		case <-w.done.fired():
			return ErrCancelled
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	w.mu.Lock()
	w.stage, role = installing, w.role
	w.mu.Unlock()
	if err := install(ctx, role); err != nil {
		return w.fail(err)
	}
	w.setStage(installed)
	return nil
}

func (w *Install) fail(err error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stage, w.failure = installFailed, err
	return err
}

func (w *Install) setStage(s installStage) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stage = s
}

// Act handles "install" (with the chosen role), "open" and "quit".
func (w *Install) Act(action string, input webui.Input) error {
	w.mu.Lock()
	stage := w.stage
	w.mu.Unlock()
	switch {
	case action == "install" && stage == readyToInstall:
		if role := launcher.Role(input.Choices[choiceRole]); role == launcher.RoleAllInOne || role == launcher.RoleAgent {
			w.mu.Lock()
			w.role = role
			w.mu.Unlock()
		}
		w.confirmed.fire()
	case action == "open" && stage == installed:
		if err := w.launch(); err != nil {
			w.mu.Lock()
			w.launchErr = err
			w.mu.Unlock()
			return err
		}
		w.done.fire()
	case action == "quit" && stage != preparing && stage != installing:
		w.done.fire()
	default:
		return webui.ErrUnavailable
	}
	return nil
}

// userHint is implemented by errors that carry an explanation for the user,
// such as a failed update after which the previous version was restored.
type userHint interface{ UserHint() string }

func hintFor(err error) string {
	var hint userHint
	if errors.As(err, &hint) {
		return hint.UserHint()
	}
	return ""
}
