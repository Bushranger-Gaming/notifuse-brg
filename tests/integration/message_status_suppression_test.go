//go:build integration

package integration

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/migrations"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shortID is a 32-character id: message_history.id and template_id hold no more, and a
// dashed uuid is 36.
func shortID() string { return strings.ReplaceAll(uuid.New().String(), "-", "") }

// ownListAndSuppression reads, from the workspace database, what a flow test needs to prove a
// player was or was not suppressed: the status on the list the flow sends for and the address
// memory (cause "" and found false when email_suppressions has no row).
func ownListAndSuppression(t *testing.T, factory *testutil.TestDataFactory, workspaceID, listID, email string) (status, cause string, found bool) {
	t.Helper()
	db, err := factory.GetWorkspaceDB(workspaceID)
	require.NoError(t, err)
	require.NoError(t, db.QueryRow(`SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, email, listID).Scan(&status))
	switch err := db.QueryRow(`SELECT cause FROM email_suppressions WHERE email = $1`, strings.ToLower(email)).Scan(&cause); err {
	case nil:
		found = true
	case sql.ErrNoRows:
	default:
		require.NoError(t, err)
	}
	return status, cause, found
}

// sentMessage creates one sent email of a contact, for a list or (listID "") for none.
func (e *addressCheckEnv) sentMessage(email, listID string) string {
	e.t.Helper()
	message, err := e.factory.CreateMessageHistory(e.ws.ID,
		testutil.WithMessageID(shortID()), testutil.WithMessageTemplate(shortID()),
		testutil.WithMessageContact(email), testutil.WithMessageListID(listID))
	require.NoError(e.t, err)
	return message.ID
}

// The v53 trigger tests run the database's status function on PostgreSQL the way every
// writer reaches it: an UPDATE of message_history that sets bounced_at or complained_at. The
// ingest tells the function whether a hard bounce suppresses through the transaction-local
// setting notifuse.bounce_suppresses; a writer that says nothing suppresses, as before.

type statusFixture struct {
	e       *addressCheckEnv
	email   string
	message string
}

// newMessage creates a contact on the env's list with an active status and one sent email for
// that list (the row whose bounce or complaint the tests record).
func (e *addressCheckEnv) newMessage(local string) statusFixture {
	e.t.Helper()
	email := e.addr(local, "example.com")
	_, err := e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(email))
	require.NoError(e.t, err)
	_, err = e.factory.CreateContactList(e.ws.ID,
		testutil.WithContactListEmail(email),
		testutil.WithContactListListID(e.list.ID),
		testutil.WithContactListStatus("active"),
	)
	require.NoError(e.t, err)
	return statusFixture{e: e, email: email, message: e.sentMessage(email, e.list.ID)}
}

// record writes one column of the message in its own transaction, with the bounce setting
// first: "on" or "off" (set_config), "set local off" (the literal statement), "" (set, then
// empty) or "unset" for a writer that sets nothing.
func (f statusFixture) record(column, say string, at time.Time) {
	f.e.t.Helper()
	ctx := context.Background()
	tx, err := f.e.db.BeginTx(ctx, nil)
	require.NoError(f.e.t, err)
	defer func() { _ = tx.Rollback() }()
	switch say {
	case "unset":
	case "set local off":
		_, err = tx.ExecContext(ctx, `SET LOCAL notifuse.bounce_suppresses = 'off'`)
		require.NoError(f.e.t, err)
	default:
		_, err = tx.ExecContext(ctx, `SELECT set_config('notifuse.bounce_suppresses', $1, true)`, say)
		require.NoError(f.e.t, err)
	}
	_, err = tx.ExecContext(ctx,
		fmt.Sprintf(`UPDATE message_history SET %s = $1, status_info = 'test reason', updated_at = $1 WHERE id = $2`, column), at, f.message)
	require.NoError(f.e.t, err)
	require.NoError(f.e.t, tx.Commit())
}

func (f statusFixture) listStatus() string {
	f.e.t.Helper()
	var status string
	require.NoError(f.e.t, f.e.db.QueryRow(`SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, f.email, f.e.list.ID).Scan(&status))
	return status
}

func (f statusFixture) suppression() (suppressionRow, bool) {
	f.e.t.Helper()
	return f.e.suppression(f.email)
}

