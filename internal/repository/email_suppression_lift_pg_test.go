package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// liftPG is a real PostgreSQL workspace database with the repositories a lift touches. The block is written
// by contactLists.suppress, the history by the database's own triggers.
type liftPG struct {
	t            *testing.T
	db           *sql.DB
	m            pgMember
	lists        domain.ContactListRepository
	suppressions domain.EmailSuppressionRepository
	deliverable  domain.DeliverabilityRepository
}

func newLiftPG(t *testing.T) *liftPG {
	t.Helper()
	deliverable, db := newDeliverabilityPG(t)
	ctrl := gomock.NewController(t)
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	workspaces.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	return &liftPG{t: t, db: db, m: pgMember{db: db, t: t}, deliverable: deliverable,
		lists: NewContactListRepository(workspaces), suppressions: NewEmailSuppressionRepository(workspaces)}
}

func (p *liftPG) exec(query string, args ...interface{}) {
	p.t.Helper()
	_, err := p.db.Exec(query, args...)
	require.NoError(p.t, err)
}

func (p *liftPG) contact(email string) {
	p.t.Helper()
	p.exec(`INSERT INTO contacts (email) VALUES ($1) ON CONFLICT DO NOTHING`, email)
}

// block is the real suppress call; the sleep keeps the timeline entries apart.
func (p *liftPG) block(email string, status domain.ContactListStatus, source string) {
	p.t.Helper()
	time.Sleep(5 * time.Millisecond)
	_, err := p.lists.SuppressEmails(context.Background(), "ws", []string{email}, status, domain.SuppressionMeta{Source: source})
	require.NoError(p.t, err)
}

func (p *liftPG) statuses(email string) map[string]string {
	p.t.Helper()
	rows, err := p.db.Query(`SELECT list_id, status || CASE WHEN deleted_at IS NULL THEN '' ELSE ' (removed)' END FROM contact_lists WHERE email = $1`, email)
	require.NoError(p.t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var id, status string
		require.NoError(p.t, rows.Scan(&id, &status))
		out[id] = status
	}
	return out
}

// bouncedAt is when the bounce wrote its timeline entry about the list.
func (p *liftPG) bouncedAt(email, listID string) time.Time {
	p.t.Helper()
	var at time.Time
	require.NoError(p.t, p.db.QueryRow(`SELECT created_at FROM contact_timeline
		WHERE email = $1 AND entity_type = 'contact_list' AND entity_id = $2 AND kind = 'list.bounced'
		ORDER BY created_at DESC, id DESC LIMIT 1`, email, listID).Scan(&at))
	return at
}

// unsubscribedMessage is an email of the address, for any list, that was marked unsubscribed at the time.
func (p *liftPG) unsubscribedMessage(id, email, listID string, at time.Time) {
	p.t.Helper()
	p.exec(`INSERT INTO message_history (id, contact_email, list_id, template_id, template_version, channel, message_data, sent_at, unsubscribed_at)
		VALUES ($1, $2, $3, 't1', 1, 'email', '{}', $4, $5)`, id, email, listID, at.Add(-48*time.Hour), at)
}

// inboundEvent is an event a provider reported for the address: unsubscribe, or something else.
func (p *liftPG) inboundEvent(kind, email string, at time.Time) {
	p.t.Helper()
	p.exec(`INSERT INTO inbound_webhook_events (id, type, source, integration_id, recipient_email, timestamp, raw_payload, created_at)
		VALUES (gen_random_uuid(), $1, 'test', 'i1', $2, $3, '{}', NOW())`, kind, email, at)
}

func (p *liftPG) restoreStatuses(email string) map[string]string {
	p.t.Helper()
	result, err := p.deliverable.ListSuppressedByAddress(context.Background(), "ws",
		domain.SuppressedListParams{WorkspaceID: "ws", Status: "suppressed", Limit: 50, Search: email, Group: domain.SuppressedGroupByEmail})
	require.NoError(p.t, err)
	out := map[string]string{}
	for _, address := range result.Addresses {
		if address.Email != email {
			continue
		}
		for _, list := range address.Lists {
			out[list.ListID] = list.RestoreStatus
		}
	}
	return out
}

