package service_test

import (
	"os"
	"testing"
)

// requireCostTests skips the calling test unless BRG_COST_TESTS=1. It is the same helper as the one
// of package service (cost_tests_test.go): the external test package cannot see that one. A test that
// asserts on wall-clock time cannot hold on a shared, capped test box, so it runs alone on request;
// what it checks besides time is checked by a test of its own that always runs.
func requireCostTests(t testing.TB) {
	t.Helper()
	if os.Getenv("BRG_COST_TESTS") != "1" {
		t.Skip("cost/timing test: measures wall-clock time, which a shared, capped test box cannot hold; run alone with BRG_COST_TESTS=1")
	}
}
