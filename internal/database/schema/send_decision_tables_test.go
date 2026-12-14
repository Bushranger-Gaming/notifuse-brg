package schema

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSendDecisionTableDefinitions_IdempotentAndKeyedByKindAndHour(t *testing.T) {
	defs := SendDecisionTableDefinitions()
	require.Len(t, defs, 2)
	for _, stmt := range defs {
		assert.Contains(t, stmt, "CREATE TABLE IF NOT EXISTS", "every statement must be idempotent: %s", stmt)
	}
	joined := strings.Join(defs, "\n")
	assert.Contains(t, joined, "PRIMARY KEY (hour, moment, old_code, new_code, name)")
	assert.Contains(t, joined, "PRIMARY KEY (hour, moment)")
	assert.Contains(t, joined, "example_facts JSONB")
	assert.NotContains(t, joined, "email_queue", "the queue's table is not touched")
}
