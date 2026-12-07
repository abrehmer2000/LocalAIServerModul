//go:build darwin || linux

package hardware

import "golang.org/x/sys/unix"

// freeDisk returns the space available to unprivileged users.
func freeDisk(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return st.Bavail * uint64(st.Bsize), nil
}
