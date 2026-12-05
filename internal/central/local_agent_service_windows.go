//go:build windows

package central

import (
	"errors"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

const agentServiceName = "KI-Basis-Agent"

// onDemandStartArg tells the agent service this start is deliberate (see cmd/ki-basis/autostart_flag.go).
const onDemandStartArg = "on-demand"

// openAgentService asks only for the rights it needs: LocalService may not open the whole service manager.
func openAgentService(access uint32) (*mgr.Service, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(scm)
	name, err := windows.UTF16PtrFromString(agentServiceName)
	if err != nil {
		return nil, err
	}
	h, err := windows.OpenService(scm, name, access)
	if err != nil {
		return nil, err
	}
	return &mgr.Service{Name: agentServiceName, Handle: h}, nil
}

func windowsAgentServiceExists() bool {
	s, err := openAgentService(windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return false
	}
	_ = s.Close()
	return true
}

// startWindowsAgentService starts the installed service; an already running one is fine.
// The start type is fixed at installation; autostart is the agent's autostart.off flag.
func startWindowsAgentService() error {
	s, err := openAgentService(windows.SERVICE_START)
	if err != nil {
		return err
	}
	defer s.Close()
	if err = s.Start(onDemandStartArg); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	return nil
}
