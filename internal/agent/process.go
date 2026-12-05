package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"

	"localaiserver/internal/engine"
	"localaiserver/internal/management"
	"localaiserver/internal/runtimes"
)

// RunEngine uses fixed arguments, never a shell, and stops the owned process tree on cancellation.
// It supervises the process with the same helper as the managed instances (retry, backoff, diagnostics).
func (r *Runner) RunEngine(ctx context.Context, binary, model string, contextSize int) error {
	r.mu.RLock()
	n := r.state.Identity.Node
	r.mu.RUnlock()
	if n.ModelSHA256 == "" {
		return errors.New("managed engine requires model_sha256 in its join grant")
	}
	hash, err := fileHash(ctx, model)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if hash != n.ModelSHA256 {
		return errors.New("model file SHA-256 differs from enrollment grant")
	}
	u, _ := url.Parse(r.upstream.String())
	port := u.Port()
	if port == "" || contextSize < management.MinCtxPerSlot || contextSize > management.MaxCtxPerSlot {
		return errors.New("engine port and valid context size required")
	}
	if known, err := runtimes.CheckBinary(ctx, binary, RuntimeEnvironment(binary)); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	} else if !known {
		slog.Warn("llama-server version not recognised; minimum not enforced")
	}
	profile := engine.Profile{Slots: n.Capacity, CtxPerSlot: contextSize, FlashAttn: true}
	if meta := loadModelMeta(model); meta != nil && !meta.QuantizableKV {
		profile.KVCacheType = "f16" // head dimension not divisible by 32: q8_0 would make llama-server exit
	}
	slog.Info("engine starting", "instances", 1, "slots", profile.Slots,
		"ctx_per_slot", profile.CtxPerSlot, "kv_type", engine.Defaults(profile).KVCacheType)
	s := supervisor{
		binary: binary,
		keys:   &r.keys, hostport: u.Host, scanners: &r.scanners,
		args:   engine.Args(profile, model, n.UpstreamModel, u.Hostname(), port),
		policy: defaultPolicy(),
		log:    slog.Default(),
	}
	if code := s.run(ctx); code != "" {
		return fmt.Errorf("engine restart limit reached (%s)", code)
	}
	return nil
}
