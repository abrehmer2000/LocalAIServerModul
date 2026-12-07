//go:build !windows

package proc

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// alive reports whether pid still exists (and is not a reaped zombie of ours).
func alive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

// On Windows the job object of the confining process ends descendants;
// the CI lifecycle test covers that.
func TestStopEndsTheWholeGroup(t *testing.T) {
	cmd, pidFile := helper(t, "parent")
	p, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	var grandchild int
	deadline := time.Now().Add(10 * time.Second)
	for grandchild == 0 && time.Now().Before(deadline) {
		raw, _ := os.ReadFile(pidFile)
		grandchild, _ = strconv.Atoi(string(raw))
		time.Sleep(20 * time.Millisecond)
	}
	if grandchild == 0 {
		t.Fatal("grandchild did not start")
	}
	p.Stop(5 * time.Second)
	select {
	case <-p.Exited():
	default:
		t.Fatal("Stop returned before the process ended")
	}
	deadline = time.Now().Add(5 * time.Second)
	for alive(grandchild) {
		if time.Now().After(deadline) {
			t.Fatal("grandchild survived Stop")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
