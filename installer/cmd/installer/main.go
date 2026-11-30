// Command installer is the KI-Basis installer. The bootstrap scripts in
// installer/bootstrap start it after they have provided a checksum-verified
// Go toolchain; it is not meant to be started by hand.
//
// Interactive mode shows progress in the browser. With -unattended it only
// prints to the console and exits with a non-zero status on failure, which
// is what the CI end-to-end test uses.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"localaiserver/installer/internal/bundle"
	"localaiserver/installer/internal/gobuild"
	"localaiserver/installer/internal/platform"
	"localaiserver/installer/internal/progress"
	"localaiserver/installer/internal/source"
)

type options struct {
	sourceDir  string
	goBinary   string
	cacheDir   string
	unattended bool
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintf(os.Stderr, "\nFehler: %v\n", err)
		os.Exit(1)
	}
}

func parseOptions(args []string, output io.Writer) (options, error) {
	var o options
	flags := flag.NewFlagSet("installer", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.StringVar(&o.sourceDir, "source", "", "KI-Basis source tree (directory of the core go.mod)")
	flags.StringVar(&o.goBinary, "go", "", "verified go executable provided by the bootstrap script")
	flags.StringVar(&o.cacheDir, "cache", "", "private directory for build caches and staged programs")
	flags.BoolVar(&o.unattended, "unattended", false, "build without browser interface (for automated tests)")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if flags.NArg() > 0 {
		return options{}, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if o.sourceDir == "" || o.goBinary == "" || o.cacheDir == "" {
		return options{}, errors.New("-source, -go and -cache are required; please use the start file in the installer folder")
	}
	return o, nil
}

func run(ctx context.Context, args []string, out io.Writer) error {
	opts, err := parseOptions(args, out)
	if err != nil {
		return err
	}
	host := platform.Host()
	if !host.IsSupported() {
		return fmt.Errorf("dieses System (%s) wird nicht unterstützt", host)
	}
	layout, err := source.Locate(opts.sourceDir)
	if err != nil {
		return err
	}
	toolchain, err := gobuild.New(opts.goBinary, opts.cacheDir)
	if err != nil {
		return err
	}

	staging := filepath.Join(opts.cacheDir, "staging")
	components := bundle.Components(layout, host, staging)
	tracker := progress.New(bundle.Steps(components))
	reporter := reporters{tracker, newConsoleReporter(out, components)}
	prepare := func(ctx context.Context) error {
		if err := bundle.ResetStaging(staging); err != nil {
			return err
		}
		return bundle.Build(ctx, toolchain, components, reporter)
	}

	if opts.unattended {
		if err := prepare(ctx); err != nil {
			return err
		}
		fmt.Fprintf(out, "Alle Programme sind gebaut: %s\n", staging)
		return nil
	}
	return runInteractive(ctx, prepare, tracker, out)
}
