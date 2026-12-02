package control_test

import (
	"context"
	"testing"
)

func TestOverviewReadsAreAuditedOncePerMinute(t *testing.T) {
	f := adminFixture(t)
	for i := 0; i < 5; i++ {
		if status, data := f.admin("GET", "/admin/overview", ""); status != 200 {
			t.Fatalf("overview: %d %s", status, data)
		}
	}
	recent, err := f.store.Recent(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	for _, r := range recent {
		if r.Event.Type == "admin.overview_viewed" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("overview audit entries: %d, want 1", n)
	}
}
