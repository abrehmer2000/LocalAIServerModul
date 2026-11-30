package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"localaiserver/installer/internal/download"
	"localaiserver/installer/internal/gobuild"
	"localaiserver/installer/internal/install"
	"localaiserver/installer/internal/launcher"
	"localaiserver/installer/internal/platform"
	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/setup"
	"localaiserver/installer/internal/source"
	"localaiserver/installer/internal/wizard"
)

func runInstall(ctx context.Context, opts options, out io.Writer) error {
	if host := platform.Host(); !host.IsSupported() {
		return fmt.Errorf("dieses System (%s) wird nicht unterstützt", host)
	}
	sourceLayout, err := source.Locate(opts.sourceDir)
	if err != nil {
		return err
	}
	toolchain, err := gobuild.New(opts.goBinary, opts.cacheDir)
	if err != nil {
		return err
	}
	target, err := install.CurrentLayout()
	if err != nil {
		return err
	}
	// The bootstrap script chose the cache directory; it holds the staging area.
	target.CacheDir = opts.cacheDir
	self, err := os.Executable()
	if err != nil {
		return err
	}

	installation := setup.NewInstallation(setup.Config{
		Source: sourceLayout, Toolchain: toolchain, Target: target, Installer: self, Client: download.NewClient(),
	})
	tracker := progress.New(installation.Steps())
	installation.Reporter = reporters{tracker, newConsoleReporter(out, installation.Steps())}
	dialogue := wizard.NewInstall(tracker, setup.WhereToFind(target), func() error { return install.Launch(target) })

	prepare := func(ctx context.Context) (wizard.Prepared, error) {
		assessment, err := installation.Prepare(ctx)
		prepared := wizard.Prepared{Assessment: assessment, Role: launcher.RoleAllInOne}
		if existing, ok := installation.Existing(); ok {
			prepared.Role, prepared.Installed = existing.Role, existing.Since
		}
		return prepared, err
	}
	return runDialogue(ctx, out, dialogue, opts.unattended, func(ctx context.Context) error {
		return dialogue.Run(ctx, prepare, installation.Install, !opts.unattended, opts.role)
	})
}

func runUninstall(ctx context.Context, opts options, out io.Writer) error {
	target, err := install.CurrentLayout()
	if err != nil {
		return err
	}
	tracker := progress.New(setup.RemovalSteps())
	removal := setup.Removal{Target: target, Reporter: reporters{tracker, newConsoleReporter(out, setup.RemovalSteps())}}
	dialogue := wizard.NewUninstall(tracker)

	return runDialogue(ctx, out, dialogue, opts.unattended, func(ctx context.Context) error {
		return dialogue.Run(ctx, removal.Remove, !opts.unattended, opts.removeData)
	})
}
