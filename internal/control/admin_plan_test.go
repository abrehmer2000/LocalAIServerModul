package control_test

import (
	"encoding/json"
	"testing"
)

func TestAdminActionOnDemand(t *testing.T) {
	f := adminFixture(t)
	f.enrollOutbound("plan-1", "chat")
	for _, body := range []string{
		`{"action":"stop","idle_seconds":4}`, `{"action":"stop","idle_seconds":86401}`, `{"action":"stop","idle_seconds":-1}`,
	} {
		if status, _ := f.admin("POST", "/admin/nodes/plan-1/action", body); status != 400 {
			t.Fatalf("%s: status %d", body, status)
		}
	}
	status, data := f.admin("POST", "/admin/nodes/plan-1/action", `{"action":"stop","on_demand":true,"idle_seconds":5}`)
	var p struct {
		OnDemand    bool `json:"on_demand"`
		IdleSeconds int  `json:"idle_seconds"`
	}
	if status != 202 || json.Unmarshal(data, &p) != nil || !p.OnDemand || p.IdleSeconds != 5 {
		t.Fatalf("status %d plan %s", status, data)
	}
}

func TestAdminActionSlotsAndContextValidation(t *testing.T) {
	f := adminFixture(t)
	f.enrollOutbound("plan-0", "chat")
	for _, body := range []string{
		`{"action":"stop","slots":-1}`, `{"action":"stop","slots":65}`,
		`{"action":"stop","ctx_per_slot":511}`, `{"action":"stop","ctx_per_slot":131073}`,
		`{"action":"stop","ctx_per_slot":-5}`,
	} {
		if status, _ := f.admin("POST", "/admin/nodes/plan-0/action", body); status != 400 {
			t.Fatalf("%s: status %d", body, status)
		}
	}
	for _, c := range []struct {
		body       string
		slots, ctx int
	}{
		{`{"action":"stop"}`, 0, 0},
		{`{"action":"stop","slots":4,"ctx_per_slot":32768}`, 4, 32768},
		{`{"action":"stop","slots":64,"ctx_per_slot":512}`, 64, 512},
	} {
		status, data := f.admin("POST", "/admin/nodes/plan-0/action", c.body)
		if status != 202 {
			t.Fatalf("%s: status %d %s", c.body, status, data)
		}
		var p struct {
			Slots      int `json:"slots"`
			CtxPerSlot int `json:"ctx_per_slot"`
		}
		if err := json.Unmarshal(data, &p); err != nil || p.Slots != c.slots || p.CtxPerSlot != c.ctx {
			t.Fatalf("%s: plan %s", c.body, data)
		}
	}
}
