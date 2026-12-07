package engine

import (
	"strings"
	"testing"
)

func validManifest() Manifest {
	return Manifest{
		Release: "b6500",
		License: "MIT",
		Variants: []Variant{{
			ID:          "linux-x64-cpu",
			Platform:    "linux-amd64",
			Accelerator: CPU,
			Archives: []Archive{{
				URL:    ReleaseBase + "b6500/llama-b6500-bin-ubuntu-x64.zip",
				SHA256: strings.Repeat("a", 64),
				Size:   1234,
			}},
		}},
	}
}

func TestValidateAcceptsWellFormedManifest(t *testing.T) {
	if err := validManifest().Validate(); err != nil {
		t.Fatal(err)
	}
	if got := validManifest().Variants[0].Archives[0].FileName(); got != "llama-b6500-bin-ubuntu-x64.zip" {
		t.Fatalf("FileName = %q", got)
	}
}

func TestValidateRejectsUntrustedOrIncompleteEntries(t *testing.T) {
	cases := map[string]func(*Manifest){
		"bad release":         func(m *Manifest) { m.Release = "latest" },
		"no license":          func(m *Manifest) { m.License = "" },
		"no variants":         func(m *Manifest) { m.Variants = nil },
		"foreign host":        func(m *Manifest) { m.Variants[0].Archives[0].URL = "https://example.com/b6500/x.zip" },
		"other release":       func(m *Manifest) { m.Variants[0].Archives[0].URL = ReleaseBase + "b6400/x.zip" },
		"nested path":         func(m *Manifest) { m.Variants[0].Archives[0].URL = ReleaseBase + "b6500/../x.zip" },
		"short checksum":      func(m *Manifest) { m.Variants[0].Archives[0].SHA256 = "abc" },
		"no size":             func(m *Manifest) { m.Variants[0].Archives[0].Size = 0 },
		"unknown platform":    func(m *Manifest) { m.Variants[0].Platform = "plan9-amd64" },
		"unknown accelerator": func(m *Manifest) { m.Variants[0].Accelerator = "tpu" },
		"no archives":         func(m *Manifest) { m.Variants[0].Archives = nil },
		"duplicate id":        func(m *Manifest) { m.Variants = append(m.Variants, m.Variants[0]) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := validManifest()
			mutate(&m)
			if err := m.Validate(); err == nil {
				t.Fatal("Validate succeeded, want error")
			}
		})
	}
}

func TestParseRejectsUnknownFields(t *testing.T) {
	if _, err := Parse([]byte(`{"release":"b6500","license":"MIT","variants":[],"mirror":"x"}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
}
