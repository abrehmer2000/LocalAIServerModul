//go:build !windows

package catalog

import (
	"fmt"
	"os"
	"syscall"
)

// ownerOK reports an error unless the file is owned by the current euid or root.
func ownerOK(info os.FileInfo, what string) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	if uid := uint32(os.Geteuid()); st.Uid != uid && st.Uid != 0 {
		return fmt.Errorf("%s is owned by uid %d, expected %d or root", what, st.Uid, uid)
	}
	return nil
}
