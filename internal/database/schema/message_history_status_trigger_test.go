package schema

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// statusWrite is what a complaint or hard bounce writes on the list stored on the
// message: the contact's existing row is updated, and a contact with no row gets one.
// NOT FOUND also holds for a row whose status the update keeps, and for a row the update
// didn't see because a subscribe or an import committed it after the update began. The
// insert then hits the primary key, and its DO UPDATE applies the status under the same
// guard as the update: the kept row stays as it is, and the new one takes the status.
func statusWrite(status, at, updateGuard, conflictGuard string) string {
	return `UPDATE contact_lists
SET status = '` + status + `',
updated_at = ` + at + `
WHERE email = p_email
AND list_id = p_list_id
AND ` + updateGuard + `;
IF NOT FOUND THEN
INSERT INTO contact_lists (email, list_id, status, created_at, updated_at)
SELECT p_email, p_list_id, '` + status + `', ` + at + `, ` + at + `
WHERE EXISTS (SELECT 1 FROM contacts c WHERE c.email = p_email)
AND EXISTS (SELECT 1 FROM lists l WHERE l.id = p_list_id AND l.deleted_at IS NULL)
ON CONFLICT (email, list_id) DO UPDATE
SET status = EXCLUDED.status, updated_at = EXCLUDED.updated_at
WHERE ` + conflictGuard + `;
END IF;`
}

// statusStep is how the timeline function calls the shared one: only for a new complaint
// or a new hard bounce on a message that stores a list, passing the new timestamp and NULL
// for the other. Opens, clicks and deliveries call nothing.
const statusStep = `IF NEW.list_id IS NOT NULL AND ((NEW.complained_at IS NOT NULL AND OLD.complained_at IS NULL) OR (NEW.bounced_at IS NOT NULL AND OLD.bounced_at IS NULL)) THEN
PERFORM apply_message_status_to_contact_lists(NEW.contact_email, NEW.list_id,
CASE WHEN NEW.complained_at IS NOT NULL AND OLD.complained_at IS NULL THEN NEW.complained_at END,
CASE WHEN NEW.bounced_at IS NOT NULL AND OLD.bounced_at IS NULL THEN NEW.bounced_at END);
END IF;`

// The signature is what track_message_history_changes() calls: a changed one would create
// a second function next to the first, which it would keep calling.
func TestApplyMessageStatusToContactListsFunction_Header(t *testing.T) {
	body := normalizeIndent(ApplyMessageStatusToContactListsFunction())
	assert.True(t, strings.HasPrefix(body, `CREATE OR REPLACE FUNCTION apply_message_status_to_contact_lists(
p_email VARCHAR, p_list_id VARCHAR, p_complained_at TIMESTAMPTZ, p_bounced_at TIMESTAMPTZ)
RETURNS VOID AS $$`))
	assert.True(t, strings.HasSuffix(body, "$$ LANGUAGE plpgsql;"))
}

// A message that stores no list changes no list status, and a complaint and a bounce
// passed together end complained: the complaint is written first, and the bounce never
// overwrites it.
func TestApplyMessageStatusToContactListsFunction_WritesNothingWithoutAList(t *testing.T) {
	body := normalizeIndent(ApplyMessageStatusToContactListsFunction())

	guard := strings.Index(body, "IF p_list_id IS NULL THEN\nRETURN;\nEND IF;")
	firstWrite := strings.Index(body, "UPDATE contact_lists")
	require.NotEqual(t, -1, guard)
	require.NotEqual(t, -1, firstWrite)
	assert.Less(t, guard, firstWrite)

	complaint := strings.Index(body, "IF p_complained_at IS NOT NULL THEN")
	bounce := strings.Index(body, "IF p_bounced_at IS NOT NULL AND v_bounce_suppresses THEN")
	require.NotEqual(t, -1, complaint)
	require.NotEqual(t, -1, bounce)
	assert.Less(t, complaint, bounce)
}

