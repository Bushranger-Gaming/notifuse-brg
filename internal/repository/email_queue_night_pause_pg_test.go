package repository

// Real-PostgreSQL checks for the night pause side of the queue fetch, run the same way
// email_queue_fetch_pg_test.go runs (NOTIFUSE_TEST_PG_DSN or skip): the paused rows must be
// left out of the fetch in SQL, so that a paused campaign's backlog cannot fill every batch
// ahead of the rows that may go, and a row with no From address must be left to the
// worker's per-row check.

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedNightQueueRow inserts one due pending broadcast row of a campaign, from fromAddress
// ("" for none), with a payload the repository can unmarshal.
func seedNightQueueRow(t *testing.T, db *sql.DB, integrationID, id, sourceID, fromAddress string) {
	t.Helper()
	payload := "{}"
	if fromAddress != "" {
		payload = fmt.Sprintf(`{"from_address": %q}`, fromAddress)
	}
	_, err := db.Exec(`
		INSERT INTO email_queue
		(id, status, priority, source_type, source_id, integration_id, provider_kind,
		 contact_email, message_id, template_id, payload, attempts, max_attempts, created_at, updated_at)
		VALUES ($1, 'pending', $2, 'broadcast', $3, $4, 'smtp',
		        'contact-' || $5 || '@example.com', $5, 'template-1', $6::jsonb, 0, 3, NOW(), NOW())
	`, id, domain.EmailQueuePriorityMarketing, sourceID, integrationID, id, payload)
	require.NoError(t, err)
}

// nightFilter builds the filter of a round whose clock is at the moment given: which
// campaigns and domains are paused by their own rule at that moment, which have a rule of
// their own, and whether the workspace's default rule holds.
func nightFilter(now time.Time, rows ...domain.NightPauseRow) *domain.NightPauseFetchFilter {
	workspaceRule := domain.DefaultNightPauseRule()
	filter := &domain.NightPauseFetchFilter{}
	for _, row := range rows {
		switch row.Kind {
		case domain.NightPauseKindSender:
			filter.DomainsOwn = append(filter.DomainsOwn, row.Ref)
			if domain.NightPauseRowPaused(row, workspaceRule, now) {
				filter.DomainsPaused = append(filter.DomainsPaused, row.Ref)
			}
		case domain.NightPauseKindAutomation, domain.NightPauseKindBroadcast:
			ref := domain.CampaignRef{Kind: row.Kind, ID: row.Ref}
			filter.CampaignsOwn = append(filter.CampaignsOwn, ref)
			if domain.NightPauseRowPaused(row, workspaceRule, now) {
				filter.CampaignsPaused = append(filter.CampaignsPaused, ref)
			}
		}
	}
	holds, _ := domain.NightPauseWindowHolds(workspaceRule, now)
	filter.WorkspacePaused = holds
	return filter
}

// A never campaign's rows go out while a thousand paused rows of other campaigns stand
// before them in the queue.
func TestEmailQueueFetch_NightPause_NeverCampaignGoesOutBeforeAPausedThousand(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)

	for i := 0; i < 1000; i++ {
		seedNightQueueRow(t, db, "intg-1", fmt.Sprintf("paused-%04d", i), "bc-paused", "news@paused.example.com")
	}
	seedNightQueueRow(t, db, "intg-1", "never-1", "bc-never", "news@never.example.com")
	seedNightQueueRow(t, db, "intg-1", "never-2", "bc-never", "news@never.example.com")

	// 04:00 Brisbane, inside the default window: every campaign without a rule of its own
	// is paused by the workspace.
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC) // 04:00 in Brisbane
	never := domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "bc-never", Mode: domain.NightPauseModeNever}
	filter := nightFilter(now, never)

	entries, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, nil, filter)
	require.NoError(t, err)
	require.Len(t, entries, 2, "the never campaign's two rows, and not one of the paused thousand")
	for _, entry := range entries {
		assert.Equal(t, "bc-never", entry.SourceID)
	}
}