// A hard bounce suppresses unless its writer says it does not: the writer's answer is the only
// thing that decides, whatever the reason says, and a complaint always suppresses.
func TestMessageStatus_BounceSuppressionIsTheWritersSay(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	at := time.Now().UTC().Truncate(time.Second)

	t.Run("a bounce the writer says does not suppress leaves the list active and remembers nothing", func(t *testing.T) {
		for i, say := range []string{"off", "set local off"} {
			f := e.newMessage(fmt.Sprintf("off-%d", i))
			f.record("bounced_at", say, at)

			assert.Equal(t, "active", f.listStatus(), "setting %q: the message's own list is not bounced", say)
			_, remembered := f.suppression()
			assert.False(t, remembered, "setting %q: no email_suppressions row", say)
			var bounced bool
			require.NoError(t, e.db.QueryRow(`SELECT bounced_at IS NOT NULL FROM message_history WHERE id = $1`, f.message).Scan(&bounced))
			assert.True(t, bounced, "the message itself is still marked bounced, for the flow's delay to judge")
		}
	})

	t.Run("a bounce the writer says suppresses bounces the list and remembers the address", func(t *testing.T) {
		f := e.newMessage("on")
		f.record("bounced_at", "on", at)

		assert.Equal(t, "bounced", f.listStatus())
		row, remembered := f.suppression()
		require.True(t, remembered)
		assert.Equal(t, "bounced", row.Cause)
		assert.Equal(t, "message_history", row.Source)
		assert.True(t, at.Equal(row.FirstSeen) && at.Equal(row.LastSeen), "dated at the bounce: %v %v", row.FirstSeen, row.LastSeen)
	})

	t.Run("a writer that says nothing suppresses, as before 53", func(t *testing.T) {
		for i, say := range []string{"unset", ""} {
			f := e.newMessage(fmt.Sprintf("unset-%d", i))
			f.record("bounced_at", say, at)

			assert.Equal(t, "bounced", f.listStatus(), "setting %q", say)
			row, remembered := f.suppression()
			require.True(t, remembered, "setting %q", say)
			assert.Equal(t, "bounced", row.Cause)
		}
	})

	t.Run("a complaint always suppresses and is remembered, whatever the bounce setting says", func(t *testing.T) {
		f := e.newMessage("complaint")
		f.record("complained_at", "off", at)

		assert.Equal(t, "complained", f.listStatus())
		row, remembered := f.suppression()
		require.True(t, remembered)
		assert.Equal(t, "complained", row.Cause)
		assert.Equal(t, "message_history", row.Source)
	})

	t.Run("a complaint outranks an earlier bounce and keeps the earliest first_seen", func(t *testing.T) {
		f := e.newMessage("rank")
		f.record("bounced_at", "on", at)
		second := statusFixture{e: e, email: f.email, message: e.sentMessage(f.email, e.list.ID)}
		second.record("complained_at", "on", at.Add(time.Hour))

		assert.Equal(t, "complained", f.listStatus())
		row, _ := f.suppression()
		assert.Equal(t, "complained", row.Cause)
		assert.True(t, at.Equal(row.FirstSeen), "first_seen keeps the bounce's date: %v", row.FirstSeen)
		assert.True(t, at.Add(time.Hour).Equal(row.LastSeen), "last_seen follows the complaint: %v", row.LastSeen)
	})

	t.Run("a message with no list changes no list and remembers nothing, as before", func(t *testing.T) {
		email := e.addr("nolist", "example.com")
		_, err := e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		f := statusFixture{e: e, email: email, message: e.sentMessage(email, "")}

		f.record("bounced_at", "on", at)

		_, remembered := f.suppression()
		assert.False(t, remembered)
	})

	t.Run("an unsubscribed row keeps its opt-out under a bounce that suppresses, and the address is still remembered", func(t *testing.T) {
		f := e.newMessage("optout")
		_, err := e.db.Exec(`UPDATE contact_lists SET status = 'unsubscribed' WHERE email = $1`, f.email)
		require.NoError(t, err)

		f.record("bounced_at", "on", at)

		assert.Equal(t, "unsubscribed", f.listStatus(), "an opt-out is never overwritten by a bounce")
		_, remembered := f.suppression()
		assert.True(t, remembered, "the dead address is still blocked for every list")
	})
}

