//go:build !windows

package install

func currentUserDirs() (UserDirs, error) {
	return commonUserDirs()
}
