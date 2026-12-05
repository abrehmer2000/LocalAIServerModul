package central

import (
	"reflect"
	"testing"
)

func TestAgentCommandDetaches(t *testing.T) {
	t.Parallel()
	cmd := agentCommand("/bin/ki-basis", "/d", true)
	if cmd.SysProcAttr == nil || !sysProcDetached(cmd.SysProcAttr) {
		t.Fatal("agent child shares the parent's session or process group")
	}
	want := []string{"/bin/ki-basis", "agent-ui", "--open-browser=false", "--quiet-setup", "--dir", "/d"}
	if !reflect.DeepEqual(cmd.Args, want) {
		t.Fatalf("args = %v", cmd.Args)
	}
}

func TestOrderAgentDirs(t *testing.T) {
	t.Parallel()
	got := orderAgentDirs("linux", "/home/u/.config", true)
	if got[0] != packagedAgentDir || len(got) != 2 {
		t.Fatalf("packaged order = %v", got)
	}
	if got = orderAgentDirs("linux", "/home/u/.config", false); got[0] == packagedAgentDir {
		t.Fatalf("user order = %v", got)
	}
}