// Only the list stored on the message counts, as a broadcast and (from 42) an automation
// store it. An automation email sent before automations stored their list has none, and
// the automation's current list is not used instead: it may have changed since the email
// went out, and the complaint would land on a list it wasn't sent for.
func TestApplyMessageStatusToContactListsFunction_UsesOnlyTheListStoredOnTheMessage(t *testing.T) {
	sql := ApplyMessageStatusToContactListsFunction()
	assert.NotContains(t, sql, "automations", "no fallback to the automation's current list")
	assert.NotContains(t, sql, "automation_id")
	assert.Equal(t, 2, strings.Count(sql, "AND list_id = p_list_id"),
		"both updates target the stored list")
}

// A complaint or hard bounce must stop the next email whether or not the contact is on
// the list: automations also email contacts with no row on theirs. Like an opt-out from a
// non-member, it records a row on the list stored on the message.
func TestApplyMessageStatusToContactListsFunction_RecordsARowForAContactWithNone(t *testing.T) {
	body := normalizeIndent(ApplyMessageStatusToContactListsFunction())

	cases := []struct {
		name, status, at, updateGuard, conflictGuard string
	}{
		// The worst status short of an opt-out: it replaces active, pending and bounced,
		// never an unsubscribed row
		{"complaint", "complained", "p_complained_at", "status NOT IN ('complained', 'unsubscribed')",
			"contact_lists.status NOT IN ('complained', 'unsubscribed')"},
		// It turns an active or a pending row into bounced (a dead address stops being mailed,
		// whether or not the double opt-in was confirmed) and nothing else: not an opt-out, not
		// a complaint
		{"hard bounce", "bounced", "p_bounced_at", "status IN ('active', 'pending')", "contact_lists.status IN ('active', 'pending')"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, 1, strings.Count(body, statusWrite(tc.status, tc.at, tc.updateGuard, tc.conflictGuard)))
		})
	}

	// The inserts never store an address that is no longer a contact: an erased contact's
	// messages are kept with the address redacted, and a provider can still report on
	// them. Nor do they put anyone on a deleted list.
	assert.Equal(t, 2, strings.Count(body, "WHERE EXISTS (SELECT 1 FROM contacts c WHERE c.email = p_email)"))
	assert.Equal(t, 2, strings.Count(body, "AND EXISTS (SELECT 1 FROM lists l WHERE l.id = p_list_id AND l.deleted_at IS NULL)"))
}

// A hard bounce or a complaint must never erase what a contact asked for. A bounce turns
// an active or a pending row into bounced; a complaint replaces anything but an unsubscribed
// row. Until 47 both guards were wider ("everything but complained/bounced" and "everything
// but complained"): an unsubscribed row became bounced, and the Deliverability page's
// re-enable then made it active. TestDeliverabilityNeverResubscribes (tests/integration) runs
// the same cases on PostgreSQL.
func TestApplyMessageStatusToContactListsFunction_NeverOverwritesAnOptOut(t *testing.T) {
	body := normalizeIndent(ApplyMessageStatusToContactListsFunction())

	assert.Equal(t, 2, strings.Count(body, "status IN ('active', 'pending')"), "the bounce's update and its conflict clause take only an active or pending row")
	assert.NotContains(t, body, "status = 'active'", "active alone would leave a never-confirmed row mailable after a hard bounce")
	assert.NotContains(t, body, "status NOT IN ('complained', 'bounced')", "that guard let a bounce overwrite an unsubscribed row")
	assert.NotContains(t, body, "status != 'complained'", "that guard let a complaint overwrite an unsubscribed row")
	assert.NotContains(t, body, "status <> 'complained'")
	assert.Equal(t, 2, strings.Count(body, "status NOT IN ('complained', 'unsubscribed')"),
		"the complaint's update and its conflict clause leave an unsubscribed row alone")
}