// A lifted block puts back the lists the block had set to bounced, and no other (12 Dec 2026: ten people
// whose block was lifted stayed bounced on all their lists and got no mail). Real PostgreSQL: the block is
// written by contactLists.suppress, the history by the database's own triggers.
func TestEmailSuppressionLift_PutsTheListsBack_OnPostgres(t *testing.T) {
	p := newLiftPG(t)
	ctx, m, db := context.Background(), p.m, p.db
	suppressions := p.suppressions

	p.contact("bounced@example.test")
	for id, status := range map[string]string{"active": "active", "waits": "pending", "left": "active", "gone": "active", "asbounced": "bounced"} {
		m.add("bounced@example.test", id, status)
	}
	m.set("bounced@example.test", "left", "unsubscribed")
	_, err := db.Exec(`UPDATE contact_lists SET deleted_at = NOW() WHERE email = 'bounced@example.test' AND list_id = 'gone'`)
	require.NoError(t, err)
	p.block("bounced@example.test", domain.ContactListStatusBounced, "test")
	require.Equal(t, map[string]string{"active": "bounced", "waits": "bounced", "left": "unsubscribed", "gone": "active (removed)", "asbounced": "bounced"}, p.statuses("bounced@example.test"))

	p.contact("other@example.test")
	m.add("other@example.test", "active", "active")
	p.block("other@example.test", domain.ContactListStatusBounced, "test")

	lift, err := suppressions.Lift(ctx, "ws", "Bounced@Example.test", "not a bad address", "tony", "")
	require.NoError(t, err)
	assert.Equal(t, []domain.LiftedList{{ListID: "active", Status: "active"}, {ListID: "waits", Status: "pending"}}, lift.RestoredLists)
	assert.Equal(t, []string{"asbounced"}, lift.BouncedLists, "added as bounced: nothing says what it was")
	assert.Equal(t, map[string]string{"active": "active", "waits": "pending", "left": "unsubscribed", "gone": "active (removed)", "asbounced": "bounced"}, p.statuses("bounced@example.test"),
		"an unsubscribe and a removal stay")
	assert.Equal(t, "bounced", p.statuses("other@example.test")["active"], "nobody else")

	// A complaint is lifted as an address; the lists it closed stay closed.
	p.contact("complained@example.test")
	m.add("complained@example.test", "active", "active")
	p.block("complained@example.test", domain.ContactListStatusComplained, "test")
	lift, err = suppressions.Lift(ctx, "ws", "complained@example.test", "x", "tony", "")
	require.NoError(t, err)
	assert.Empty(t, lift.RestoredLists)
	assert.Equal(t, "complained", p.statuses("complained@example.test")["active"])

	// An address without a contact or a list is lifted as before.
	p.block("nobody@example.test", domain.ContactListStatusBounced, "test")
	lift, err = suppressions.Lift(ctx, "ws", "nobody@example.test", "x", "tony", "")
	require.NoError(t, err)
	assert.Equal(t, []domain.LiftedList{}, lift.RestoredLists)

	// A second bounce after the lift closes them again, and a second lift opens them again.
	p.block("bounced@example.test", domain.ContactListStatusBounced, "test")
	assert.Equal(t, "bounced", p.statuses("bounced@example.test")["active"])
	_, err = suppressions.Lift(ctx, "ws", "bounced@example.test", "x", "tony", "")
	require.NoError(t, err)
	assert.Equal(t, "active", p.statuses("bounced@example.test")["active"])
}

