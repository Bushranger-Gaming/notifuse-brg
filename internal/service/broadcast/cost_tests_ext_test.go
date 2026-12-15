package broadcast_test

import (
	"os"
	"testing"
)

// requireCostTests skips the calling test unless BRG_COST_TESTS=1. A test that asserts on wall-clock time cannot hold on a shared, capped
// test box, where it measures the wait for the machine and not its own code; such a test calls this first, so it runs only when asked
// (alone, with BRG_COST_TESTS=1), and its non-timing checks live in a test that runs every time.
func requireCostTests(t testing.TB) {
	t.Helper()
	if os.Getenv("BRG_COST_TESTS") != "1" {
		t.Skip("cost/timing test: measures wall-clock time, which a shared, capped test box cannot hold; run alone with BRG_COST_TESTS=1")
	}
}
