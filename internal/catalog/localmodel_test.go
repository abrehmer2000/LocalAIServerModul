package catalog

import (
	"strings"
	"testing"

	"localaiserver/internal/management"
)

func TestValidModelAcceptsLocalPinsOnlyWithMatchingHash(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	local := management.Model{
		ID: LocalAlias, Repository: LocalRepository, Filename: "mine.gguf", Commit: LocalCommit(sum), SHA256: sum, Size: 10,
	}
	if !ValidModel(local) {
		t.Fatal("local pin rejected")
	}
	for name, mutate := range map[string]func(*management.Model){
		"other hash":   func(m *management.Model) { m.SHA256 = strings.Repeat("cd", 32) },
		"other repo":   func(m *management.Model) { m.Repository = "other/repo" },
		"projector":    func(m *management.Model) { m.Filename = "mmproj-x.gguf" },
		"empty commit": func(m *management.Model) { m.Commit = "" },
	} {
		m := local
		mutate(&m)
		if ValidModel(m) {
			t.Errorf("%s accepted", name)
		}
	}
	entry := Profile{Name: "x", Alias: "x", Class: ClassStandard, Repository: "a/b", Filename: "c.gguf", License: "l", Local: true}
	if err := setLocal([]Profile{entry}); err == nil {
		t.Fatal("operator file may not declare a local entry")
	}
}
