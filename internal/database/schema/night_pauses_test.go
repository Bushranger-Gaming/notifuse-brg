package schema

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNightPausesTableDefinitions_Idempotent(t *testing.T) {
	defs := NightPausesTableDefinitions()
	require.NotEmpty(t, defs)

	for _, stmt := range defs {
		assert.Contains(t, stmt, "IF NOT EXISTS", "every statement must be idempotent: %s", stmt)
	}

	joined := strings.Join(defs, "\n")
	assert.Contains(t, joined, "CREATE TABLE IF NOT EXISTS night_pauses (")
	assert.Contains(t, joined, "kind TEXT NOT NULL CHECK (kind IN ('sender', 'automation', 'broadcast'))")
	assert.Contains(t, joined, "mode TEXT NOT NULL CHECK (mode IN ('hours', 'never'))")
	assert.Contains(t, joined, "PRIMARY KEY (kind, ref)")
}

// "hours" without its two times, and "never" with them, are refused by the table itself:
// a row written around the API cannot be half a setting.
func TestNightPausesTableDefinitions_ModeAndTimesBelongTogether(t *testing.T) {
	joined := strings.Join(NightPausesTableDefinitions(), "\n")
	assert.Contains(t, joined, "(mode = 'never' AND from_time IS NULL AND to_time IS NULL)")
	assert.Contains(t, joined, "(mode = 'hours' AND from_time IS NOT NULL AND to_time IS NOT NULL)")
}
