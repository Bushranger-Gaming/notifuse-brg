package schema

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailCheckTableDefinitions_AreIdempotent(t *testing.T) {
	defs := EmailCheckTableDefinitions()
	require.Len(t, defs, 5, "suppressions, lifts, the lifts index, the contacts columns, the queue index")

	for _, stmt := range defs {
		assert.Contains(t, stmt, "IF NOT EXISTS", "every statement must be safe to run twice: %s", stmt)
	}
}

func TestEmailCheckTableDefinitions_SuppressionsAreKeyedByTheLowerCasedAddress(t *testing.T) {
	joined := strings.Join(EmailCheckTableDefinitions(), "\n")

	assert.Contains(t, joined, "CREATE TABLE IF NOT EXISTS email_suppressions (")
	assert.Contains(t, joined, "email TEXT PRIMARY KEY CHECK (email = lower(email))", "one row per address, and the key can only be lower-cased")
	assert.Contains(t, joined, "cause TEXT NOT NULL CHECK (cause IN ('bounced', 'complained'))")
	for _, column := range []string{"source TEXT NOT NULL", "first_seen TIMESTAMPTZ NOT NULL", "last_seen TIMESTAMPTZ NOT NULL"} {
		assert.Contains(t, joined, column)
	}
	// Keyed by the address alone: no foreign key to contacts, which is the point (the memory
	// outlives the contact).
	assert.NotContains(t, joined, "REFERENCES")
}

func TestEmailCheckTableDefinitions_LiftsAreAQueryableTable(t *testing.T) {
	joined := strings.Join(EmailCheckTableDefinitions(), "\n")

	assert.Contains(t, joined, "CREATE TABLE IF NOT EXISTS email_suppression_lifts (")
	for _, column := range []string{"id UUID PRIMARY KEY", "email TEXT NOT NULL", "prior_cause TEXT NOT NULL", "prior_source TEXT NOT NULL",
		"reason TEXT NOT NULL", "lifted_by TEXT NOT NULL", "lifted_at TIMESTAMPTZ NOT NULL"} {
		assert.Contains(t, joined, column)
	}
	assert.Contains(t, joined, "CREATE INDEX IF NOT EXISTS idx_email_suppression_lifts_email ON email_suppression_lifts (email, lifted_at DESC)")
}

func TestEmailCheckTableDefinitions_ContactColumnsAreAddedWithoutARewriteOrAScan(t *testing.T) {
	var alter string
	for _, stmt := range EmailCheckTableDefinitions() {
		if strings.HasPrefix(stmt, "ALTER TABLE contacts") {
			alter = stmt
		}
	}
	require.NotEmpty(t, alter)

	assert.Contains(t, alter, "ADD COLUMN IF NOT EXISTS email_check_status VARCHAR(20) NOT NULL DEFAULT 'unchecked'")
	assert.Contains(t, alter, "ADD COLUMN IF NOT EXISTS email_check_reason VARCHAR(50)")
	assert.Contains(t, alter, "ADD COLUMN IF NOT EXISTS email_check_source VARCHAR(30)")
	assert.Contains(t, alter, "ADD COLUMN IF NOT EXISTS email_check_at TIMESTAMPTZ")
	// A CHECK on a column added to a big table scans it under an exclusive lock.
	assert.NotContains(t, alter, "CHECK")
	assert.NotContains(t, alter, "DROP")
}

// The partial index serves EmailQueueRepository.GetBySourceAndContact. Its predicate is the
// literal that lookup asks for, and PostgreSQL only uses a partial index whose predicate the
// query implies.
func TestEmailCheckTableDefinitions_QueueIndexMatchesTheDelayLookup(t *testing.T) {
	var index string
	for _, stmt := range EmailCheckTableDefinitions() {
		if strings.Contains(stmt, "idx_email_queue_automation_contact") {
			index = stmt
		}
	}
	require.NotEmpty(t, index)

	assert.Equal(t,
		"CREATE INDEX IF NOT EXISTS idx_email_queue_automation_contact ON email_queue (source_id, contact_email) WHERE source_type = 'automation'",
		index)
}
