package proc

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// The test binary doubles as the child process: with PROC_TEST_ROLE set it
// behaves as described instead of running tests.
func TestMain(m *testing.M) {
	switch os.Getenv("PROC_TEST_ROLE") {
	case "sleeper":
		// Write our PID so the test can check we are gone, then sleep.
		os.WriteFile(os.Getenv("PROC_TEST_PIDFILE"), []byte(strconv.Itoa(os.Getpid())), 0o644)
		time.Sleep(time.Minute)
		os.Exit(0)
	case "parent":
		// Start a grandchild the way the core starts llama-server, then sleep.
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "PROC_TEST_ROLE=sleeper")
		child.Start()
		time.Sleep(time.Minute)
		os.Exit(0)
	case "exit3":
		os.Exit(3)
	}
	os.Exit(m.Run())
}

func helper(t *testing.T, role string) (*exec.Cmd, string) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "PROC_TEST_ROLE="+role, "PROC_TEST_PIDFILE="+pidFile)
	return cmd, pidFile
}

func TestExitCodeIsReported(t *testing.T) {
	cmd, _ := helper(t, "exit3")
	p, err := Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	<-p.Exited()
	if p.Err() == nil {
		t.Fatal("exit code 3 reported as success")
	}
}