// An opt-out an older version could not keep on a bounced row is on a message of the address
// (unsubscribed_at) or in an unsubscribe event a provider reported. A bounce is not a person coming
// back: the list stays bounced and is named, is refused by the re-enable, and is not offered by the table.
func TestEmailSuppressionLift_ALostOptOutKeepsTheListBounced_OnPostgres(t *testing.T) {
	ctx := context.Background()
	const wait = time.Millisecond

	for _, tc := range []struct {
		name     string
		lost     func(p *liftPG, email string, bounce time.Time)
		restored bool
	}{
		{"a message of the address, on another list, marked unsubscribed after the bounce", func(p *liftPG, email string, bounce time.Time) {
			p.unsubscribedMessage("m-"+email, email, "elsewhere", bounce.Add(wait))
		}, false},
		{"a message of the address, no list, marked unsubscribed after the bounce", func(p *liftPG, email string, bounce time.Time) {
			p.exec(`INSERT INTO message_history (id, contact_email, template_id, template_version, channel, message_data, sent_at, unsubscribed_at)
				VALUES ($1, $2, 't1', 1, 'email', '{}', $3, $4)`, "m-"+email, email, bounce.Add(-time.Hour), bounce.Add(wait))
		}, false},
		{"an unsubscribe event for the address after the bounce", func(p *liftPG, email string, bounce time.Time) {
			p.inboundEvent("unsubscribe", email, bounce.Add(wait))
		}, false},
		// Equal times count as after the bounce.
		{"a message marked unsubscribed at the very time of the bounce", func(p *liftPG, email string, bounce time.Time) {
			p.unsubscribedMessage("m-"+email, email, "elsewhere", bounce)
		}, false},
		{"an unsubscribe event at the very time of the bounce", func(p *liftPG, email string, bounce time.Time) {
			p.inboundEvent("unsubscribe", email, bounce)
		}, false},
		{"an unsubscribe event, the address in capitals in the event", func(p *liftPG, email string, bounce time.Time) {
			p.inboundEvent("unsubscribe", strings.ToUpper(email), bounce.Add(wait))
		}, false},
		{"a message marked unsubscribed after the bounce, a capital in its address", func(p *liftPG, email string, bounce time.Time) {
			p.unsubscribedMessage("m-"+email, strings.ToUpper(email[:1])+email[1:], "elsewhere", bounce.Add(wait))
		}, false},
		// The day of such a message is not compared: the safe side.
		{"a message marked unsubscribed before the bounce, a capital in its address", func(p *liftPG, email string, bounce time.Time) {
			p.unsubscribedMessage("m-"+email, strings.ToUpper(email[:1])+email[1:], "a", bounce.Add(-wait))
		}, false},
		{"a message of somebody else, a capital in its address", func(p *liftPG, _ string, bounce time.Time) {
			p.unsubscribedMessage("m-else", "Somebody.Else@example.test", "a", bounce.Add(wait))
		}, true},
		// The person opted out, came back, was active when it bounced: the opt-out is older than the bounce.
		{"a message marked unsubscribed before the bounce", func(p *liftPG, email string, bounce time.Time) {
			p.unsubscribedMessage("m-"+email, email, "a", bounce.Add(-wait))
		}, true},
		{"an unsubscribe event before the bounce", func(p *liftPG, email string, bounce time.Time) {
			p.inboundEvent("unsubscribe", email, bounce.Add(-wait))
		}, true},
		// Not an unsubscribe, not this address
		{"another kind of event after the bounce", func(p *liftPG, email string, bounce time.Time) {
			p.inboundEvent("bounce", email, bounce.Add(wait))
			p.inboundEvent("reply", email, bounce.Add(wait))
		}, true},
		{"an unsubscribe of somebody else after the bounce", func(p *liftPG, email string, bounce time.Time) {
			p.inboundEvent("unsubscribe", "somebody.else@example.test", bounce.Add(wait))
			p.unsubscribedMessage("m-"+email, "somebody.else@example.test", "a", bounce.Add(wait))
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newLiftPG(t)
			const email = "lost@example.test"
			p.contact(email)
			p.m.add(email, "a", "active")
			p.m.add(email, "b", "pending")
			p.block(email, domain.ContactListStatusBounced, "test")
			tc.lost(p, email, p.bouncedAt(email, "a"))

			want := map[string]string{"a": "", "b": ""}
			if tc.restored {
				want = map[string]string{"a": "active", "b": "pending"}
			}
			assert.Equal(t, want, p.restoreStatuses(email), "what the table offers")

			if !tc.restored {
				_, err := p.deliverable.ReenableBounced(ctx, "ws", email, "a")
				var refused *domain.SuppressionReenableRefused
				require.ErrorAs(t, err, &refused, "the re-enable refuses what it would not offer")
				assert.Equal(t, "bounced", p.statuses(email)["a"])
			}

			lift, err := p.suppressions.Lift(ctx, "ws", email, "not a bad address", "tony", "")
			require.NoError(t, err)
			if tc.restored {
				assert.Equal(t, map[string]string{"a": "active", "b": "pending"}, p.statuses(email))
				assert.Equal(t, []domain.LiftedList{{ListID: "a", Status: "active"}, {ListID: "b", Status: "pending"}}, lift.RestoredLists)
				assert.Empty(t, lift.BouncedLists)
				return
			}
			assert.Equal(t, map[string]string{"a": "bounced", "b": "bounced"}, p.statuses(email), "not put back")
			assert.Empty(t, lift.RestoredLists)
			assert.Equal(t, []string{"a", "b"}, lift.BouncedLists, "named like the other lists whose past is unknown")
		})
	}
}

