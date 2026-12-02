package agent

import (
	"context"
	"localaiserver/internal/management"
	"log/slog"
	"reflect"
	"time"

	"localaiserver/internal/engine"
)

// redetectInterval is how often hardware is re-detected.
const redetectInterval = 60 * time.Second

// startWatch runs the periodic hardware re-detection until Close.
func (m *ModelManager) startWatch() {
	watch, stop := context.WithCancel(context.Background())
	m.stopWatch, m.watchDone = stop, make(chan struct{})
	go func() {
		defer close(m.watchDone)
		t := time.NewTicker(redetectInterval)
		defer t.Stop()
		for {
			select {
			case <-watch.Done():
				return
			case <-t.C:
				m.redetect()
			}
		}
	}()
}

// redetect re-reads the hardware. A change is acted on only after two consecutive identical observations that
// differ from the current hardware (a single failed nvidia-smi under load must not read as "CPU"). While a GPU
// engine runs, "no GPU detected" is never treated as a change. A changed GPU/VRAM/RAM updates the report; if an
// engine started with GPU mode "auto" is running and the new automatic profile differs in backend or slots, the
// engine is restarted once with that profile. Identical hardware does nothing, so there is no restart loop.
func (m *ModelManager) redetect() {
	h := m.detect()
	m.mu.Lock()
	defer m.mu.Unlock()
	if reflect.DeepEqual(h, m.hw) {
		m.pending, m.pendingN = nil, 0
		return
	}
	if r := m.run; r != nil && r.profile.Backend != engine.BackendCPU && (h.Backend == engine.BackendCPU || len(h.GPUs) == 0) {
		m.pending, m.pendingN = nil, 0
		if !m.warnedNoGPU {
			m.warnedNoGPU = true
			slog.Warn("GPU detection found no GPU while a GPU engine is running; ignoring")
		}
		return
	}
	m.warnedNoGPU = false
	if m.pending != nil && reflect.DeepEqual(*m.pending, h) {
		m.pendingN++
	} else {
		m.pending, m.pendingN = &h, 1
	}
	if m.pendingN < 2 {
		return
	}
	m.pending, m.pendingN = nil, 0
	m.hw = h
	m.report.GPU, m.report.VRAMBytes, m.report.RAMBytes = h.GPU, h.VRAMBytes, h.RAMBytes
	if m.report.State != management.StateRunning {
		m.report.Backend = h.Backend
	}
	if r := m.run; r != nil && r.auto && !r.restart {
		np := engine.PlanInstances(h.Info(), r.modelBytes, r.overrides)
		if len(np) != len(r.profiles) || np[0].Backend != r.profile.Backend || np[0].Slots != r.profile.Slots {
			r.restart = true
			slog.Info("hardware changed, restarting engine", "gpu", h.GPU, "vram_bytes", h.VRAMBytes,
				"old_instances", len(r.profiles), "new_instances", len(np), "old_slots", r.profile.Slots, "new_slots", np[0].Slots)
			r.cancel()
		}
	}
}
