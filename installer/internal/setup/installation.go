// Package setup turns the building blocks (bundle, hardware, engine,
// install) into the concrete steps the user watches during installation
// and uninstallation.
package setup

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"time"

	"localaiserver/installer/internal/bundle"
	"localaiserver/installer/internal/core"
	"localaiserver/installer/internal/engine"
	"localaiserver/installer/internal/gobuild"
	"localaiserver/installer/internal/hardware"
	"localaiserver/installer/internal/install"
	"localaiserver/installer/internal/launcher"
	"localaiserver/installer/internal/proc"
	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/source"
)

// Reporter receives progress; *progress.Tracker implements it.
type Reporter interface {
	bundle.Reporter
	Note(id, note string)
	Skip(id, note string)
}

// Step IDs after the build steps of package bundle, and of the removal.
const (
	stepHardware = "hardware"
	stepCheck    = "check"
	stepStop     = "stop"
	stepBackup   = "backup"
	stepEngine   = "engine"
	stepPrograms = "programs"
	stepEntries  = "entries"
	stepCentral  = "central"
	stepAgent    = "agent"
	stepStart    = "start"
	stepFinish   = "finish"
	stepData     = "data"
	stepCache    = "cache"
)

// Config describes what to install where.
type Config struct {
	Source    source.Layout
	Toolchain *gobuild.Toolchain
	// Target is where to install. Its CacheDir must be the bootstrap's cache
	// directory, which holds the staging area.
	Target    install.Layout
	Installer string // the running installer program, copied for uninstalling
	Client    *http.Client
}

// Installation installs KI-Basis from a source tree for the current user.
type Installation struct {
	Config
	// Reporter receives progress. It is set after NewInstallation, because
	// a progress tracker is usually created from Steps.
	Reporter Reporter

	components []bundle.Component
	machine    hardware.Report // measured by Prepare, used by Install
	manifest   engine.Manifest
	engine     engine.Installed

	// State between the steps of Install.
	role             launcher.Role
	wasRunning       bool   // KI-Basis ran before; start it again on a rollback
	backup           string // data backup of an update
	placed           bool   // programs replaced; a failure now needs a rollback
	local            launcher.Config
	admin            *core.Admin
	temporaryCentral *proc.Process
}

// NewInstallation plans an installation.
func NewInstallation(c Config) *Installation {
	s := &Installation{Config: c}
	s.components = bundle.Components(c.Source, c.Target.Platform, s.staging())
	return s
}

func (s *Installation) staging() string { return filepath.Join(s.Target.CacheDir, "staging") }

// Steps lists every step of Prepare and Install, in order.
func (s *Installation) Steps() []progress.Step {
	return append(bundle.Steps(s.components),
		progress.Step{ID: stepHardware, Title: "Rechner prüfen"},
		progress.Step{ID: stepCheck, Title: "Einrichtung prüfen"},
		progress.Step{ID: stepEngine, Title: "KI-Laufzeit laden und prüfen"},
		progress.Step{ID: stepStop, Title: "Laufendes KI-Basis beenden"},
		progress.Step{ID: stepBackup, Title: "Daten sichern"},
		progress.Step{ID: stepPrograms, Title: "Programme einrichten"},
		progress.Step{ID: stepEntries, Title: "Verknüpfungen anlegen"},
		progress.Step{ID: stepCentral, Title: "Zentrale einrichten"},
		progress.Step{ID: stepAgent, Title: "Diesen Rechner als KI-Server anmelden"},
		progress.Step{ID: stepStart, Title: "KI-Basis starten"},
		progress.Step{ID: stepFinish, Title: "Installation abschließen"},
	)
}

// Prepare builds the programs and assesses the computer. It changes nothing
// outside the installer's cache.
func (s *Installation) Prepare(ctx context.Context) (hardware.Assessment, error) {
	if err := bundle.ResetStaging(s.staging()); err != nil {
		return hardware.Assessment{}, err
	}
	if err := bundle.Build(ctx, s.Toolchain, s.components, s.Reporter); err != nil {
		return hardware.Assessment{}, err
	}
	var assessment hardware.Assessment
	err := s.step(stepHardware, func() (string, error) {
		s.machine = hardware.Probe(ctx, s.Target.Root)
		assessment = hardware.Assess(s.machine, hardware.Gemma4)
		return "", nil
	})
	return assessment, err
}

