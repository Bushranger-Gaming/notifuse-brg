package schema

// The address check: what the fork remembers about an address before a contact exists, and
// what it learned about each contact's address.
//
//   - email_suppressions is the single home of "this address bounced or complained". It is
//     keyed by the lower-cased address, not by a contact, so the memory survives the contact's
//     deletion and a contact re-created by any path is still blocked. One primary-key lookup
//     per send reads it; the import check reads it in batches.
//   - email_suppression_lifts is the audit of every suppression an operator lifted. It is a
//     table so it can be queried, not only a timeline line (a contact may not exist).
//   - contacts.email_check_* hold the result of the last check of the contact's address.
//     status is NOT NULL with a constant default, which PostgreSQL adds without rewriting the
//     table; there is deliberately no CHECK constraint, which would scan every row under an
//     exclusive lock. The vocabulary (valid, risky, invalid, unchecked) lives in
//     pkg/addresscheck. The columns are not in TrackedContactColumns: a check result alone
//     writes no timeline row and fires no contact.updated webhook.
//   - idx_email_queue_automation_contact serves the flow delay's "is my email still queued"
//     lookup (EmailQueueRepository.GetBySourceAndContact), which asks for one contact's rows
//     of one automation. The existing idx_email_queue_source ends at (source_type, source_id,
//     status), so that lookup read every queued row of the automation to find one contact's:
//     with tens of thousands of rows behind a rate-limited integration, once per waiting
//     journey per re-check. The index is partial on source_type = 'automation' because that is
//     the only source the lookup is asked for, which keeps broadcast sends (millions of short
//     lived rows) from paying for its upkeep.

// EmailCheckTableDefinitions returns the DDL of the address check. Shared verbatim by
// internal/database/init.go and the v51 migration, so a fresh install and an upgraded one
// cannot drift. It must run after contacts and email_queue exist.
func EmailCheckTableDefinitions() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS email_suppressions (
	email TEXT PRIMARY KEY CHECK (email = lower(email)),
	cause TEXT NOT NULL CHECK (cause IN ('bounced', 'complained')),
	source TEXT NOT NULL DEFAULT '',
	first_seen TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_seen TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
)`,
		`CREATE TABLE IF NOT EXISTS email_suppression_lifts (
	id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
	email TEXT NOT NULL,
	prior_cause TEXT NOT NULL,
	prior_source TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL,
	lifted_by TEXT NOT NULL DEFAULT '',
	lifted_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
)`,
		`CREATE INDEX IF NOT EXISTS idx_email_suppression_lifts_email ON email_suppression_lifts (email, lifted_at DESC)`,
		`ALTER TABLE contacts
	ADD COLUMN IF NOT EXISTS email_check_status VARCHAR(20) NOT NULL DEFAULT 'unchecked',
	ADD COLUMN IF NOT EXISTS email_check_reason VARCHAR(50),
	ADD COLUMN IF NOT EXISTS email_check_source VARCHAR(30),
	ADD COLUMN IF NOT EXISTS email_check_at TIMESTAMPTZ`,
		`CREATE INDEX IF NOT EXISTS idx_email_queue_automation_contact ON email_queue (source_id, contact_email) WHERE source_type = 'automation'`,
	}
}
