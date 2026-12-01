package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRuntimeEnvironmentIsMinimal(t *testing.T) {
	key := "LD_LIBRARY_PATH"
	if runtime.GOOS == "windows" {
		key = "PATH"
	} else if runtime.GOOS == "darwin" {
		key = "DYLD_LIBRARY_PATH"
	}
	bin := filepath.Join("opt", "llama", "llama-server")
	env := runtimeEnvironment(bin, []string{
		"PATH=/usr/bin", "HOME=/root", "HTTPS_PROXY=http://user:secret@proxy", "AWS_SECRET_ACCESS_KEY=x",
		"CUDA_VISIBLE_DEVICES=1", "GGML_CUDA_ENABLE_UNIFIED_MEMORY=1", "HIP_VISIBLE_DEVICES=0", "KIB_ADMIN_KEY=zzz",
		"CUDA_DEVICE_ORDER=FASTEST_FIRST", key + "=/old",
	})
	got := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		got[k] = v
	}
	for _, bad := range []string{"HTTPS_PROXY", "AWS_SECRET_ACCESS_KEY", "KIB_ADMIN_KEY"} {
		if _, ok := got[bad]; ok {
			t.Errorf("%s leaked into the engine environment", bad)
		}
	}
	for _, name := range []string{"HOME", "CUDA_VISIBLE_DEVICES", "GGML_CUDA_ENABLE_UNIFIED_MEMORY", "HIP_VISIBLE_DEVICES"} {
		if _, ok := got[name]; !ok && !(runtime.GOOS == "windows" && name == "HOME") {
			t.Errorf("%s missing", name)
		}
	}
	if got["CUDA_DEVICE_ORDER"] != "PCI_BUS_ID" {
		t.Error("device order not forced")
	}
	if !strings.HasPrefix(got[key], filepath.Dir(bin)+string(os.PathListSeparator)) || !strings.HasSuffix(got[key], "old") {
		t.Errorf("library path %q", got[key])
	}
	if lib := runtimeEnvironment(bin, nil); len(lib) != 2 {
		t.Errorf("empty environment: %v", lib)
	}
}
