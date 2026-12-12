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

	entries, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, filter)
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

	entries, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, filter)
	require.NoError(t, err)
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	assert.ElementsMatch(t, []string{"own-open", "follows-open-domain"}, ids)
}

// A row with no From address is never left out by the night filter: the SQL cannot see the
// domain its sender resolves to, and the worker's per-row check decides.
func TestEmailQueueFetch_NightPause_ARowWithNoFromIsLeftToTheWorker(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)

	seedNightQueueRow(t, db, "intg-1", "no-from", "bc-follows", "")

	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC) // 04:00 Brisbane: the workspace holds
	filter := nightFilter(now)

	entries, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, filter)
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

	entries, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, filter)
	require.NoError(t, err)
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.ID)
	}
	assert.ElementsMatch(t, []string{"row-2", "row-3"}, ids)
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
