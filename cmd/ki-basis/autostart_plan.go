package main

import "errors"

var errNoAgentService = errors.New("agent_service_not_installed")

// autostartServicePlan decides what to do with the agent service; nil means nothing to change.
// Without the service there is no honest autostart, so enabling fails instead of faking success.
func autostartServicePlan(serviceExists, enabled bool) (automatic *bool, err error) {
	if !serviceExists {
		if enabled {
			return nil, errNoAgentService
		}
		return nil, nil
	}
	return &enabled, nil
}
