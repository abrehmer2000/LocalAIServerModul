// Command installer installs and uninstalls KI-Basis.
//
// To install, the bootstrap scripts in installer/bootstrap start it after
// they have provided a checksum-verified Go toolchain; it is not meant to be
// started by hand. To uninstall, the system's uninstall entry starts the
// copy that the installation left in the program directory.
//
// Both modes show their dialogue in the browser. With -unattended they only
// print to the console and exit with a non-zero status on failure, which is
// what the CI end-to-end tests use.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"localaiserver/installer/internal/launcher"
)

type options struct {
	uninstall  bool
	sourceDir  string
	goBinary   string
	cacheDir   string
	unattended bool
	removeData bool
	role       launcher.Role
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintf(os.Stderr, "\nFehler: %v\n", err)
		var hint interface{ UserHint() string }
		if errors.As(err, &hint) {
			fmt.Fprintln(os.Stderr, hint.UserHint())
		}
		os.Exit(1)
	}
}

func parseOptions(args []string, output io.Writer) (options, error) {
	var o options
	flags := flag.NewFlagSet("installer", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.BoolVar(&o.uninstall, "uninstall", false, "remove KI-Basis for this user")
	flags.StringVar(&o.sourceDir, "source", "", "install: KI-Basis source tree (directory of the core go.mod)")
	flags.StringVar(&o.goBinary, "go", "", "install: verified go executable provided by the bootstrap script")
	flags.StringVar(&o.cacheDir, "cache", "", "install: private directory for build caches and staged programs")
	flags.BoolVar(&o.unattended, "unattended", false, "run without browser and without questions (for automated tests)")
	flags.BoolVar(&o.removeData, "remove-data", false, "with -uninstall -unattended: delete the user's data as well")
	role := flags.String("role", "", "with -unattended: all-in-one or agent (default: the existing installation's, else all-in-one)")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if flags.NArg() > 0 {
		return options{}, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	o.role = launcher.Role(*role)
	if o.role != "" && (o.uninstall || !o.unattended || (o.role != launcher.RoleAllInOne && o.role != launcher.RoleAgent)) {
		return options{}, errors.New("-role needs -unattended and is all-in-one or agent; interactively the dialogue asks")
	}
	if o.removeData && !(o.uninstall && o.unattended) {
		return options{}, errors.New("-remove-data needs -uninstall -unattended; interactively the dialogue asks")
	}
	if !o.uninstall && (o.sourceDir == "" || o.goBinary == "" || o.cacheDir == "") {
		return options{}, errors.New("-source, -go and -cache are required; please use the start file in the installer folder")
	}
	return o, nil
}

func run(ctx context.Context, args []string, out io.Writer) error {
	opts, err := parseOptions(args, out)
	if err != nil {
		return err
	}
	if opts.uninstall {
		return runUninstall(ctx, opts, out)
	}
	return runInstall(ctx, opts, out)
}
