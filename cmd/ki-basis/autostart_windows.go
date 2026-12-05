package main

import "golang.org/x/sys/windows"

// configureAutostart switches the installed agent service between automatic and manual start.
// The former HKCU Run entry never fired: the agent runs as LocalService, which has no logon.
func configureAutostart(_, _ string, enabled bool) error {
	h, err := openAgentService(windows.SERVICE_CHANGE_CONFIG)
	exists := err == nil
	if exists {
		defer windows.CloseServiceHandle(h)
	}
	automatic, err := autostartServicePlan(exists, enabled)
	if err != nil || automatic == nil {
		return err
	}
	start := uint32(windows.SERVICE_DEMAND_START)
	if *automatic {
		start = windows.SERVICE_AUTO_START
	}
	return windows.ChangeServiceConfig(h, windows.SERVICE_NO_CHANGE, start, windows.SERVICE_NO_CHANGE, nil, nil, nil, nil, nil, nil, nil)
}

// openAgentService needs SERVICE_CHANGE_CONFIG, which the MSI grants to LocalService (see ki-basis.wxs).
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
