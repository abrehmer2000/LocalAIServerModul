package notice

import (
	"fmt"
	"os"
	"os/exec"
)

// show tries the dialog tools of common desktops. --no-markup keeps zenity
// from interpreting characters of the message as formatting.
func show(title, message string) {
	attempts := [][]string{
		{"zenity", "--error", "--no-markup", "--title", title, "--text", message},
		{"kdialog", "--title", title, "--error", message},
		{"notify-send", "--urgency=critical", title, message},
	}
	for _, args := range attempts {
		if exec.Command(args[0], args[1:]...).Run() == nil {
			return
		}
	}
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
}
