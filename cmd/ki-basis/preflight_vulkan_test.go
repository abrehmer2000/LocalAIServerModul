package main

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestVulkanProbe(t *testing.T) {
	t.Parallel()
	f := &fstest.MapFile{}
	for _, tt := range []struct {
		name  string
		files fstest.MapFS
		state string
		want  string
	}{
		{"nothing", fstest.MapFS{}, "warning", "libvulkan1"},
		{"loader only", fstest.MapFS{"usr/lib/x86_64-linux-gnu/libvulkan.so.1": f}, "warning", "nvidia_icd.json"},
		{"icd only", fstest.MapFS{"usr/share/vulkan/icd.d/nvidia_icd.json": f}, "warning", "vulkan-loader"},
		{"complete", fstest.MapFS{"usr/lib64/libvulkan.so.1": f, "etc/vulkan/icd.d/nvidia_icd.json": f}, "ok", "Modellstart"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			state, msg := vulkanProbe{fsys: tt.files}.check()
			if state != tt.state || !strings.Contains(msg, tt.want) {
				t.Fatalf("state=%s msg=%q", state, msg)
			}
		})
	}
}

func TestCheckVulkanOnlyOnLinux(t *testing.T) {
	t.Parallel()
	var o setupInspection
	o.checkVulkan("windows", vulkanProbe{fsys: fstest.MapFS{}})
	if len(o.Checks) != 0 {
		t.Fatalf("unexpected checks: %+v", o.Checks)
	}
	o = setupInspection{Ready: true}
	o.checkVulkan("linux", vulkanProbe{fsys: fstest.MapFS{}})
	if len(o.Checks) != 1 || o.Checks[0].State != "warning" || !o.Ready {
		t.Fatalf("checks: %+v", o.Checks)
	}
}
