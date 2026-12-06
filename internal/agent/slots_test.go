package agent

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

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

// TestConcurrentSlotsNeverExceedHardware starts two 9 GiB models on 16 GiB at the same moment: whatever the
// interleaving, exactly one of them gets the memory.
func TestConcurrentSlotsNeverExceedHardware(t *testing.T) {
	for range 20 {
		l := &MemoryLedger{}
		base := freeEngineURL(t)
		a, b := slotManager(t, base, 3, l), slotManager(t, base, 2, l)
		l.Register(3, MemClaim{})
		l.Register(2, MemClaim{})
		results := make(chan bool, 2)
		for _, m := range []*ModelManager{a, b} {
			go func() {
				m.report.Generation = "g"
				p := management.Plan{Generation: "g", Action: "start", Model: management.Model{Size: 9 * testGiB}}
				run, _, ok := m.beginRun(context.Background(), p, "", engine.Overrides{ForceCPU: true})
				if ok {
					defer run.cancel()
				}
				results <- ok
			}()
		}
		first, second := <-results, <-results
		if first == second {
			t.Fatalf("both started or both refused (%v): the claims raced", first)
		}
	}
}

func TestMainSlotPlansBeforeOthers(t *testing.T) {
	l := &MemoryLedger{}
	l.Register(0, MemClaim{})
	l.Register(2, MemClaim{})
	released := make(chan struct{})
	go func() {
		l.waitForMain(context.Background(), 2)
		close(released)
	}()
	select {
	case <-released:
		t.Fatal("slot 2 planned before slot 0")
	case <-time.After(300 * time.Millisecond):
	}
	l.TryPlan(0, MemClaim{}, func(MemClaim) (MemClaim, bool) { return MemClaim{RAM: 1}, true })
	select {
	case <-released:
	case <-time.After(3 * time.Second):
		t.Fatal("slot 2 still waiting after slot 0 planned")
	}
}

func TestUnknownKVIsNotFree(t *testing.T) {
	profs := []engine.Profile{{Slots: 1, CtxPerSlot: 1000, GPU: "cpu"}}
	c := planFootprint(profs, 1000, nil, engine.HardwareInfo{}, guessedKVBytesPerToken)
	if c.RAM <= 1000 {
		t.Fatalf("claim %d ignores the KV cache of a model with unknown metadata", c.RAM)
	}
}

// TestSyncDoesNotBlockHeartbeat: a slow join must not hold back the caller, and no grant is lost or applied twice.
func TestSyncDoesNotBlockHeartbeat(t *testing.T) {
	h := NewSlotHost(t.TempDir(), "http://127.0.0.1:1", "", "")
	release := make(chan struct{})
	var mu sync.Mutex
	var applied []string
	h.add = func(_ context.Context, _ *Runner, g management.SlotGrant) error {
		<-release
		mu.Lock()
		applied = append(applied, g.NodeID)
		mu.Unlock()
		return nil
	}
	start := time.Now()
	h.queueSync(nil, []management.SlotGrant{{NodeID: "a", Slot: 2}}, nil)
	h.queueSync(nil, []management.SlotGrant{{NodeID: "a", Slot: 2}, {NodeID: "b", Slot: 3}}, nil) // "a" repeated
	if time.Since(start) > 200*time.Millisecond {
		t.Fatal("queueSync waited for the join")
	}
	close(release)
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(applied) == 2 })
	mu.Lock()
	defer mu.Unlock()
	if applied[0] != "a" || applied[1] != "b" {
		t.Fatalf("applied %v", applied)
	}
}

// TestSyncDropsBeforeGrantAndOnlyOnce: a slot revoked and granted again in one answer is dropped first, so the new
// grant finds the slot free; a revoked device that stays listed until confirmed is dropped once.
func TestSyncDropsBeforeGrantAndOnlyOnce(t *testing.T) {
	h := NewSlotHost(t.TempDir(), "http://127.0.0.1:1", "", "")
	var mu sync.Mutex
	var order []string
	h.add = func(_ context.Context, _ *Runner, g management.SlotGrant) error {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, "add:"+g.NodeID)
		return nil
	}
	h.queueSync(nil, []management.SlotGrant{{NodeID: "new", Slot: 2}}, []string{"old"})
	waitFor(t, func() bool { _, dropped := h.slotAcks(); return len(dropped) == 1 })
	waitFor(t, func() bool { acks, _ := h.slotAcks(); return len(acks) == 1 && acks[0].OK })
	h.queueSync(nil, nil, []string{"old"}) // the central lists it again: not dropped a second time
	h.syncMu.Lock()
	queued := len(h.syncQueue)
	h.syncMu.Unlock()
	if queued != 0 {
		t.Fatalf("revoked device queued again: %d", queued)
	}
	_, dropped := h.slotAcks()
	h.slotAcked(nil, dropped)
	if _, again := h.slotAcks(); len(again) != 0 {
		t.Fatalf("confirmed drop reported again: %v", again)
	}
}

func TestWriteFileAtomicKeepsExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := writeFileAtomic(path, []byte("one"), false); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("two"), false); err == nil {
		t.Fatal("exclusive write replaced an existing identity")
	}
	if err := writeFileAtomic(path, []byte("three"), true); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "three" {
		t.Fatalf("content %q", data)
	}
}
