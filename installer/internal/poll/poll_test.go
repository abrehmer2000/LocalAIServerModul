package poll

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestUntilSucceedsOnceCheckIsDone(t *testing.T) {
	calls := 0
	err := Until(context.Background(), time.Second, time.Millisecond, "server", func(context.Context) (bool, error) {
		calls++
		return calls == 3, nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("calls %d, err %v", calls, err)
	}
}

func TestUntilReportsLastErrorOnTimeout(t *testing.T) {
	boom := errors.New("connection refused")
	err := Until(context.Background(), 20*time.Millisecond, time.Millisecond, "server", func(context.Context) (bool, error) {
		return false, boom
	})
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "server") {
		t.Fatalf("error %v", err)
	}
}
