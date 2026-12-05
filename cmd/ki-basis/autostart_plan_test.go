package main

import "testing"

func TestAutostartServicePlan(t *testing.T) {
	t.Parallel()
	if _, err := autostartServicePlan(false, true); err != errNoAgentService {
		t.Fatalf("enable without service: %v", err)
	}
	if a, err := autostartServicePlan(false, false); a != nil || err != nil {
		t.Fatalf("disable without service: %v %v", a, err)
	}
	if a, err := autostartServicePlan(true, true); err != nil || a == nil || !*a {
		t.Fatalf("enable: %v %v", a, err)
	}
	if a, err := autostartServicePlan(true, false); err != nil || a == nil || *a {
		t.Fatalf("disable: %v %v", a, err)
	}
}
