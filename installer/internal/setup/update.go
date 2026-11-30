package setup

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"localaiserver/installer/internal/bundle"
	"localaiserver/installer/internal/install"
	"localaiserver/installer/internal/launcher"
)

// Updating an existing installation: its data is backed up while KI-Basis
// is stopped, the replaced programs are kept, and if anything fails after
// the programs were replaced, programs and data go back to the state before
// and KI-Basis is started again as it was.

// backupsKept is how many data backups from earlier updates stay.
const backupsKept = 3

// Existing describes an installation found before installing.
type Existing struct {
	Since time.Time
	Role  launcher.Role
}

// Existing reports the installation of this user, if there is one.
func (s *Installation) Existing() (Existing, bool) {
	record, err := install.ReadRecord(s.Target)
	if err != nil {
		return Existing{}, false
	}
	existing := Existing{Since: record.InstalledAt, Role: launcher.RoleAllInOne}
	if config, err := launcher.LoadConfig(s.Target.DataDir); err == nil {
		existing.Role = config.Role
	}
	return existing, true
}

// backUpData copies the data of an existing installation, without model
// files, before anything changes. KI-Basis has been stopped by then.
func (s *Installation) backUpData() (string, error) {
	if _, ok := s.Existing(); !ok {
		return "", skip("neue Installation")
	}
	backup, err := install.BackupData(s.Target, time.Now(), s.excludedFromBackup()...)
	if err != nil {
		return "", err
	}
	s.backup = backup
	return "ohne Modelldateien", nil
}

// excludedFromBackup lists the large model files, which can be downloaded
// again and are left in place on a restore.
func (s *Installation) excludedFromBackup() []string {
	config, err := localConfig(s.Target.DataDir)
	if err != nil {
		return nil
	}
	return []string{config.Agent.ModelsDir()}
}

// rollBack returns to the replaced installation after cause made the update
// fail, and starts it again if it was running.
func (s *Installation) rollBack(ctx context.Context, cause error) error {
	s.stopTemporaryCentral()
	stopCtx, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()
	errs := []error{stopLocal(stopCtx, s.Target.DataDir), install.RestorePrograms(s.Target)}
	if s.backup != "" {
		errs = append(errs, install.RestoreData(s.Target, s.backup, s.excludedFromBackup()...))
	}
	if s.wasRunning {
		launcherProgram := filepath.Join(s.Target.ProgramDir, bundle.LauncherProgram(s.Target.Platform))
		errs = append(errs, launcher.EnsureRunning(ctx, s.Target.DataDir, launcherProgram))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%w\n\nDie vorherige Version konnte nicht vollständig wiederhergestellt werden: %v", cause, err)
	}
	return restoredError{cause}
}

// restoredError is a failed update after a successful return to the
// previous installation. UserHint tells the dialogue what that means.
type restoredError struct{ error }

func (e restoredError) Unwrap() error { return e.error }

// UserHint explains the outcome for the user (German).
func (restoredError) UserHint() string {
	return "Die vorherige Version wurde wiederhergestellt und läuft wie zuvor; deine Daten sind unverändert."
}

// skipped marks a step that does not apply; reportStep shows its note.
type skipped struct{ note string }

func (s skipped) Error() string { return "skipped: " + s.note }

func skip(note string) error { return skipped{note} }
