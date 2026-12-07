package install

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// recordFile sits in the program directory and describes the installation.
const recordFile = "install.json"

// recordSchema is raised whenever Record changes incompatibly.
const recordSchema = 1

// Record describes an installation for later updates and for support. The
// paths of shortcuts and menu entries are not recorded: they follow from the
// Layout, so uninstalling also works after an interrupted installation and a
// modified record cannot make it delete other files.
type Record struct {
	Schema      int       `json:"schema"`
	InstalledAt time.Time `json:"installed_at"`
	Engine      Engine    `json:"engine"`
}

// Engine records the installed inference engine build.
type Engine struct {
	Release string `json:"release"`
	Variant string `json:"variant"`
	Version string `json:"version"`
}

// RecordPath is where the record of l is stored.
func (l Layout) RecordPath() string {
	return filepath.Join(l.ProgramDir, recordFile)
}

// ReadRecord loads the record of an existing installation.
func ReadRecord(l Layout) (Record, error) {
	data, err := os.ReadFile(l.RecordPath())
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return Record{}, fmt.Errorf("%s: %w", recordFile, err)
	}
	if r.Schema != recordSchema {
		return Record{}, fmt.Errorf("%s: schema %d, want %d", recordFile, r.Schema, recordSchema)
	}
	return r, nil
}

// WriteRecord stores r in the program directory; it is the last step of an
// installation.
func WriteRecord(l Layout, r Record) error {
	r.Schema = recordSchema
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(l.RecordPath(), append(data, '\n'), 0o644)
}
