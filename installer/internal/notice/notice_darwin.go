package notice

import (
	"fmt"
	"os"
	"os/exec"
)

// dialogScript receives title and message as arguments, never as script
// text, so that no character in them can change the script.
const dialogScript = `on run argv
display dialog (item 2 of argv) with title (item 1 of argv) buttons {"OK"} default button 1 with icon stop
end run`

func show(title, message string) {
	if exec.Command("osascript", "-e", dialogScript, title, message).Run() != nil {
		fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
	}
}
