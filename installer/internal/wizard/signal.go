// Package wizard models the installer's and the uninstaller's dialogues as
// small state machines. Each state is described as a webui.View; the user's
// clicks arrive through Act. The work itself is passed in as functions, so
// the dialogues are tested without installing anything.
package wizard

import (
	"errors"
	"sync"
)

// ErrCancelled means the user closed the dialogue before confirming.
var ErrCancelled = errors.New("vom Benutzer abgebrochen")

// signal is a one-time event that can be fired from several places.
type signal struct {
	once sync.Once
	ch   chan struct{}
}

func newSignal() *signal { return &signal{ch: make(chan struct{})} }

func (s *signal) fire() { s.once.Do(func() { close(s.ch) }) }

func (s *signal) fired() <-chan struct{} { return s.ch }

func (s *signal) hasFired() bool {
	select {
	case <-s.ch:
		return true
	default:
		return false
	}
}
