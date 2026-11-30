package webui

import (
	"errors"

	"localaiserver/installer/internal/progress"
)

// View is everything the page shows. The page renders it as it is and has
// no logic or text of its own, so dialogue flows and their (German) wording
// live in Go, in one place.
type View struct {
	Title    string          `json:"title"`
	Summary  string          `json:"summary"`
	Busy     bool            `json:"busy"` // work is running: keep the console window open
	Steps    []progress.Step `json:"steps"`
	Findings []Finding       `json:"findings,omitempty"`
	Options  []Option        `json:"options,omitempty"`
	Actions  []Action        `json:"actions,omitempty"`
	Ended    bool            `json:"ended"` // the program is about to exit; stop polling
}

// Finding is one rated line, e.g. of the hardware check.
type Finding struct {
	Topic string `json:"topic"`
	Level string `json:"level"` // "good", "limited" or "insufficient"
	Text  string `json:"text"`
}

// Option is a checkbox whose state is sent along with an action.
type Option struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Checked bool   `json:"checked"`
}

// Action is a button.
type Action struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Primary bool   `json:"primary"`
}

// Session is a dialogue the page shows and acts on.
type Session interface {
	View() View
	// Act performs the action with the given checkbox states. It returns
	// ErrUnavailable when the action is not offered in the current state.
	Act(action string, options map[string]bool) error
}

// ErrUnavailable answers an action the current view does not offer, e.g. a
// second click that arrives after the first one changed the state.
var ErrUnavailable = errors.New("action not available")
