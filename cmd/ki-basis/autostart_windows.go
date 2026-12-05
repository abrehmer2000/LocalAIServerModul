package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

// configureAutostart only writes or removes the autostart flag and starts the service when enabled.
// The start type stays on automatic: a service that LocalService could reconfigure would be a path to SYSTEM.
func configureAutostart(_, dir string, enabled bool) error {
	h, err := openAgentService(windows.SERVICE_START)
	exists := err == nil
	if exists {
		defer windows.CloseServiceHandle(h)
	}
	automatic, err := autostartServicePlan(exists, enabled)
	if err != nil || automatic == nil {
		return err
	}
	if err = setAutostartFlag(dir, enabled); err != nil || !enabled {
		return err
	}
	arg, err := windows.UTF16PtrFromString(onDemandStartArg)
	if err != nil {
		return err
	}
	if err = windows.StartService(h, 1, &arg); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	return nil
}

// openAgentService needs only the rights the MSI grants LocalService (query, start; see ki-basis.wxs).
func openAgentService(access uint32) (windows.Handle, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(scm)
	name, err := windows.UTF16PtrFromString(serviceName(roleAgent))
	if err != nil {
		return 0, err
	}
	return windows.OpenService(scm, name, access)
}
