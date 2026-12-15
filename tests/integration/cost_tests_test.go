package integration

import (
	"os"
	"testing"
)

// requireCostTests skips the calling test unless BRG_COST_TESTS=1. The tests that call it assert on the time a
// call took (a bound, a floor, a rate), which a shared, capped test box cannot hold: the wait measured is the
// wait for the box's one database, not the code's own. They print what they measured before they assert, so a
// failure shows its numbers. The work they time is also done by the same tests' always-run parts, which assert
// everything that is not time.
//
// It is in a file without build tags: the tests that call it are with and without the integration tag.
func requireCostTests(t testing.TB) {
	t.Helper()
	if os.Getenv("BRG_COST_TESTS") != "1" {
		t.Skip("cost/timing test: measures wall-clock time, which a shared, capped test box cannot hold; run alone with BRG_COST_TESTS=1")
	}
}
