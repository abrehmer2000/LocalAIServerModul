package agent

import (
	"context"
	"net"
	"path/filepath"
	"testing"

	"localaiserver/internal/engine"
	"localaiserver/internal/management"
)

func TestSlotPathsAndPorts(t *testing.T) {
	dir := filepath.Join("x", "agent")
	if SlotStatePath(dir, 0) != filepath.Join(dir, "agent.json") ||
		SlotStatePath(dir, 1) != filepath.Join(dir, "embedding", "agent.json") ||
		SlotStatePath(dir, 3) != filepath.Join(dir, "slots", "3", "agent.json") {
		t.Fatal("slot state paths changed; existing installs would lose their identity")
	}
	u, err := SlotEngineURL("http://127.0.0.1:8082", 2)
	if err != nil || u != "http://127.0.0.1:8114" {
		t.Fatalf("slot 2 url = %q, %v", u, err)
	}
	if _, err = SlotEngineURL("http://127.0.0.1:8082", MaxSlots); err == nil {
		t.Fatal("slot beyond MaxSlots accepted")
	}
}

// slotManager is a planner-only manager of slot k on a shared ledger and 16 GiB of RAM.
func slotManager(t *testing.T, base string, k int, l *MemoryLedger) *ModelManager {
	t.Helper()
	url, err := SlotEngineURL(base, k)
	if err != nil {
		t.Fatal(err)
	}
	hw := Hardware{RAMBytes: 16 * testGiB, PhysicalCores: 8, Backend: engine.BackendCPU}
	m := NewModelManager(t.TempDir(), "", url, "a", 0, withDetect(func() Hardware { return hw }), WithLedger(l, k))
	t.Cleanup(m.Close)
	return m
}

func beginSlot(m *ModelManager, gen string, size int64) bool {
	m.report.Generation = gen
	p := management.Plan{Generation: gen, Action: "start", Model: management.Model{Size: size}}
	run, _, ok := m.beginRun(context.Background(), p, "", engine.Overrides{ForceCPU: true})
	if ok {
		defer run.cancel()
	}
	return ok
}

func TestSecondChatSlotNeverExceedsRAM(t *testing.T) {
	l := &MemoryLedger{}
	base := freeEngineURL(t)
	first, second := slotManager(t, base, 0, l), slotManager(t, base, 2, l)
	l.Register(0, MemClaim{})
	l.Register(2, MemClaim{})

	if !beginSlot(first, "1", 9*testGiB) {
		t.Fatal("first model must fit 16 GiB")
	}
	if beginSlot(second, "2", 9*testGiB) {
		t.Fatal("second 9 GiB model started next to the first on 16 GiB")
	}
	if got := second.Report().Error; got != management.ErrInsufficientMemorySlot {
		t.Fatalf("error = %q, want %s", got, management.ErrInsufficientMemorySlot)
	}
	if held := l.Others(1).RAM; held > 16*testGiB {
		t.Fatalf("ledger holds %d bytes", held)
	}
	l.Release(0) // the first slot stops: its memory is free again
	if !beginSlot(second, "3", 9*testGiB) {
		t.Fatal("second model still refused after the first one stopped")
	}
}

func TestSlotPortCollisionIsReported(t *testing.T) {
	base := freeEngineURL(t)
	url, _ := SlotEngineURL(base, 1)
	ln, err := net.Listen("tcp", "127.0.0.1:"+portOf(t, url))
	if err != nil {
		t.Skip("slot port unavailable on this host")
	}
	defer ln.Close()
	m := slotManager(t, base, 1, &MemoryLedger{})
	if beginSlot(m, "1", testGiB) {
		t.Fatal("started on a port a foreign process listens on")
	}
	if got := m.Report().Error; got != management.ErrExternalEngineRunning {
		t.Fatalf("error = %q", got)
	}
}

func TestMainSlotReportsLedger(t *testing.T) {
	l := &MemoryLedger{}
	base := freeEngineURL(t)
	main, second := slotManager(t, base, 0, l), slotManager(t, base, 2, l)
	l.Register(0, MemClaim{RAM: 4 * testGiB})
	l.Register(2, MemClaim{RAM: testGiB})
	got := main.Report().Ledger
	if got == nil || got.RAMUsed != 5*testGiB || got.RAMFree != 11*testGiB {
		t.Fatalf("ledger = %+v", got)
	}
	if second.Report().Ledger != nil {
		t.Fatal("only the machine's main node reports the ledger")
	}
}
