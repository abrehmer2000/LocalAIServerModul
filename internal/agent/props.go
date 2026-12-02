package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"localaiserver/internal/engine"
	"localaiserver/internal/management"
)

// errInvalidProps marks a /props answer that is not usable (bad status or implausible numbers).
var errInvalidProps = errors.New("invalid engine props")

type engineProps struct {
	DefaultGenerationSettings struct {
		NCtx int `json:"n_ctx"`
	} `json:"default_generation_settings"`
	TotalSlots int    `json:"total_slots"`
	BuildInfo  string `json:"build_info"`
}

// sanitizeVersion keeps only [A-Za-z0-9._-] and at most 32 characters.
func sanitizeVersion(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 32 {
			break
		}
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// fetchProps queries GET /props once. Engine text never reaches the report
// except through numeric fields and the sanitized version token.
func fetchProps(ctx context.Context, client *http.Client, base, key string) (slots, ctxPerSlot int, version string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/props", nil)
	if err != nil {
		return 0, 0, "", err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, 0, "", errInvalidProps
	}
	var pr engineProps
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&pr); err != nil {
		return 0, 0, "", err
	}
	if pr.TotalSlots < 1 || pr.TotalSlots > management.MaxSlots || pr.DefaultGenerationSettings.NCtx < 1 {
		return 0, 0, "", errInvalidProps
	}
	// With --kv-unified llama-server reports the whole shared KV pool as n_ctx
	// (llama_n_ctx_seq == n_ctx), so the guaranteed per-slot context is n_ctx / total_slots.
	per := pr.DefaultGenerationSettings.NCtx / pr.TotalSlots
	if per < 1 {
		return 0, 0, "", errInvalidProps
	}
	return pr.TotalSlots, per, sanitizeVersion(pr.BuildInfo), nil
}

// backendFor reports the backend: cpu when offload is disabled or no GPU was detected, else cuda (only NVIDIA is detected today).
func backendFor(planGPU, detectedGPU string) string {
	if planGPU == "cpu" || detectedGPU == "" {
		return engine.BackendCPU
	}
	return engine.BackendCUDA
}

// collectInstanceProps polls one instance's /props, then records it and re-aggregates the report.
// Without a run (single, unmanaged use) the values are written directly.
func (m *ModelManager) collectInstanceProps(ctx context.Context, gen, planGPU, base string, run *engineRun, idx int) {
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext}
	client := &http.Client{Timeout: 5 * time.Second, Transport: transport}
	defer client.CloseIdleConnections()
	deadline := time.NewTimer(15 * time.Minute)
	defer deadline.Stop()
	for {
		slots, per, ver, err := fetchProps(ctx, client, base, m.keys.get(hostOf(base)))
		if err == nil {
			m.mu.Lock()
			if run == nil {
				run = &engineRun{props: make([]instanceProps, 1)}
			}
			run.props[idx] = instanceProps{ok: true, slots: slots, per: per, version: ver}
			m.aggregate(run, gen, planGPU)
			m.mu.Unlock()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// hostOf returns the host:port of a base URL ("" when it does not parse).
func hostOf(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return u.Host
}