// Install loads the engine, puts everything in place and sets KI-Basis up
// for role. The order keeps a running KI-Basis untouched as long as
// possible: the choice is checked and the engine is loaded (into the staging
// area) before anything is stopped. A failure after stopping starts the
// previous installation again (see update.go).
func (s *Installation) Install(ctx context.Context, role launcher.Role) error {
	s.role = role
	defer s.stopTemporaryCentral() // after a failure in the middle
	steps := []struct {
		id  string
		run func() (string, error)
	}{
		{stepCheck, func() (string, error) { return "", s.planLocal() }},
		{stepEngine, func() (string, error) { return s.installEngine(ctx) }},
		{stepStop, func() (string, error) { return s.stopRunning(ctx) }},
		{stepBackup, s.backUpData},
		{stepPrograms, func() (string, error) { return "", s.placePrograms() }},
		{stepEntries, func() (string, error) { return "", install.CreateEntries(s.Target) }},
		{stepCentral, func() (string, error) { return s.setUpCentral(ctx) }},
		{stepAgent, func() (string, error) { return s.enrollAgent(ctx) }},
		{stepStart, func() (string, error) { return s.startLocal(ctx) }},
		{stepFinish, func() (string, error) { return "", s.finish() }},
	}
	for _, st := range steps {
		if err := s.step(st.id, st.run); err != nil {
			return s.recover(ctx, err)
		}
	}
	return nil
}

func (s *Installation) installEngine(ctx context.Context) (string, error) {
	var err error
	if s.manifest, err = engine.Pinned(); err != nil {
		return "", err
	}
	in := engine.Installer{
		Client:   s.Client,
		CacheDir: s.Target.CacheDir,
		Progress: func(v engine.Variant, received, total int64) {
			s.Reporter.Note(stepEngine, fmt.Sprintf("%s: %d von %d MB", acceleratorName(v.Accelerator), received>>20, total>>20))
		},
	}
	s.engine, err = in.Install(ctx, s.manifest.Candidates(s.machine), filepath.Join(s.staging(), bundle.EngineDir))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("llama.cpp %s · %s", s.manifest.Release, acceleratorName(s.engine.Variant.Accelerator)), nil
}

func (s *Installation) placePrograms() error {
	err := install.Place(s.Target, s.staging(), s.Installer)
	if errors.Is(err, install.ErrInUse) {
		return fmt.Errorf("KI-Basis läuft noch. Bitte beenden und die Installation erneut starten. (%w)", err)
	}
	s.placed = err == nil
	return err
}

// finish writes the record that marks the installation complete and frees
// the space taken by the Go toolchain, caches and downloads.
func (s *Installation) finish() error {
	record := install.Record{
		InstalledAt: time.Now().UTC(),
		Engine:      install.Engine{Release: s.manifest.Release, Variant: s.engine.Variant.ID, Version: s.engine.Version},
	}
	// From here on the new installation stands: drop what a rollback needs.
	if err := install.CommitPrograms(s.Target); err != nil {
		return err
	}
	s.placed = false
	if err := install.PruneBackups(s.Target, backupsKept); err != nil {
		return err
	}
	if err := install.WriteRecord(s.Target, record); err != nil {
		return err
	}
	return install.CleanCache(s.Target)
}

// step reports one step around run; run's string becomes the step's note.
func (s *Installation) step(id string, run func() (string, error)) error {
	return reportStep(s.Reporter, id, run)
}

func reportStep(r Reporter, id string, run func() (string, error)) error {
	r.Start(id)
	note, err := run()
	var skip skipped
	if errors.As(err, &skip) {
		r.Skip(id, skip.note)
		return nil
	}
	if err != nil {
		r.Fail(id, err.Error())
		return err
	}
	if note != "" {
		r.Note(id, note)
	}
	r.Succeed(id)
	return nil
}

func acceleratorName(a engine.Accelerator) string {
	switch a {
	case engine.Metal:
		return "Apple Metal"
	case engine.CUDA:
		return "NVIDIA CUDA"
	case engine.Vulkan:
		return "Vulkan"
	default:
		return "Prozessor"
	}
}

// WhereToFind tells the user where KI-Basis appears after installation.
func WhereToFind(l install.Layout) string {
	switch l.Platform.OS {
	case "windows":
		return "Du findest KI-Basis im Startmenü und auf dem Desktop. Deinstallieren lässt es sich unter Einstellungen → Apps."
	case "darwin":
		return "Du findest KI-Basis im Ordner „Programme“ deines Benutzers und über Spotlight, daneben „KI-Basis deinstallieren“."
	default:
		return "Du findest KI-Basis im Anwendungsmenü, ebenso den Eintrag „KI-Basis deinstallieren“."
	}
}
