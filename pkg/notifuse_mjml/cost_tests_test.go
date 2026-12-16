package notifuse_mjml

import (
	"os"
	"testing"
)

// requireCostTests skips the calling test unless BRG_COST_TESTS=1. A test that asserts on wall-clock
// time cannot hold on a shared, capped test box (the complete run's packages share one PostgreSQL and
// a few CPUs, so such a test measures the wait for the box, not its own code). Those tests are top-level
// Test functions that call this first, and run alone on request; what they check besides time is
// checked by a test of its own that always runs.
func requireCostTests(t testing.TB) {
	t.Helper()
	if os.Getenv("BRG_COST_TESTS") != "1" {
		t.Skip("cost/timing test: measures wall-clock time, which a shared, capped test box cannot hold; run alone with BRG_COST_TESTS=1")
	}
}
