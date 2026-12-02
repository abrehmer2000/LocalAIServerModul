//go:build windows

package catalog

import "os"

func ownerOK(os.FileInfo, string) error { return nil }