// What the table offers and what the re-enable does are one reading: an offered list is re-enabled, a list
// that is not offered is refused.
func TestStatusBeforeBounce_TableAndReenableAgree_OnPostgres(t *testing.T) {
	p := newLiftPG(t)
	ctx := context.Background()
	for _, tc := range []struct {
		email string
		lost  bool
	}{{"free@example.test", false}, {"lost@example.test", true}} {
		p.contact(tc.email)
		p.m.add(tc.email, "a", "active")
		p.m.add(tc.email, "b", "pending")
		p.block(tc.email, domain.ContactListStatusBounced, "test")
		if tc.lost {
			p.unsubscribedMessage("m-"+tc.email, tc.email, "a", p.bouncedAt(tc.email, "a").Add(time.Millisecond))
		}

		offered := p.restoreStatuses(tc.email)
		if tc.lost {
			assert.Equal(t, map[string]string{"a": "", "b": ""}, offered)
		} else {
			assert.Equal(t, map[string]string{"a": "active", "b": "pending"}, offered)
		}
		for id, status := range offered {
			restored, err := p.deliverable.ReenableBounced(ctx, "ws", tc.email, id)
			if status == "" {
				require.Error(t, err, tc.email+" "+id)
				continue
			}
			require.NoError(t, err, tc.email+" "+id)
			assert.Equal(t, status, string(restored))
		}
	}
}