// The trigger's upsert and contactLists.suppress's are two texts of one rule; the same
// history of reports must leave the same row through either.
func TestEmailSuppressionWritersAgree(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	base := time.Now().UTC().Add(-72 * time.Hour).Truncate(time.Second)

	type report struct {
		cause string
		at    time.Time
	}
	histories := map[string][]report{
		"bounce then older bounce":      {{"bounced", base.Add(2 * time.Hour)}, {"bounced", base}},
		"bounce then complaint":         {{"bounced", base}, {"complained", base.Add(time.Hour)}},
		"complaint then later bounce":   {{"complained", base}, {"bounced", base.Add(time.Hour)}},
		"complaint then earlier bounce": {{"complained", base.Add(time.Hour)}, {"bounced", base}},
	}
	n := 0
	for name, history := range histories {
		n++
		t.Run(name, func(t *testing.T) {
			// Through the trigger: one message per report.
			viaTrigger := e.newMessage(fmt.Sprintf("trig-%d", n))
			// Through contactLists.suppress: a different address, the same history.
			viaAPI := e.addr(fmt.Sprintf("api-%d", n), "example.com")
			for i, r := range history {
				column := "bounced_at"
				if r.cause == "complained" {
					column = "complained_at"
				}
				m := viaTrigger
				if i > 0 {
					m = statusFixture{e: e, email: viaTrigger.email, message: e.sentMessage(viaTrigger.email, e.list.ID)}
				}
				m.record(column, "on", r.at)
				e.suppress(r.cause, "message_history", &r.at, viaAPI)
			}

			trig, ok1 := viaTrigger.suppression()
			api, ok2 := e.suppression(viaAPI)
			require.True(t, ok1 && ok2)
			assert.Equal(t, api.Cause, trig.Cause)
			assert.Equal(t, api.Source, trig.Source)
			assert.True(t, api.FirstSeen.Equal(trig.FirstSeen), "first_seen: api %v trigger %v", api.FirstSeen, trig.FirstSeen)
			assert.True(t, api.LastSeen.Equal(trig.LastSeen), "last_seen: api %v trigger %v", api.LastSeen, trig.LastSeen)
		})
	}
}

// preV53ApplyStatusFunction is apply_message_status_to_contact_lists() as v47 left it and
// v52 ships it, frozen here: the database a v53 migration upgrades has this body.
const preV53ApplyStatusFunction = `CREATE OR REPLACE FUNCTION apply_message_status_to_contact_lists(
			p_email VARCHAR, p_list_id VARCHAR, p_complained_at TIMESTAMPTZ, p_bounced_at TIMESTAMPTZ)
		RETURNS VOID AS $$
		BEGIN
			IF p_list_id IS NULL THEN
				RETURN;
			END IF;

			-- Complaint: replaces an active, pending or bounced status; an unsubscribed
			-- row keeps the opt-out it already records
			IF p_complained_at IS NOT NULL THEN
				UPDATE contact_lists
				SET status = 'complained',
					updated_at = p_complained_at
				WHERE email = p_email
				AND list_id = p_list_id
				AND status NOT IN ('complained', 'unsubscribed');
				IF NOT FOUND THEN
					INSERT INTO contact_lists (email, list_id, status, created_at, updated_at)
					SELECT p_email, p_list_id, 'complained', p_complained_at, p_complained_at
					WHERE EXISTS (SELECT 1 FROM contacts c WHERE c.email = p_email)
					AND EXISTS (SELECT 1 FROM lists l WHERE l.id = p_list_id AND l.deleted_at IS NULL)
					ON CONFLICT (email, list_id) DO UPDATE
					SET status = EXCLUDED.status, updated_at = EXCLUDED.updated_at
					WHERE contact_lists.status NOT IN ('complained', 'unsubscribed');
				END IF;
			END IF;

			-- Hard bounce: turns an active or pending row into bounced, so a dead address stops
			-- being mailed, and nothing else: it never replaces an opt-out or a complaint
			IF p_bounced_at IS NOT NULL THEN
				UPDATE contact_lists
				SET status = 'bounced',
					updated_at = p_bounced_at
				WHERE email = p_email
				AND list_id = p_list_id
				AND status IN ('active', 'pending');
				IF NOT FOUND THEN
					INSERT INTO contact_lists (email, list_id, status, created_at, updated_at)
					SELECT p_email, p_list_id, 'bounced', p_bounced_at, p_bounced_at
					WHERE EXISTS (SELECT 1 FROM contacts c WHERE c.email = p_email)
					AND EXISTS (SELECT 1 FROM lists l WHERE l.id = p_list_id AND l.deleted_at IS NULL)
					ON CONFLICT (email, list_id) DO UPDATE
					SET status = EXCLUDED.status, updated_at = EXCLUDED.updated_at
					WHERE contact_lists.status IN ('active', 'pending');
				END IF;
			END IF;
		END;
		$$ LANGUAGE plpgsql;`

