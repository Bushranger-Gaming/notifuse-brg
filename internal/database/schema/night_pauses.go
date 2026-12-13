package schema

// The night pause of marketing mail: one small table of the levels that carry a setting of
// their own — a sender domain, a flow, a broadcast — with (kind, ref) as the key. No row
// means the level follows the one above, and the workspace's own setting lives in the
// sending rules (night_pause), so nothing is written here for a workspace that never
// paused a level by hand. Flows of the category Welcome start with a row of their own
// ("never"), written by the v57 migration for the flows that exist and by the flow's own
// creation for the ones after.

// NightPausesTableDefinitions returns the DDL for the workspace night_pauses table. Shared
// verbatim by internal/database/init.go and the v57 migration, so a fresh install and an
// upgraded one cannot drift.
func NightPausesTableDefinitions() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS night_pauses (
	kind TEXT NOT NULL CHECK (kind IN ('sender', 'automation', 'broadcast')),
	ref TEXT NOT NULL,
	mode TEXT NOT NULL CHECK (mode IN ('hours', 'never')),
	from_time TEXT,
	to_time TEXT,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_by TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (kind, ref),
	CHECK (
		(mode = 'never' AND from_time IS NULL AND to_time IS NULL)
		OR (mode = 'hours' AND from_time IS NOT NULL AND to_time IS NOT NULL)
	)
)`,
	}
}

// NightPauseWelcomeFlowsSQL inserts the "never" row of every flow whose trimmed lower-case
// category is welcome and that is not deleted. ON CONFLICT DO NOTHING, so a flow that
// already carries a setting keeps it. It is the statement the v57 migration runs; the
// creation of a flow runs its own, on the one id, inside its transaction.
const NightPauseWelcomeFlowsSQL = `
INSERT INTO night_pauses (kind, ref, mode, updated_at, updated_by)
SELECT 'automation', id, 'never', NOW(), 'migration'
FROM automations
WHERE deleted_at IS NULL
	AND LOWER(BTRIM(COALESCE(category, ''))) = 'welcome'
ON CONFLICT DO NOTHING
`

// NightPauseWelcomeFlowSQL is NightPauseWelcomeFlowsSQL for the one automation the id
// names, the statement a flow's creation runs inside its own transaction.
const NightPauseWelcomeFlowSQL = `
INSERT INTO night_pauses (kind, ref, mode, updated_at, updated_by)
SELECT 'automation', $1, 'never', NOW(), 'creation'
WHERE LOWER(BTRIM(COALESCE($2, ''))) = 'welcome'
ON CONFLICT DO NOTHING
`
