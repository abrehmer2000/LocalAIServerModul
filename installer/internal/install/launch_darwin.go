package install

import (
	"context"
	"os/exec"
	"time"
)

// Launch opens the installed application through Launch Services, exactly
// as a double click in the Finder would, independent of the installer. The
// bundle's executable is the launcher.
func Launch(l Layout) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "open", l.Root).Run()
}
