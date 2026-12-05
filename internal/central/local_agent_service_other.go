//go:build !windows

package central

import "errors"

func windowsAgentServiceExists() bool { return false }

func startWindowsAgentService() error { return errors.New("windows service not available") }
