//go:build linux

package install

import (
	"fmt"
	"strings"
)

// desktopExec builds the Exec value of a freedesktop.org desktop entry.
// Every argument is quoted and `"`, "`", "$" and "\" are escaped inside the
// quotes, as the Desktop Entry Specification requires. Because the file's
// string escaping is undone before the quoting rules apply, each backslash
// is then doubled once more, and "%" is doubled to avoid field codes.
func desktopExec(args ...string) (string, error) {
	quoted := make([]string, len(args))
	for i, arg := range args {
		if strings.ContainsFunc(arg, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return "", fmt.Errorf("desktop entry argument %q contains control characters", arg)
		}
		escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`).Replace(arg)
		quoted[i] = `"` + escaped + `"`
	}
	value := strings.Join(quoted, " ")
	return strings.NewReplacer(`\`, `\\`, `%`, `%%`).Replace(value), nil
}

// desktopEntry renders a complete application entry.
func desktopEntry(name, comment, exec, categories string) string {
	return "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=" + name + "\n" +
		"Comment=" + comment + "\n" +
		"Exec=" + exec + "\n" +
		"Terminal=false\n" +
		"Categories=" + categories + "\n"
}