// A block set by hand is lifted only when the request names its source.
func TestEmailSuppressionLift_ABlockSetByHand_OnPostgres(t *testing.T) {
	ctx := context.Background()
	p := newLiftPG(t)
	const email = "hand@example.test"
	p.contact(email)
	p.m.add(email, "a", "active")
	p.exec(`UPDATE contacts SET email_check_status = 'invalid', email_check_reason = 'suppressed_bounced', email_check_source = 'smtp_probe' WHERE email = $1`, email)
	p.block(email, domain.ContactListStatusBounced, "manual-owner")

	// Nothing is written on a refusal: the block, the audit, the timeline, the lists and the contact are as they were.
	assertUntouched := func() {
		t.Helper()
		var blocks, audits, timeline int
		var check string
		require.NoError(t, p.db.QueryRow(`SELECT COUNT(*) FROM email_suppressions WHERE email = $1`, email).Scan(&blocks))
		require.NoError(t, p.db.QueryRow(`SELECT COUNT(*) FROM email_suppression_lifts WHERE email = $1`, email).Scan(&audits))
		require.NoError(t, p.db.QueryRow(`SELECT COUNT(*) FROM contact_timeline WHERE email = $1 AND kind = 'email_suppression.lifted'`, email).Scan(&timeline))
		require.NoError(t, p.db.QueryRow(`SELECT email_check_reason FROM contacts WHERE email = $1`, email).Scan(&check))
		assert.Equal(t, [3]int{1, 0, 0}, [3]int{blocks, audits, timeline})
		assert.Equal(t, "suppressed_bounced", check)
		assert.Equal(t, map[string]string{"a": "bounced"}, p.statuses(email))
	}

	for _, named := range []string{"", "manual", "Manual-owner", "bounce_sync"} {
		_, err := p.suppressions.Lift(ctx, "ws", email, "why", "tony", named)
		var wrong *domain.EmailSuppressionSourceError
		require.ErrorAs(t, err, &wrong, "named %q", named)
		assert.True(t, wrong.ByHand)
		assert.Equal(t, "This address was blocked by hand (manual-owner). Name that source to lift it.", err.Error())
		assertUntouched()
	}

	lift, err := p.suppressions.Lift(ctx, "ws", email, "why", "tony", "manual-owner")
	require.NoError(t, err)
	assert.Equal(t, "manual-owner", lift.PriorSource)
	assert.Equal(t, map[string]string{"a": "active"}, p.statuses(email))

	// Any other block: no source, or its own, lifts it; another one is not the block the caller meant.
	p.m.set(email, "a", "active")
	p.block(email, domain.ContactListStatusBounced, "bounce_sync")
	_, err = p.suppressions.Lift(ctx, "ws", email, "why", "tony", "unione_validation")
	var wrong *domain.EmailSuppressionSourceError
	require.ErrorAs(t, err, &wrong)
	assert.False(t, wrong.ByHand)
	var blocks int
	require.NoError(t, p.db.QueryRow(`SELECT COUNT(*) FROM email_suppressions WHERE email = $1`, email).Scan(&blocks))
	assert.Equal(t, 1, blocks, "the block is not the one the caller meant: nothing is lifted")
	_, err = p.suppressions.Lift(ctx, "ws", email, "why", "tony", "bounce_sync")
	require.NoError(t, err)

	p.block(email, domain.ContactListStatusComplained, "feedback_loop")
	_, err = p.suppressions.Lift(ctx, "ws", email, "why", "tony", "")
	require.NoError(t, err)

	// No block at all is still a 404, whatever source is named.
	_, err = p.suppressions.Lift(ctx, "ws", email, "why", "tony", "manual-owner")
	assert.ErrorIs(t, err, domain.ErrEmailSuppressionNotFound)
}

// MarkContactListUnsubscribed takes a bounced row, keeps a complained one, leaves the address blocked and a
// removed row removed.
func TestMarkContactListUnsubscribed_TakesABouncedRowAndKeepsAComplainedOne_OnPostgres(t *testing.T) {
	ctx := context.Background()
	p := newLiftPG(t)

	p.contact("b@example.test")
	p.m.add("b@example.test", "a", "active")
	p.block("b@example.test", domain.ContactListStatusBounced, "test")
	updated, err := p.lists.MarkContactListUnsubscribed(ctx, "ws", "b@example.test", "a")
	require.NoError(t, err)
	assert.True(t, updated)
	assert.Equal(t, map[string]string{"a": "unsubscribed"}, p.statuses("b@example.test"))
	var cause string
	require.NoError(t, p.db.QueryRow(`SELECT cause FROM email_suppressions WHERE email = 'b@example.test'`).Scan(&cause))
	assert.Equal(t, "bounced", cause, "the address stays blocked")

	p.contact("c@example.test")
	p.m.add("c@example.test", "a", "active")
	p.block("c@example.test", domain.ContactListStatusComplained, "test")
	updated, err = p.lists.MarkContactListUnsubscribed(ctx, "ws", "c@example.test", "a")
	require.NoError(t, err)
	assert.False(t, updated)
	assert.Equal(t, map[string]string{"a": "complained"}, p.statuses("c@example.test"))

	p.contact("r@example.test")
	p.m.add("r@example.test", "a", "active")
	p.block("r@example.test", domain.ContactListStatusBounced, "test")
	p.exec(`UPDATE contact_lists SET deleted_at = NOW() WHERE email = 'r@example.test'`)
	updated, err = p.lists.MarkContactListUnsubscribed(ctx, "ws", "r@example.test", "a")
	require.NoError(t, err)
	assert.True(t, updated)
	assert.Equal(t, map[string]string{"a": "unsubscribed (removed)"}, p.statuses("r@example.test"))
}

