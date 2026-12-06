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
	state := management.StateDownloading
	var mu sync.Mutex
	l.mainReport = func() management.Report { mu.Lock(); defer mu.Unlock(); return management.Report{State: state} }
	released := make(chan struct{})
	go func() {
		l.waitForMain(context.Background(), 2)
		close(released)
	}()
	select {
	case <-released:
		t.Fatal("slot 2 planned while slot 0 still downloads")
	case <-time.After(300 * time.Millisecond):
	}
	mu.Lock()
	state = management.StateError // the download failed: nothing left to wait for
	mu.Unlock()
	select {
	case <-released:
	case <-time.After(3 * time.Second):
		t.Fatal("slot 2 still waiting after slot 0 failed")
	}
}

// TestSlowMainDownloadKeepsItsMemory: slot 2 is ready long before slot 0 has downloaded; it must not take the memory
// slot 0 needs, however long the download takes.
func TestSlowMainDownloadKeepsItsMemory(t *testing.T) {
	l := &MemoryLedger{}
	base := freeEngineURL(t)
	main, second := slotManager(t, base, 0, l), slotManager(t, base, 2, l)
	l.Register(0, MemClaim{})
	l.Register(2, MemClaim{})
	main.report.State = management.StateDownloading
	l.mainReport = main.Report
	second.report.Generation = "2"
	p := management.Plan{Generation: "2", Action: "start", Model: management.Model{Size: 9 * testGiB}}
	result := make(chan bool, 1)
	go func() {
		run, _, ok := second.beginRunWaiting(context.Background(), p, "", engine.Overrides{ForceCPU: true})
		if ok {
			run.cancel()
		}
		result <- ok
	}()
	select {
	case <-result:
		t.Fatal("slot 2 planned while slot 0 was still downloading")
	case <-time.After(1200 * time.Millisecond):
	}
	main.mu.Lock()
	main.report.State = management.StateStarting
	main.mu.Unlock()
	if !beginSlot(main, "1", 9*testGiB) {
		t.Fatal("main model did not get its memory")
	}
	waitFor(t, func() bool { return second.shortOfMemory("2") }) // refused next to the main model, now waiting
	select {
	case <-result:
		t.Fatal("slot 2 started next to the main model on 16 GiB")
	default:
	}
	main.update("1", stateUpdate{State: management.StateStopped}) // the main model stops and gives its memory back
	if !<-result {
		t.Fatal("slot 2 did not start after the main model gave its memory back")
	}
}

// TestWaitingSlotStartsWhenMemoryReturns: slot 3 found no memory next to slot 2; when slot 2 is revoked it plans again
// by itself.
func TestWaitingSlotStartsWhenMemoryReturns(t *testing.T) {
	l := &MemoryLedger{}
	base := freeEngineURL(t)
	holder, waiter := slotManager(t, base, 2, l), slotManager(t, base, 3, l)
	l.Register(2, MemClaim{})
	l.Register(3, MemClaim{})
	if !beginSlot(holder, "1", 9*testGiB) {
		t.Fatal("slot 2 must fit")
	}
	waiter.report.Generation = "3"
	p := management.Plan{Generation: "3", Action: "start", Model: management.Model{Size: 9 * testGiB}}
	result := make(chan bool, 1)
	go func() {
		run, _, ok := waiter.beginRunWaiting(context.Background(), p, "", engine.Overrides{ForceCPU: true})
		if ok {
			run.cancel()
		}
		result <- ok
	}()
	waitFor(t, func() bool { return waiter.shortOfMemory("3") })
	start := time.Now()
	l.Remove(2) // revoked
	if !<-result {
		t.Fatal("slot 3 gave up")
	}
	if time.Since(start) > memoryRetryMin/2 {
		t.Fatal("slot 3 waited for its timer instead of the notification")
	}
	if got := waiter.Report(); got.State != management.StateStarting || got.Error != "" {
		t.Fatalf("report after retry = %s/%q", got.State, got.Error)
	}
}

// TestStoppedSlotHoldsNothingAfterRestart: the persisted claim is only the start-time estimate; once the slot is
// stopped or failed it reserves nothing, as before a restart.
func TestStoppedSlotHoldsNothingAfterRestart(t *testing.T) {
	dir := t.TempDir()
	h := NewSlotHost(dir, "http://127.0.0.1:1", "", "")
	for _, k := range []int{0, 1, 2} {
		if err := os.MkdirAll(filepath.Dir(SlotStatePath(dir, k)), 0700); err != nil {
			t.Fatal(err)
		}
		h.rememberPlanned(k, MemClaim{RAM: uint64(k+1) * testGiB})
	}
	restarted := NewSlotHost(dir, "http://127.0.0.1:1", "", "")
	for _, k := range []int{0, 1, 2} {
		est := restarted.SavedEstimate(k)
		if est.RAM != uint64(k+1)*testGiB {
			t.Fatalf("slot %d estimate = %+v", k, est)
		}
		restarted.Ledger.Register(k, est)
	}
	if got := restarted.Ledger.Others(-1).RAM; got != 6*testGiB {
		t.Fatalf("estimates hold %d before the slots planned", got)
	}
	restarted.Ledger.Release(2) // slot 2 is stopped by the central
	if got := restarted.Ledger.Others(0).RAM; got != 2*testGiB {
		t.Fatalf("stopped slot still holds memory: %d", got)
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