// A row a subscribe or an import commits after the update began is invisible to the
// update, and DO NOTHING on the insert's conflict would drop the complaint or bounce, so
// the next automation email would go out. TestMessageStatusRecordsTheListRow
// (tests/integration) races a complaint with an import that inserts the row; this pins
// the conflict clause of the bounce's insert too.
func TestApplyMessageStatusToContactListsFunction_InsertsApplyTheStatusOnConflict(t *testing.T) {
	sql := ApplyMessageStatusToContactListsFunction()
	assert.NotContains(t, sql, "DO NOTHING")
	assert.Equal(t, 2, strings.Count(sql, "ON CONFLICT (email, list_id) DO UPDATE"),
		"both inserts apply the status to a row they conflict with")
}

// A removed contact's row takes the complaint or bounce and stays removed: a removal is
// not membership, and the automation email gate reads the status of a removed row.
func TestApplyMessageStatusToContactListsFunction_NeverRestoresARemovedRow(t *testing.T) {
	sql := ApplyMessageStatusToContactListsFunction()
	assert.NotContains(t, sql, "deleted_at =", "neither the updates nor the inserts' conflict updates write deleted_at")
	assert.NotContains(t, sql, "SET deleted_at")
	assert.NotContains(t, sql, "EXCLUDED.deleted_at")
	assert.NotContains(t, sql, "AND deleted_at IS NULL", "the update reaches a removed row too")
}

// The timeline function sets the list status on an update, before the first timeline
// entry of that branch: the entry locks the contact's contact_segment_queue row, and a
// complaint that locked it before the contact_lists row deadlocked with an import of the
// same contact. An insert of message_history (a send) sets no status.
func TestTrackMessageHistoryChangesFunction_SetsTheListStatusBeforeTheTimeline(t *testing.T) {
	body := normalizeIndent(TrackMessageHistoryChangesFunction())
	require.True(t, strings.HasPrefix(body, "CREATE OR REPLACE FUNCTION track_message_history_changes()"),
		"the function name is what message_history_changes_trigger executes")
	assert.True(t, strings.HasSuffix(body, "$$ LANGUAGE plpgsql;"))

	require.Equal(t, 1, strings.Count(body, statusStep))
	step := strings.Index(body, statusStep)
	updateBranch := strings.Index(body, "ELSIF TG_OP = 'UPDATE' THEN")
	require.NotEqual(t, -1, updateBranch)
	firstEntryOfTheUpdate := updateBranch + strings.Index(body[updateBranch:], "INSERT INTO contact_timeline")
	assert.Less(t, updateBranch, step, "a send sets no status")
	assert.Less(t, step, firstEntryOfTheUpdate)
}

// From 53 the writer says whether a hard bounce suppresses. The setting is read once, after
// the no-list guard, and the bounce's branch (the list status AND the address memory) is
// behind it; a complaint's is not. An absent or empty setting suppresses: the behaviour of
// every writer that does not know about the setting.
func TestApplyMessageStatusToContactListsFunction_ABounceReadsTheWritersSay(t *testing.T) {
	body := normalizeIndent(ApplyMessageStatusToContactListsFunction())

	assert.Contains(t, body, "v_bounce_suppresses := COALESCE(NULLIF(current_setting('notifuse.bounce_suppresses', true), ''), 'on') <> 'off';",
		"missing_ok, and absent or empty means on")
	assert.Equal(t, 1, strings.Count(body, "notifuse.bounce_suppresses"), "read in one place")

	guard := strings.Index(body, "IF p_list_id IS NULL THEN\nRETURN;\nEND IF;")
	read := strings.Index(body, "v_bounce_suppresses :=")
	complaint := strings.Index(body, "IF p_complained_at IS NOT NULL THEN")
	bounce := strings.Index(body, "IF p_bounced_at IS NOT NULL AND v_bounce_suppresses THEN")
	require.NotEqual(t, -1, guard)
	require.NotEqual(t, -1, read)
	require.NotEqual(t, -1, bounce)
	assert.Less(t, guard, read)
	assert.Less(t, read, complaint)
	assert.Equal(t, 1, strings.Count(body, "IF p_complained_at IS NOT NULL THEN"),
		"a complaint's branch is not behind the setting")
	assert.NotContains(t, body[complaint:bounce], "v_bounce_suppresses")
}

