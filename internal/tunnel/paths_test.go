package tunnel

import (
	"context"
	"localaiserver/internal/management"
	"net/http"
	"strings"
	"testing"
	"time"
)

func roundTrip(t *testing.T, b *Broker, node, path, affinity string) (Task, error) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://agent.invalid"+path, strings.NewReader("{}"))
	if affinity != "" {
		req.Header.Set(management.AffinityHeader, affinity)
	}
	errc := make(chan error, 1)
	go func() {
		resp, err := b.Transport(node).RoundTrip(req)
		if err == nil {
			resp.Body.Close()
		}
		errc <- err
	}()
	pctx, pcancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer pcancel()
	task, err := b.Poll(pctx, node)
	if err != nil {
		cancel()
		return Task{}, <-errc
	}
	return task, nil
}

func TestTaskPreservesPathAndAffinity(t *testing.T) {
	b := New()
	defer b.Close()
	task, err := roundTrip(t, b, "n", "/v1/messages", "ABcd0123")
	if err != nil {
		t.Fatal(err)
	}
	if task.Path != "/v1/messages" || task.Affinity != "ABcd0123" || !task.Valid() {
		t.Fatalf("%+v", task)
	}
}

func TestDisallowedPathAndAffinityRejected(t *testing.T) {
	b := New()
	defer b.Close()
	if _, err := roundTrip(t, b, "n", "/v1/embeddings", ""); err == nil {
		t.Fatal("path accepted")
	}
	if _, err := roundTrip(t, b, "n", "/v1/messages", "not-hex"); err == nil {
		t.Fatal("affinity accepted")
	}
	if _, err := roundTrip(t, b, "n", "/v1/messages", strings.Repeat("a", 65)); err == nil {
		t.Fatal("long affinity accepted")
	}
	if (Task{Path: "/v1/x"}).Valid() {
		t.Fatal("invalid task valid")
	}
}

func TestPerNodeCapacity(t *testing.T) {
	b := New()
	defer b.Close()
	b.SetCapacity("n", 2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	try := func(node string) error {
		c, done := context.WithTimeout(ctx, 100*time.Millisecond)
		defer done()
		req, _ := http.NewRequestWithContext(c, "POST", "https://agent.invalid/v1/messages", strings.NewReader("{}"))
		_, err := b.Transport(node).RoundTrip(req)
		return err
	}
	for i := 0; i < 2; i++ {
		go try("n")
	}
	deadline := time.Now().Add(time.Second)
	for {
		b.mu.Lock()
		n := len(b.jobs)
		b.mu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("jobs not queued")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := try("n"); err != ErrCapacity {
		t.Fatal(err)
	}
	if err := try("other"); err == ErrCapacity {
		t.Fatal("limit leaked across nodes")
	}
}
