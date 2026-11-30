package gobuild

import "strings"

// tail is an io.Writer that keeps only the last limit bytes written to it.
// Compiler errors are at the end of the output; earlier lines can be dropped.
type tail struct {
	limit     int
	buf       []byte
	truncated bool
}

func newTail(limit int) *tail {
	return &tail{limit: limit}
}

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if excess := len(t.buf) - t.limit; excess > 0 {
		t.buf = append(t.buf[:0], t.buf[excess:]...)
		t.truncated = true
	}
	return len(p), nil
}

// String returns the kept output. Truncation can split a multi-byte
// character at the start; that fragment is dropped instead of being garbled.
func (t *tail) String() string {
	if t.truncated {
		return "…\n" + strings.ToValidUTF8(string(t.buf), "")
	}
	return string(t.buf)
}