// preV53LegacyStatusFunction and the trigger around it are what a workspace created before
// 42 still has: v47's body of update_contact_lists_on_status_change().
const preV53LegacyStatusFunction = `
CREATE OR REPLACE FUNCTION update_contact_lists_on_status_change()
RETURNS TRIGGER AS $$
BEGIN
	IF NEW.complained_at IS NOT NULL AND OLD.complained_at IS NULL THEN
		IF NEW.list_id IS NOT NULL THEN
			UPDATE contact_lists SET status = 'complained', updated_at = NEW.complained_at
			WHERE email = NEW.contact_email AND list_id = NEW.list_id AND status NOT IN ('complained', 'unsubscribed');
		END IF;
	END IF;
	IF NEW.bounced_at IS NOT NULL AND OLD.bounced_at IS NULL THEN
		IF NEW.list_id IS NOT NULL THEN
			UPDATE contact_lists SET status = 'bounced', updated_at = NEW.bounced_at
			WHERE email = NEW.contact_email AND list_id = NEW.list_id AND status IN ('active', 'pending');
		END IF;
	END IF;
	RETURN NEW;
END;
$$ LANGUAGE plpgsql`

// TestV53ClassAwareStatusMigration puts a workspace back in its v52 state (the frozen status
// function, no record_email_suppression, and a pre-42 workspace's second status trigger on
// top), shows the defect there — a bounce the writer says does not suppress still bounces the
// list — then runs v53 the way the manager does, twice, and shows it gone.
func TestV53ClassAwareStatusMigration(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	bg := context.Background()
	at := time.Now().UTC().Truncate(time.Second)

	// --- v52 state ---------------------------------------------------------------------
	for _, statement := range []string{
		preV53ApplyStatusFunction,
		`DROP FUNCTION IF EXISTS record_email_suppression(VARCHAR, TEXT, TEXT, TIMESTAMPTZ)`,
		preV53LegacyStatusFunction,
		`CREATE TRIGGER message_history_status_trigger AFTER UPDATE ON message_history FOR EACH ROW EXECUTE FUNCTION update_contact_lists_on_status_change()`,
	} {
		_, err := e.db.ExecContext(bg, statement)
		require.NoError(t, err, statement)
	}

	before := e.newMessage("before")
	before.record("bounced_at", "off", at)
	assert.Equal(t, "bounced", before.listStatus(), "at v52 the list is bounced although the writer said the bounce does not suppress: the defect")
	_, remembered := before.suppression()
	assert.False(t, remembered, "and v52's function remembers no address")

	runV53 := func(t *testing.T) {
		t.Helper()
		tx, err := e.db.BeginTx(bg, nil)
		require.NoError(t, err)
		if mErr := (&migrations.V53Migration{}).UpdateWorkspace(bg, &config.Config{}, e.ws, tx); mErr != nil {
			_ = tx.Rollback()
			t.Fatalf("v53 UpdateWorkspace failed: %v", mErr)
		}
		require.NoError(t, tx.Commit())
	}
	runV53(t)
	runV53(t) // idempotent: the manager may run it again after a partial failure

	// --- v53 state ---------------------------------------------------------------------
	var functions int
	require.NoError(t, e.db.QueryRowContext(bg, `SELECT count(*) FROM pg_proc WHERE proname IN ('record_email_suppression', 'apply_message_status_to_contact_lists', 'update_contact_lists_on_status_change')`).Scan(&functions))
	assert.Equal(t, 3, functions, "running twice installs each function once")

	notSuppressed := e.newMessage("after-off")
	notSuppressed.record("bounced_at", "off", at)
	assert.Equal(t, "active", notSuppressed.listStatus(), "the pre-42 trigger honours the writer's say too")
	_, remembered = notSuppressed.suppression()
	assert.False(t, remembered)

	suppressed := e.newMessage("after-on")
	suppressed.record("bounced_at", "on", at)
	assert.Equal(t, "bounced", suppressed.listStatus())
	row, remembered := suppressed.suppression()
	require.True(t, remembered)
	assert.Equal(t, "bounced", row.Cause)

	complained := e.newMessage("after-complaint")
	complained.record("complained_at", "off", at)
	assert.Equal(t, "complained", complained.listStatus())

	var legacyTriggers int
	require.NoError(t, e.db.QueryRowContext(bg, `SELECT count(*) FROM pg_trigger WHERE tgname = 'message_history_status_trigger'`).Scan(&legacyTriggers))
	assert.Equal(t, 1, legacyTriggers, "the migration neither drops nor creates the trigger")
}
