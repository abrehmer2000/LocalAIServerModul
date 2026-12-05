package engine

import (
	"reflect"
	"strconv"
	"testing"
)

func TestArgs(t *testing.T) {
	th := strconv.Itoa(PhysicalCores())
	var baseCR func(cr, ctx, par string, fa bool, kv string, tail ...string) []string
	base := func(ctx, par string, fa bool, kv string, tail ...string) []string {
		return baseCR("256", ctx, par, fa, kv, tail...)
	}
	baseCR = func(cr, ctx, par string, fa bool, kv string, tail ...string) []string {
		a := []string{
			"--model",
			"m.gguf",
			"--alias",
			"a",
			"--host",
			"127.0.0.1",
			"--port",
			"8080",
			"--ctx-size",
			ctx,
			"--parallel",
			par,
			"--kv-unified",
		}
		if cr != "" {
			a = append(a, "--cache-reuse", cr)
		}
		if fa {
			a = append(a, "-fa", "on")
		}
		a = append(a, "--cache-type-k", kv, "--cache-type-v", kv, "--threads", th, "--threads-batch", th)
		a = append(a, tail...)
		return append(a, "--jinja", "--metrics")
	}
	tests := []struct {
		name string
		p    Profile
		want []string
	}{
		{"zero", Profile{}, base("8192", "1", false, "q8_0", "--fit", "on", "--log-verbosity", "4")},
		{"slots", Profile{Slots: 4, CtxPerSlot: 4096, FlashAttn: true}, base("16384", "4", true, "q8_0", "--fit", "on", "--log-verbosity", "4")},
		{"clamp low", Profile{Slots: -3, CtxPerSlot: 10}, base("512", "1", false, "q8_0", "--fit", "on", "--log-verbosity", "4")},
		{"clamp high", Profile{Slots: 100, CtxPerSlot: 999999}, base("1048576", "64", false, "q8_0", "--fit", "on", "--log-verbosity", "4")},
		{"cpu", Profile{GPU: "cpu", FlashAttn: true}, base("8192", "1", true, "q8_0", "--n-gpu-layers", "0", "--fit", "off")},
		{"bad kv", Profile{KVCacheType: "zzz"}, base("8192", "1", false, "q8_0", "--fit", "on", "--log-verbosity", "4")},
		{"reuse custom", Profile{CacheReuse: 64}, baseCR("64", "8192", "1", false, "q8_0", "--fit", "on", "--log-verbosity", "4")},
		{"reuse off", Profile{CacheReuse: -1}, baseCR("", "8192", "1", false, "q8_0", "--fit", "on", "--log-verbosity", "4")},
		{"f16 moe", Profile{KVCacheType: "f16", CPUMoE: 6},
			base("8192", "1", false, "f16", "--fit", "on", "--log-verbosity", "4", "--n-cpu-moe", "6")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Args(tc.p, "m.gguf", "a", "127.0.0.1", "8080")
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got  %v\nwant %v", got, tc.want)
			}
			if !reflect.DeepEqual(got, Args(tc.p, "m.gguf", "a", "127.0.0.1", "8080")) {
				t.Fatal("not deterministic")
			}
		})
	}
}

func TestThreadsOverride(t *testing.T) {
	a := Args(Profile{Threads: 7}, "m", "a", "h", "1")
	n := 0
	for i, s := range a {
		if (s == "--threads" || s == "--threads-batch") && a[i+1] == "7" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("threads override missing: %v", a)
	}
}
