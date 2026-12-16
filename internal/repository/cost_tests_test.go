package repository

import (
	"os"
	"testing"
)

// requireCostTests skips the calling test unless BRG_COST_TESTS=1. A cost or timing test measures wall-clock time; on a shared, capped
// test box that measures the wait for the box, not the code, so such a test runs only when asked, alone (nf-full-suite.sh, part "cost").
// The facts of the same code that are not time are asserted by a test that has no timing and runs every time.
func requireCostTests(t testing.TB) {
	t.Helper()
	if os.Getenv("BRG_COST_TESTS") != "1" {
		t.Skip("cost/timing test: measures wall-clock time, which a shared, capped test box cannot hold; run alone with BRG_COST_TESTS=1")
	}
}