// The filter answers the three levels: a campaign paused by its own rule, a campaign open
// by its own rule over a paused domain, a domain paused by its own rule, and the workspace
// holding the campaigns with no rule of their own.
func TestEmailQueueFetch_NightPause_TheLevelsDecide(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)

	// A campaign paused by its own rule, over a domain whose own rule does not hold.
	seedNightQueueRow(t, db, "intg-1", "own-paused", "bc-own-paused", "news@open.example.com")
	// A campaign open by its own rule, over a domain paused by its own.
	seedNightQueueRow(t, db, "intg-1", "own-open", "bc-own-open", "news@paused.example.com")
	// A campaign with no rule of its own, over the paused domain: held through the domain.
	seedNightQueueRow(t, db, "intg-1", "follows-paused-domain", "bc-follows", "news@paused.example.com")
	// A campaign with no rule of its own, over a domain whose own rule does not hold: open,
	// whatever the workspace says.
	seedNightQueueRow(t, db, "intg-1", "follows-open-domain", "bc-follows", "news@open.example.com")
	// A campaign with no rule of its own, over a domain with no rule either: the workspace
	// holds it.
	seedNightQueueRow(t, db, "intg-1", "follows-workspace", "bc-follows", "news@bare.example.com")

	// 04:00 Brisbane: the workspace rule holds.
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	rows := []domain.NightPauseRow{
		{Kind: domain.NightPauseKindBroadcast, Ref: "bc-own-paused", Mode: domain.NightPauseModeHours, From: strPtr("00:00"), To: strPtr("23:59")},
		{Kind: domain.NightPauseKindBroadcast, Ref: "bc-own-open", Mode: domain.NightPauseModeNever},
		{Kind: domain.NightPauseKindSender, Ref: "paused.example.com", Mode: domain.NightPauseModeHours, From: strPtr("00:00"), To: strPtr("23:59")},
		{Kind: domain.NightPauseKindSender, Ref: "open.example.com", Mode: domain.NightPauseModeNever},
	}
	filter := nightFilter(now, rows...)

	entries, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, nil, filter)
	require.NoError(t, err)
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	assert.ElementsMatch(t, []string{"own-open", "follows-open-domain"}, ids)
}

// A row with no From address is left to the worker's per-row check once a domain has a rule of its
// own: the SQL cannot see the domain its sender resolves to. While none has, the workspace answers for
// every sender, and the row stays in the queue with the rest.
func TestEmailQueueFetch_NightPause_ARowWithNoFromIsLeftToTheWorker(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)

	seedNightQueueRow(t, db, "intg-1", "no-from", "bc-follows", "")

	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC) // 04:00 Brisbane: the workspace holds
	entries, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, nil, nightFilter(now))
	require.NoError(t, err)
	require.Empty(t, entries)

	filter := nightFilter(now, domain.NightPauseRow{Kind: domain.NightPauseKindSender, Ref: "never.example.com", Mode: domain.NightPauseModeNever})
	entries, err = repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, nil, filter)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "no-from", entries[0].ID)
}

// Outside the window the workspace's rule leaves nothing out: a campaign that follows and a
// domain with no rule of its own are both fetched, and only the domain whose own window
// holds around the clock stays out.
func TestEmailQueueFetch_NightPause_OutsideTheWindowEverythingIsFetched(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)

	seedNightQueueRow(t, db, "intg-1", "row-1", "bc-follows", "news@paused.example.com")
	seedNightQueueRow(t, db, "intg-1", "row-2", "bc-follows", "news@bare.example.com")
	seedNightQueueRow(t, db, "intg-1", "row-3", "bc-own", "news@never.example.com")

	// 12:00 Brisbane: outside the default window; the paused domain's own window
	// (00:00-23:59) still holds.
	now := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC) // 12:00 in Brisbane
	rows := []domain.NightPauseRow{
		{Kind: domain.NightPauseKindBroadcast, Ref: "bc-own", Mode: domain.NightPauseModeNever},
		{Kind: domain.NightPauseKindSender, Ref: "paused.example.com", Mode: domain.NightPauseModeHours, From: strPtr("00:00"), To: strPtr("23:59")},
	}
	filter := nightFilter(now, rows...)

	entries, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, nil, filter)
	require.NoError(t, err)
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	assert.ElementsMatch(t, []string{"row-2", "row-3"}, ids)
}

