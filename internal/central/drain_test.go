package central

import (
	"localaiserver/internal/config"
	"testing"
	"time"
)

func TestDrainTimeoutFollowsRequestTimeoutWithCap(t *testing.T) {
	for _, c := range []struct {
		seconds int
		want    time.Duration
	}{{90, 90 * time.Second}, {900, 10 * time.Minute}, {3600, 10 * time.Minute}} {
		if got := drainTimeout(config.Config{TimeoutSeconds: c.seconds}); got != c.want {
			t.Errorf("%d: %v", c.seconds, got)
		}
	}
}