// Lock order. A lift used to write its contact_timeline entry (whose insert trigger locks the contact's
// segment-queue row) before it locked contact_lists; every other writer locks the list row first and the
// queue row after. Two transactions of the two orders deadlock.
func TestEmailSuppressionLift_TakesItsLocksInTheOrderOfEveryOtherWriter_OnPostgres(t *testing.T) {
	ctx := context.Background()
	p := newLiftPG(t)
	const email = "locks@example.test"
	p.contact(email)
	p.m.add(email, "a", "active")
	p.block(email, domain.ContactListStatusBounced, "test")

	// A writer holds the list row and has the status change still to make; the lift starts meanwhile.
	tx, err := p.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `SELECT 1 FROM contact_lists WHERE email = $1 AND list_id = 'a' FOR UPDATE`, email)
	require.NoError(t, err)

	lifted := make(chan error, 1)
	go func() {
		_, err := p.suppressions.Lift(ctx, "ws", email, "why", "tony", "")
		lifted <- err
	}()
	// Wait until the lift is held by a lock (the list row, when it takes its locks in the right order).
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		require.NoError(t, p.db.QueryRow(`SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting))
		if waiting > 0 {
			break
		}
		require.True(t, time.Now().Before(deadline), "the lift never waited for the list row")
		time.Sleep(10 * time.Millisecond)
	}

	// The writer's status change: the list row is its own, the trigger then writes the timeline entry.
	_, err = tx.ExecContext(ctx, `UPDATE contact_lists SET status = 'unsubscribed', updated_at = NOW() WHERE email = $1 AND list_id = 'a'`, email)
	require.NoError(t, err, "the writer is not chosen as the victim of a deadlock")
	require.NoError(t, tx.Commit())

	require.NoError(t, <-lifted, "the lift is not chosen as the victim of a deadlock")
	assert.Equal(t, map[string]string{"a": "unsubscribed"}, p.statuses(email), "the opt-out stands")
}

// A lift and a status change of the same person at once, each way round, fifty times each pair: neither is
// ever aborted by a deadlock, and an opt-out is never the one that loses.
func TestEmailSuppressionLift_AgainstAStatusChangeAtOnce_NeverDeadlocks_OnPostgres(t *testing.T) {
	ctx := context.Background()
	p := newLiftPG(t)

	pairs := []struct {
		name string
		// change is the other writer; it may be refused (a re-enable of a list that is not bounced)
		change func(email string) error
		want   string
	}{
		{"an opt-out", func(email string) error {
			_, err := p.lists.MarkContactListUnsubscribed(ctx, "ws", email, "a")
			return err
		}, "unsubscribed"},
		{"a re-enable", func(email string) error {
			_, err := p.deliverable.ReenableBounced(ctx, "ws", email, "a")
			var refused *domain.SuppressionReenableRefused
			if err != nil && errors.As(err, &refused) {
				return nil
			}
			return err
		}, "active"},
	}
	for _, pair := range pairs {
		t.Run(pair.name, func(t *testing.T) {
			for i := 0; i < 50; i++ {
				for _, liftFirst := range []bool{true, false} {
					email := fmt.Sprintf("race%d-%t-%s@example.test", i, liftFirst, strings.ReplaceAll(pair.name, " ", "-"))
					p.contact(email)
					p.m.add(email, "a", "active")
					p.block(email, domain.ContactListStatusBounced, "test")

					lift := func() error { _, err := p.suppressions.Lift(ctx, "ws", email, "why", "tony", ""); return err }
					change := func() error { return pair.change(email) }
					first, second := lift, change
					if !liftFirst {
						first, second = change, lift
					}
					var wg sync.WaitGroup
					errs := make([]error, 2)
					wg.Add(2)
					go func() { defer wg.Done(); errs[0] = first() }()
					go func() { defer wg.Done(); time.Sleep(200 * time.Microsecond); errs[1] = second() }()
					wg.Wait()

					require.NoError(t, errs[0], "round %d, lift first %t", i, liftFirst)
					require.NoError(t, errs[1], "round %d, lift first %t", i, liftFirst)
					require.Equal(t, map[string]string{"a": pair.want}, p.statuses(email), "round %d, lift first %t", i, liftFirst)
				}
			}
		})
	}
}