// The query and the function that decides say the same of every row, for every set of rules there can
// be: each of the six rules (a campaign that never pauses, one open by its own hours, one paused by
// them, and the same three of a sender's domain) there or not, with the workspace's pause on and off,
// as a flow and as a broadcast with the same id. In the first version the query was put together from
// parts, and with no sender's rule in it and the workspace open it left out every campaign without a
// rule of its own: the whole day, for a workspace with nothing but its Welcome flows' rows.
func TestEmailQueueFetch_NightPause_SaysWhatTheFunctionSays(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	open := func(ref, kind string) domain.NightPauseRow {
		return domain.NightPauseRow{Kind: kind, Ref: ref, Mode: domain.NightPauseModeHours, From: strPtr("20:00"), To: strPtr("21:00")}
	}
	paused := func(ref, kind string) domain.NightPauseRow {
		return domain.NightPauseRow{Kind: kind, Ref: ref, Mode: domain.NightPauseModeHours, From: strPtr("23:00"), To: strPtr("19:00")}
	}
	never := func(ref, kind string) domain.NightPauseRow {
		return domain.NightPauseRow{Kind: kind, Ref: ref, Mode: domain.NightPauseModeNever}
	}
	rules := []domain.NightPauseRow{
		never("c-never", domain.NightPauseKindAutomation), open("c-open", domain.NightPauseKindAutomation), paused("c-paused", domain.NightPauseKindAutomation),
		never("never.example.com", domain.NightPauseKindSender), open("open.example.com", domain.NightPauseKindSender), paused("paused.example.com", domain.NightPauseKindSender),
	}
	type mail struct{ kind, campaign, domain string }
	mails := map[string]mail{}
	for _, kind := range []string{domain.NightPauseKindAutomation, domain.NightPauseKindBroadcast} {
		for _, campaign := range []string{"c-none", "c-never", "c-open", "c-paused"} {
			for _, from := range []string{"none.example.com", "never.example.com", "open.example.com", "paused.example.com", ""} {
				id := fmt.Sprintf("%s-%02d", kind, len(mails))
				mails[id] = mail{kind, campaign, from}
				address := ""
				if from != "" {
					address = "News@" + strings.ToUpper(from[:1]) + from[1:]
				}
				seedNightQueueRow(t, db, "intg-1", id, campaign, address)
			}
		}
	}
	_, err := db.Exec(`UPDATE email_queue SET source_type = split_part(id, '-', 1)`)
	require.NoError(t, err)

	workspaceRule := domain.DefaultNightPauseRule()
	for _, at := range []struct {
		name string
		now  time.Time
		held bool
	}{
		{"12:00 in Brisbane", time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC), false},
		{"04:00 in Brisbane", time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC), true},
	} {
		for set := 0; set < 1<<len(rules); set++ {
			own := map[domain.NightPauseKey]domain.NightPauseRow{}
			var chosen []domain.NightPauseRow
			var names []string
			for i, rule := range rules {
				if set&(1<<i) != 0 {
					chosen, own[rule.Key()] = append(chosen, rule), rule
					names = append(names, rule.Ref)
				}
			}
			filter := nightFilter(at.now, chosen...)
			require.Equal(t, at.held, filter.WorkspacePaused)

			entries, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 1000, nil, nil, nil, filter)
			require.NoError(t, err)
			fetched := map[string]bool{}
			for _, entry := range entries {
				fetched[entry.ID] = true
			}
			for id, one := range mails {
				state := domain.NightPauseInForce(at.now, workspaceRule, own, one.kind, one.campaign, one.domain)
				want := !state.PausedNow
				if one.domain == "" && state.Source != domain.NightPauseSourceCampaign && set>>3 != 0 {
					want = true // it may be a sender with a rule: left to the worker's own check
				}
				require.Equal(t, want, fetched[id], "%s, rules %v, email %+v: the function says %+v", at.name, names, one, state)
			}
		}
	}
}

