package gateway

import (
	"context"

	"localaiserver/internal/catalog"
	"localaiserver/internal/event"
	"localaiserver/internal/management"
)

// shortHashLen is the SHA-256 prefix length written to the audit log.
const shortHashLen = 12

// PinLookup is implemented by auditors that can name the pinned model file for an alias.
type PinLookup interface {
	PinnedModel(ctx context.Context, id string) (management.Model, error)
}

// annotatePin records the pinned file (commit and short SHA-256) in e; without a pin the node label stays.
func (g *Gateway) annotatePin(ctx context.Context, e *event.Event, alias string) {
	l, ok := g.audit.(PinLookup)
	if !ok {
		return
	}
	m, err := l.PinnedModel(ctx, alias)
	if err != nil || m.Commit == "" {
		return
	}
	e.ModelCommit = m.Commit
	if len(m.SHA256) >= shortHashLen {
		e.ModelSHA256 = m.SHA256[:shortHashLen]
	}
	// a local file must not carry the catalog label of the node
	if catalog.IsLocalCommit(m.Commit) {
		e.Revision = m.Commit
	}
}
