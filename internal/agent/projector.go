package agent

import (
	"context"
	"log/slog"
	"os"
	"strings"

	"localaiserver/internal/catalog"
	"localaiserver/internal/fetch"
	"localaiserver/internal/management"
)

// projectorSize is the pinned projector size of the model's catalog entry, 0 without one.
func projectorSize(spec management.Model) int64 {
	pr, _ := catalog.ProjectorFor(spec)
	return pr.Size
}

// fetchProjector stores the pinned vision projector as "<model>.mmproj.gguf" next to the model (see findMMProj).
// Its failure never touches the model: the model then runs text-only and the report says so via VisionNote.
func (m *ModelManager) fetchProjector(ctx context.Context, p management.Plan, modelPath string) {
	pr, ok := catalog.ProjectorFor(p.Model)
	if !ok || m.ExistingModel != "" {
		return
	}
	dest := strings.TrimSuffix(modelPath, ".gguf") + ".mmproj.gguf"
	gen := p.Generation
	total := p.Model.Size + pr.Size
	if info, err := os.Stat(dest); err == nil && info.Size() == pr.Size {
		if h, e := fileHash(ctx, dest); e == nil && h == pr.SHA256 {
			return
		}
		_ = os.Remove(dest) // stale or corrupt: fetch again
	}
	err := fetch.File(ctx, fetch.Request{
		Client:       m.client,
		URL:          catalog.ProjectorURL(p.Model, pr),
		Size:         pr.Size,
		SHA256:       pr.SHA256,
		Dest:         dest,
		Stall:        m.policy.DownloadStall,
		AllowedHosts: downloadHosts,
		FreeSpace:    func(string) (uint64, error) { return freeSpace(m.dir) },
		IsDiskFull:   isDiskFull,
		Progress: func(done, _ int64) {
			m.update(gen, stateUpdate{State: management.StateDownloading, Downloaded: p.Model.Size + done, Total: total})
		},
		Verifying: func(done, _ int64) {
			m.update(gen, stateUpdate{State: management.StateVerifying, Downloaded: p.Model.Size + done, Total: total})
		},
	})
	if err == nil || ctx.Err() != nil {
		return
	}
	slog.Warn("vision projector not available, model runs without images", "code", downloadCode(err))
	m.mu.Lock()
	if m.report.Generation == gen {
		m.report.VisionNote = management.VisionNoteFailed
	}
	m.mu.Unlock()
}