// A workspace as the migration leaves it, with nothing but the Welcome flows' rows, by day: every
// campaign's emails are fetched.
func TestEmailQueueFetch_NightPause_ByDayWithOnlyTheWelcomeRows(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	seedNightQueueRow(t, db, "intg-1", "welcome", "bc-welcome", "news@mail.example.com")
	seedNightQueueRow(t, db, "intg-1", "cold", "bc-cold", "news@mail.example.com")
	filter := nightFilter(time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC), domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "bc-welcome", Mode: domain.NightPauseModeNever})
	for name, one := range map[string]*domain.NightPauseFetchFilter{"as the worker builds it": filter, "with another sender paused": func() *domain.NightPauseFetchFilter {
		with := *filter
		with.DomainsOwn, with.DomainsPaused = []string{"other.example.com"}, []string{"other.example.com"}
		return &with
	}()} {
		entries, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, nil, one)
		require.NoError(t, err)
		assert.Len(t, entries, 2, name)
	}
}

// strPtr is a string pointer, the shape the rows carry their times in.
func strPtr(v string) *string { return &v }

// Which campaigns still have rows waiting: a pending row keeps its broadcast listed, a
// processing row too, a failed row with a retry to come too — and a failed row that has
// spent its attempts, or a sent one, does not. One query answers it for all of them.
func TestEmailQueue_CampaignsWithQueuedRows(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)

	seedNightQueueRow(t, db, "intg-1", "waiting-1", "bc-pending", "news@example.com")
	seedNightQueueRow(t, db, "intg-1", "waiting-2", "bc-processing", "news@example.com")
	seedNightQueueRow(t, db, "intg-1", "waiting-3", "bc-retrying", "news@example.com")
	seedNightQueueRow(t, db, "intg-1", "waiting-4", "bc-spent", "news@example.com")
	seedNightQueueRow(t, db, "intg-1", "waiting-5", "bc-sent", "news@example.com")
	seedNightQueueRow(t, db, "intg-1", "waiting-6", "auto-1", "news@example.com")

	_, err := db.Exec(`UPDATE email_queue SET status = 'processing' WHERE id = 'waiting-2'`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE email_queue SET status = 'failed', attempts = 1, max_attempts = 3 WHERE id = 'waiting-3'`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE email_queue SET status = 'failed', attempts = 3, max_attempts = 3 WHERE id = 'waiting-4'`)
	require.NoError(t, err)
	_, err = db.Exec(`DELETE FROM email_queue WHERE id = 'waiting-5'`)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE email_queue SET source_type = 'automation' WHERE id = 'waiting-6'`)
	require.NoError(t, err)

	refs := []domain.CampaignRef{
		{Kind: domain.NightPauseKindBroadcast, ID: "bc-pending"},
		{Kind: domain.NightPauseKindBroadcast, ID: "bc-processing"},
		{Kind: domain.NightPauseKindBroadcast, ID: "bc-retrying"},
		{Kind: domain.NightPauseKindBroadcast, ID: "bc-spent"},
		{Kind: domain.NightPauseKindBroadcast, ID: "bc-sent"},
		{Kind: domain.NightPauseKindAutomation, ID: "auto-1"},
	}
	waiting, err := repo.CampaignsWithQueuedRows(context.Background(), emailQueueFetchPGWorkspace, refs)
	require.NoError(t, err)
	assert.True(t, waiting[refs[0]], "a pending row keeps its broadcast")
	assert.True(t, waiting[refs[1]], "a processing row keeps its broadcast")
	assert.True(t, waiting[refs[2]], "a failed row with a retry to come keeps its broadcast")
	assert.False(t, waiting[refs[3]], "a failed row that spent its attempts does not")
	assert.False(t, waiting[refs[4]], "a broadcast with no rows does not")
	assert.True(t, waiting[refs[5]], "a flow's rows count the same way")

	empty, err := repo.CampaignsWithQueuedRows(context.Background(), emailQueueFetchPGWorkspace, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)
}
