package gateway

import (
	"context"
	"errors"
	"strings"
	"testing"

	"localaiserver/internal/event"
	"localaiserver/internal/management"
)

type pinAudit struct {
	memoryAudit
	pin management.Model
	err error
}

func (a *pinAudit) PinnedModel(context.Context, string) (management.Model, error) {
	return a.pin, a.err
}

func TestAnnotatePin(t *testing.T) {
	t.Parallel()
	sha := strings.Repeat("ab", 32)
	commit := strings.Repeat("c", 40)
	for _, tt := range []struct {
		name                 string
		pin                  management.Model
		err                  error
		revision, wantCommit string
		wantHash             string
	}{
		{"catalog keeps label", management.Model{Commit: commit, SHA256: sha}, nil, "label", commit, sha[:12]},
		{"local replaces label", management.Model{Commit: "local-abababababab", SHA256: sha}, nil,
			"local-abababababab", "local-abababababab", sha[:12]},
		{"no pin", management.Model{}, errors.New("none"), "label", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			g := &Gateway{audit: &pinAudit{pin: tt.pin, err: tt.err}}
			e := event.Event{Revision: "label"}
			g.annotatePin(context.Background(), &e, "chat")
			if e.Revision != tt.revision || e.ModelCommit != tt.wantCommit || e.ModelSHA256 != tt.wantHash {
				t.Fatalf("event: %+v", e)
			}
		})
	}
	e := event.Event{Revision: "label"}
	(&Gateway{audit: &memoryAudit{}}).annotatePin(context.Background(), &e, "chat")
	if e.ModelCommit != "" || e.Revision != "label" {
		t.Fatalf("plain auditor must not annotate: %+v", e)
	}
}
