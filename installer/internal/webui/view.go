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
	Choices  []Choice        `json:"choices,omitempty"`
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

// Choice is a group of mutually exclusive alternatives (radio buttons) whose
// selected value is sent along with an action.
type Choice struct {
	ID           string        `json:"id"`
	Label        string        `json:"label"`
	Alternatives []Alternative `json:"alternatives"`
	Selected     string        `json:"selected"`
}

// Alternative is one value of a Choice.
type Alternative struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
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

// Input is what the user set on the page when choosing an action.
type Input struct {
	Options map[string]bool   `json:"options"` // checkbox ID → ticked
	Choices map[string]string `json:"choices"` // choice ID → selected value
}

// Session is a dialogue the page shows and acts on.
type Session interface {
	View() View
	// Act performs the action with the user's input. It returns
	// ErrUnavailable when the action is not offered in the current state.
	Act(action string, input Input) error
}

// ErrUnavailable answers an action the current view does not offer, e.g. a
// second click that arrives after the first one changed the state.
var ErrUnavailable = errors.New("action not available")
