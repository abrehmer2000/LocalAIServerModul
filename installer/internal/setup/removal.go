package setup

import (
	"context"
	"errors"
	"fmt"

	"localaiserver/installer/internal/install"
	"localaiserver/installer/internal/progress"
)

// Removal uninstalls KI-Basis for the current user.
type Removal struct {
	Target   install.Layout
	Reporter Reporter
}

// RemovalSteps lists the steps of Remove, in order.
func RemovalSteps() []progress.Step {
	return []progress.Step{
		{ID: stepStop, Title: "KI-Basis beenden"},
		{ID: stepEntries, Title: "Verknüpfungen und Autostart entfernen"},
		{ID: stepPrograms, Title: "Programme entfernen"},
		{ID: stepData, Title: "Daten"},
		{ID: stepCache, Title: "Arbeitsdateien entfernen"},
	}
}

// Remove stops KI-Basis and deletes entries, programs and the installer's
// cache, and the user's data only if removeData is set. It continues after a
// failed step, so that as much as possible is removed, and reports all
// failures.
func (r Removal) Remove(ctx context.Context, removeData bool) error {
	stop := func() (string, error) {
		ctx, cancel := context.WithTimeout(ctx, stopTimeout)
		defer cancel()
		return "", stopLocal(ctx, r.Target.DataDir)
	}
	entries := func() (string, error) {
		return "", errors.Join(install.DisableAutostart(r.Target), install.RemoveEntries(r.Target))
	}
	data := func() (string, error) {
		if !removeData {
			return "beibehalten", nil
		}
		return "gelöscht", install.RemoveData(r.Target)
	}
	programs := func() (string, error) {
		err := install.RemovePrograms(r.Target)
		if errors.Is(err, install.ErrInUse) {
			err = fmt.Errorf("KI-Basis läuft noch. Bitte beenden und erneut versuchen. (%w)", err)
		}
		return "", err
	}
	steps := []struct {
		id  string
		run func() (string, error)
	}{
		{stepStop, stop},
		{stepEntries, entries},
		{stepPrograms, programs},
		{stepData, data},
		{stepCache, func() (string, error) { return "", install.RemoveCache(r.Target) }},
	}
	var errs []error
	for _, st := range steps {
		errs = append(errs, reportStep(r.Reporter, st.id, st.run))
	}
	return errors.Join(errs...)
}
