//go:build !windows

package install

import "os"

// removeRoot deletes the installation directory. Unix systems allow deleting
// the files of running programs, including the uninstaller itself.
func removeRoot(root string) error {
	return os.RemoveAll(root)
}