// A complaint and a bounce that suppresses are remembered by address, and for one address
// the address is written BEFORE the list row, the order contactLists.suppress takes: the
// other order would let two writers deadlock on one address and its list row. The order
// ACROSS addresses is not this function's: its callers lock every address first
// (TestEmailAddressWriters_NeverDeadlockOnReversedAddresses, tests/integration).
func TestApplyMessageStatusToContactListsFunction_RemembersTheAddressBeforeTheList(t *testing.T) {
	body := normalizeIndent(ApplyMessageStatusToContactListsFunction())

	complaintCall := "PERFORM record_email_suppression(p_email, 'complained', 'message_history', p_complained_at);"
	bounceCall := "PERFORM record_email_suppression(p_email, 'bounced', 'message_history', p_bounced_at);"
	require.Equal(t, 1, strings.Count(body, complaintCall))
	require.Equal(t, 1, strings.Count(body, bounceCall))

	firstComplaintWrite := strings.Index(body, "UPDATE contact_lists\nSET status = 'complained'")
	firstBounceWrite := strings.Index(body, "UPDATE contact_lists\nSET status = 'bounced'")
	require.NotEqual(t, -1, firstComplaintWrite)
	require.NotEqual(t, -1, firstBounceWrite)
	assert.Less(t, strings.Index(body, complaintCall), firstComplaintWrite)
	assert.Less(t, strings.Index(body, bounceCall), firstBounceWrite)

	// The bounce's address write is inside the bounce's branch: a bounce that does not
	// suppress writes no row.
	assert.Greater(t, strings.Index(body, bounceCall), strings.Index(body, "IF p_bounced_at IS NOT NULL AND v_bounce_suppresses THEN"))
}

// record_email_suppression() is the rule of contactListRepository.SuppressEmails'
// upsertEmailSuppressionsQuery in SQL: the stronger cause (complained) is kept with the
// source that reported it, first_seen only moves earlier, last_seen only later. The
// integration test TestEmailSuppressionWritersAgree runs both on PostgreSQL.
func TestRecordEmailSuppressionFunction_FollowsTheSuppressionRule(t *testing.T) {
	body := normalizeIndent(RecordEmailSuppressionFunction())

	assert.True(t, strings.HasPrefix(body, `CREATE OR REPLACE FUNCTION record_email_suppression(
p_email VARCHAR, p_cause TEXT, p_source TEXT, p_seen_at TIMESTAMPTZ)
RETURNS VOID AS $$`))
	assert.True(t, strings.HasSuffix(body, "$$ LANGUAGE plpgsql;"))

	assert.Contains(t, body, "VALUES (lower(p_email), p_cause, p_source, p_seen_at, p_seen_at)", "stored lower-cased, the table's key")
	assert.Contains(t, body, "cause = CASE WHEN email_suppressions.cause = 'complained' OR EXCLUDED.cause = 'complained' THEN 'complained' ELSE 'bounced' END")
	assert.Contains(t, body, "source = CASE WHEN EXCLUDED.cause = 'complained' AND email_suppressions.cause <> 'complained' THEN EXCLUDED.source ELSE email_suppressions.source END")
	assert.Contains(t, body, "first_seen = LEAST(email_suppressions.first_seen, EXCLUDED.first_seen)")
	assert.Contains(t, body, "last_seen = GREATEST(email_suppressions.last_seen, EXCLUDED.last_seen)")
	assert.Contains(t, body, "p_email = 'DELETED_EMAIL'", "an erased contact's redacted address is no address")
}
