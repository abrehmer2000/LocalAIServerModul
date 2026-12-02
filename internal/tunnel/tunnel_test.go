package tunnel

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestStreamingOwnershipAndCancellation(t *testing.T) {
	b := New()
	defer b.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", "https://agent.invalid/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	result := make(chan *http.Response, 1)
	go func() {
		r, e := b.Transport("one").RoundTrip(req)
		if e == nil {
			result <- r
		}
	}()
	task, e := b.Poll(ctx, "one")
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := b.Context("two", task.ID); ok {
		t.Fatal("other node sees job")
	}
	if err := b.Deliver(ctx, "two", task.ID, 200, "text/event-stream", strings.NewReader("wrong")); err == nil {
		t.Fatal("other node completed job")
	}
	reader, writer := io.Pipe()
	upload := make(chan error, 1)
	go func() { upload <- b.Deliver(ctx, "one", task.ID, 200, "text/event-stream", reader) }()
	var resp *http.Response
	select {
	case resp = <-result:
	case <-time.After(time.Second):
		t.Fatal("headers blocked on response body")
	}
	go func() { io.WriteString(writer, "data: first\n\n") }()
	text := make(chan string, 1)
	go func() { line, _ := bufio.NewReader(resp.Body).ReadString('\n'); text <- line }()
	select {
	case line := <-text:
		if line != "data: first\n" {
			t.Fatal(line)
		}
	case <-time.After(time.Second):
		t.Fatal("stream buffered")
	}
	jobctx, _ := b.Context("one", task.ID)
	resp.Body.Close()
	select {
	case <-jobctx.Done():
	case <-time.After(time.Second):
		t.Fatal("disconnect not propagated")
	}
	writer.Close()
	reader.Close()
	select {
	case <-upload:
	case <-time.After(time.Second):
		t.Fatal("upload did not stop")
	}
}

// waitJobs blocks until n jobs are registered; the deadline only bounds a hung test.
func waitJobs(t *testing.T, b *Broker, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		b.mu.Lock()
		got := len(b.jobs)
		b.mu.Unlock()
		if got >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("jobs not queued: %d of %d", got, n)
		}
		time.Sleep(time.Millisecond)
	}
}

func roundTripAsync(b *Broker, node string) chan error {
	res := make(chan error, 1)
	req, _ := http.NewRequest("POST", "https://agent.invalid/v1/chat/completions", strings.NewReader(`{}`))
	go func() {
		r, err := b.Transport(node).RoundTrip(req)
		if r != nil {
			r.Body.Close()
		}
		res <- err
	}()
	return res
}

func TestCancelNodeFailsPendingAndPickedUpJobs(t *testing.T) {
	b := New()
	defer b.Close()
	pending := roundTripAsync(b, "n")
	pickedUp := roundTripAsync(b, "n")
	waitJobs(t, b, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := b.Poll(ctx, "n"); err != nil { // claims one job, delivers nothing
		t.Fatal(err)
	}
	b.CancelNode("n")
	for i, c := range []chan error{pending, pickedUp} {
		select {
		case err := <-c:
			if err == nil {
				t.Fatalf("job %d succeeded", i)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("job %d still waiting after CancelNode", i)
		}
	}
}

// A claimed job may take long before its response headers arrive (prompt processing on
// CPU, non-streaming answers); the broker must not give up on it by itself.
func TestSlowClaimedJobIsNotAbandoned(t *testing.T) {
	b := New()
	defer b.Close()
	res := roundTripAsync(b, "n")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	task, err := b.Poll(ctx, "n")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-res:
		t.Fatalf("claimed job ended before delivery: %v", err)
	case <-time.After(200 * time.Millisecond): // stands in for a long prefill
	}
	// roundTripAsync closes the body as soon as the headers arrive, so the upload itself may
	// end early; what matters is that the late response reaches the caller.
	go b.Deliver(ctx, "n", task.ID, 200, "application/json", strings.NewReader(`{}`))
	if err = <-res; err != nil {
		t.Fatal("late response not returned:", err)
	}
}
