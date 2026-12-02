package pool

import (
	"context"
	"fmt"
	"localaiserver/internal/config"
	"runtime"
	"sync"
	"testing"
	"time"
)

func newQ(t *testing.T, capacity, maxQ int) *Pool {
	t.Helper()
	p, err := New([]config.Node{{ID: "a", Model: "m", Capacity: capacity}})
	if err != nil {
		t.Fatal(err)
	}
	p.SetQueueLimits(maxQ, time.Minute)
	t.Cleanup(p.Close)
	return p
}

// eventually polls cond until it holds; the deadline only bounds a hung test, never orders events.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitQueued(t *testing.T, p *Pool, n int) {
	t.Helper()
	eventually(t, fmt.Sprintf("%d queued waiters", n), func() bool { return p.Snapshot()[0].Queued == n })
}

func TestAcquireWaitManyWaiters(t *testing.T) {
	p := newQ(t, 2, 1000)
	var wg sync.WaitGroup
	var mu sync.Mutex
	peak, cur, done := 0, 0, 0
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, rel, err := p.AcquireWait(context.Background(), "m", Request{Key: fmt.Sprint("k", i%5)})
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			cur++
			peak = max(peak, cur)
			mu.Unlock()
			runtime.Gosched() // lets other holders overlap so peak concurrency is observable
			mu.Lock()
			cur--
			done++
			mu.Unlock()
			rel(OutcomeOK)
		}(i)
	}
	wg.Wait()
	if done != 100 || peak > 2 {
		t.Fatalf("done=%d peak=%d", done, peak)
	}
	if s := p.Snapshot()[0]; s.Active != 0 || s.Queued != 0 {
		t.Fatalf("leak: %+v", s)
	}
}

func TestQueueFullAndTimeout(t *testing.T) {
	p := newQ(t, 1, 1)
	_, rel, _ := p.AcquireWait(context.Background(), "m", Request{})
	defer rel(OutcomeOK)
	p.SetQueueLimits(1, 100*time.Millisecond)
	errc := make(chan error, 1)
	go func() { _, _, err := p.AcquireWait(context.Background(), "m", Request{Key: "x"}); errc <- err }()
	waitQueued(t, p, 1)
	if _, _, err := p.AcquireWait(context.Background(), "m", Request{Key: "y"}); err != ErrQueueFull {
		t.Fatalf("want ErrQueueFull, got %v", err)
	}
	if err := <-errc; err != ErrWaitTimeout {
		t.Fatalf("want ErrWaitTimeout, got %v", err)
	}
	waitQueued(t, p, 0)
}

func enqueue(t *testing.T, p *Pool, out chan<- string, name string, r Request, want int) {
	go func() {
		_, rel, err := p.AcquireWait(context.Background(), "m", r)
		if err != nil {
			t.Error(err)
			return
		}
		out <- name
		rel(OutcomeOK)
	}()
	waitQueued(t, p, want)
}

func TestInteractiveBeatsBackgroundAndRoundRobin(t *testing.T) {
	p := newQ(t, 1, 100)
	_, hold, _ := p.AcquireWait(context.Background(), "m", Request{})
	out := make(chan string, 10)
	enqueue(t, p, out, "bg1", Request{Key: "z", Class: Background}, 1)
	enqueue(t, p, out, "a1", Request{Key: "a"}, 2)
	enqueue(t, p, out, "a2", Request{Key: "a"}, 3)
	enqueue(t, p, out, "a3", Request{Key: "a"}, 4)
	enqueue(t, p, out, "b1", Request{Key: "b"}, 5)
	hold(OutcomeOK)
	want := []string{"a1", "b1", "a2", "a3", "bg1"}
	for i := range want {
		select {
		case got := <-out:
			if got != want[i] {
				t.Fatalf("position %d: got %s want %s", i, got, want[i])
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("stuck at %d", i)
		}
	}
}

func TestCancelledWaiterLeaksNothing(t *testing.T) {
	p := newQ(t, 1, 100)
	_, hold, _ := p.AcquireWait(context.Background(), "m", Request{})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, _, err := p.AcquireWait(ctx, "m", Request{Key: "x"}); errc <- err }()
	waitQueued(t, p, 1)
	cancel()
	if err := <-errc; err != context.Canceled {
		t.Fatal(err)
	}
	waitQueued(t, p, 0)
	hold(OutcomeOK)
	if s := p.Snapshot()[0]; s.Active != 0 {
		t.Fatalf("slot leaked: %+v", s)
	}
	// handoff race: cancel while the slot is being released
	for i := 0; i < 200; i++ {
		_, h, _ := p.AcquireWait(context.Background(), "m", Request{})
		c, cc := context.WithCancel(context.Background())
		done := make(chan func(Outcome), 1)
		go func() {
			_, rel, err := p.AcquireWait(c, "m", Request{Key: "r"})
			if err != nil {
				rel = nil
			}
			done <- rel
		}()
		waitQueued(t, p, 1)
		go cc()
		go h(OutcomeOK)
		if rel := <-done; rel != nil {
			rel(OutcomeOK)
		}
		cc()
		eventually(t, fmt.Sprintf("iteration %d to drain", i), func() bool {
			s := p.Snapshot()[0]
			return s.Active == 0 && s.Queued == 0
		})
	}
}

func TestCapacityIncreaseWakesWaiters(t *testing.T) {
	p := newQ(t, 1, 100)
	_, hold, _ := p.AcquireWait(context.Background(), "m", Request{})
	defer hold(OutcomeOK)
	out := make(chan string, 2)
	enqueue(t, p, out, "w1", Request{Key: "a"}, 1)
	p.SetCapacity("a", 2, 0)
	select {
	case <-out:
	case <-time.After(2 * time.Second):
		t.Fatal("waiter not woken")
	}
}
