package gateway

// SSE relay of upstream streams to the client, with idle-stall detection.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"localaiserver/internal/event"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// clientError marks a failure to write to the client; it never counts against the node.
type clientError struct{ error }

func (c clientError) Unwrap() error { return c.error }

// idleWatch cancels a stream when upstream sends no bytes for d.
type idleWatch struct {
	t     *time.Timer
	d     time.Duration
	fired atomic.Bool
}

func newIdleWatch(d time.Duration, cancel context.CancelFunc) *idleWatch {
	w := &idleWatch{d: d}
	w.t = time.AfterFunc(d, func() {
		w.fired.Store(true)
		cancel()
	})
	return w
}

type idleReader struct {
	r io.Reader
	w *idleWatch
}

func (i idleReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	if n > 0 {
		i.w.t.Reset(i.w.d)
	}
	return n, err
}

// relayStream copies an upstream SSE stream to the client event by event and fills in the
// audit event. The result tells the caller how to treat the node.
func (g *Gateway) relayStream(
	ctx context.Context,
	cancel context.CancelFunc,
	w http.ResponseWriter,
	resp *http.Response,
	model string,
	e *event.Event,
	d dialect,
) faultKind {
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		d.writeErr(w, 502, "invalid_upstream", "Expected SSE response")
		return faultServer
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	// llama-server streams tokens continuously, so 60 s without any byte is a real stall, not
	// a slow model. It counts as one failure per stalled stream (one release per request).
	idle := newIdleWatch(g.idleTimeout, cancel)
	defer idle.t.Stop()
	rl := &sseRelay{w: w, rc: http.NewResponseController(w), model: model, e: e, d: d}
	err := rl.pump(bufio.NewScanner(idleReader{resp.Body, idle}))
	return finishStream(ctx, rl, idle, err)
}

// finishStream records the audit outcome of a relayed stream and answers a truncated one.
func finishStream(ctx context.Context, rl *sseRelay, idle *idleWatch, err error) faultKind {
	e := rl.e
	var clientErr clientError
	fault := faultTransport
	switch {
	case rl.done && err == nil:
		e.Type = "inference.completed"
		e.Status = 200
		e.Outcome = "completed"
		return faultOK
	case idle.fired.Load():
		e.Outcome = "upstream_idle_timeout"
		e.Status = 504
	case errors.As(err, &clientErr):
		e.Outcome = "client_disconnected"
		e.Status = 200
		return faultNone
	case ctx.Err() != nil:
		e.Outcome = "timeout_or_cancelled"
		fault = faultNone
	case errors.Is(err, errInvalidUpstream), errors.Is(err, bufio.ErrTooLong):
		e.Outcome = "stream_interrupted"
		fault = faultServer
	default:
		e.Outcome = "stream_interrupted"
	}
	if !rl.begun {
		rl.d.writeErr(rl.w, 502, "stream_interrupted", "Inference stream interrupted")
		return fault
	}
	e.Status = 200
	// A truncated stream never completes. The terminal error is content-free.
	_ = rl.rc.SetWriteDeadline(time.Now().Add(streamErrWriteDeadline))
	_, _ = io.WriteString(rl.w, rl.d.streamErr)
	_ = rl.rc.Flush()
	return fault
}

// sseRelay holds the state of one relayed SSE stream.
type sseRelay struct {
	w     http.ResponseWriter
	rc    *http.ResponseController
	model string
	e     *event.Event
	d     dialect
	name  string
	data  strings.Builder
	begun bool
	done  bool
}

// pump reads SSE lines and emits one event per blank line until a terminal event or an error.
func (s *sseRelay) pump(scanner *bufio.Scanner) error {
	scanner.Buffer(make([]byte, 4096), maxSSEEvent)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if err := s.emit(); err != nil || s.done {
				return err
			}
		case strings.HasPrefix(line, "event:"):
			s.name = strings.TrimSpace(strings.TrimPrefix(line, "event:")) // only the last one counts
		case strings.HasPrefix(line, "data:"):
			if s.data.Len()+len(line) > maxSSEEvent {
				return errInvalidUpstream
			}
			s.data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			s.data.WriteByte('\n')
		}
	}
	return scanner.Err()
}

// emit rewrites the buffered event for the client dialect and writes it.
func (s *sseRelay) emit() error {
	evName := s.name
	s.name = ""
	if s.data.Len() == 0 {
		return nil
	}
	if !sseNameRE.MatchString(evName) {
		evName = ""
	}
	outName, out, terminal, err := s.d.event(evName, strings.TrimSuffix(s.data.String(), "\n"), s.model, s.e)
	s.data.Reset()
	if err != nil {
		return errInvalidUpstream
	}
	s.done = terminal
	s.begun = true
	return s.write(outName, out)
}

func (s *sseRelay) write(name string, data string) error {
	if err := s.rc.SetWriteDeadline(time.Now().Add(streamWriteDeadline)); err != nil {
		return clientError{err}
	}
	if name != "" {
		if _, err := fmt.Fprintf(s.w, "event: %s\n", name); err != nil {
			return clientError{err}
		}
	}
	if _, err := fmt.Fprintf(s.w, "data: %s\n\n", data); err != nil {
		return clientError{err}
	}
	if err := s.rc.Flush(); err != nil {
		return clientError{err}
	}
	return nil
}
