package repository

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The switch of the pause of all marketing writes its own key and nothing else of the settings, keeps the
// first person who pressed it, and works on a workspace that never saved its sending rules.
func TestSetMarketingPause_OnPostgres(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC)
	pause := func(on bool, by string) domain.MarketingPause {
		return domain.MarketingPause{On: on, Since: at, By: by, ByName: "Name of " + by, Reason: "wrong price"}
	}
	saved := domain.DefaultSendingRules()
	saved.BounceAlert.Enabled = !saved.BounceAlert.Enabled
	for name, rules := range map[string]*domain.SendingRules{"rules saved before": &saved, "never saved": nil} {
		t.Run(name, func(t *testing.T) {
			f := newApplyFixture(t, rules)
			before := f.read(t)

			stands, changed, err := f.repo.SetMarketingPause(ctx, f.id, pause(false, "nobody"))
			require.NoError(t, err)
			assert.False(t, changed, "never paused, nothing to resume")
			assert.False(t, stands.On)
			assert.Equal(t, before, f.read(t))

			stands, changed, err = f.repo.SetMarketingPause(ctx, f.id, pause(true, "tony"))
			require.NoError(t, err)
			assert.True(t, changed)
			assert.Equal(t, pause(true, "tony"), stands)

			after := f.read(t)
			held := after.Settings["sending_rules"].(map[string]any)
			assert.Equal(t, "tony", held["marketing_pause"].(map[string]any)["by"])
			delete(held, "marketing_pause")
			if rules == nil {
				assert.Empty(t, held)
				delete(after.Settings, "sending_rules")
				delete(before.Settings, "sending_rules")
			}
			assert.Equal(t, before.Settings, after.Settings, "nothing else of the settings")
			assert.Equal(t, before.Integrations, after.Integrations)

			stands, changed, err = f.repo.SetMarketingPause(ctx, f.id, pause(true, "adrian"))
			require.NoError(t, err)
			assert.False(t, changed)
			assert.Equal(t, "tony", stands.By, "the first one stays")

			stands, changed, err = f.repo.SetMarketingPause(ctx, f.id, pause(false, "adrian"))
			require.NoError(t, err)
			assert.True(t, changed)
			assert.False(t, stands.On)
			assert.Equal(t, "adrian", stands.By)
		})
	}

	f := newApplyFixture(t, nil)
	_, _, err := f.repo.SetMarketingPause(ctx, "no-such-workspace", pause(true, "tony"))
	var notFound *domain.ErrWorkspaceNotFound
	assert.True(t, errors.As(err, &notFound))

	var wg sync.WaitGroup
	done := make([]bool, 6)
	for i := range done {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, done[i], _ = f.repo.SetMarketingPause(ctx, f.id, pause(true, "tony"))
		}(i)
	}
	wg.Wait()
	changes := 0
	for _, d := range done {
		if d {
			changes++
		}
	}
	assert.Equal(t, 1, changes, "pressed six times at once, switched once")
}

// CountDue counts what would go now: not a row that waits for its time, not one that gave up.
func TestEmailQueue_CountDue_OnPostgres(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	for _, id := range []string{"due-1", "due-2", "later", "retry-due", "gave-up"} {
		seedNightQueueRow(t, db, "intg-1", id, "bc", "news@example.com")
	}
	for id, change := range map[string]string{
		"later":     `next_retry_at = NOW() + INTERVAL '1 hour'`,
		"retry-due": `status = 'failed', attempts = 1, next_retry_at = NOW() - INTERVAL '1 minute'`,
		"gave-up":   `status = 'failed', attempts = max_attempts, next_retry_at = NULL`,
	} {
		_, err := db.Exec(`UPDATE email_queue SET `+change+` WHERE id = $1`, id)
		require.NoError(t, err)
	}
	n, err := repo.CountDue(context.Background(), emailQueueFetchPGWorkspace)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
}

// The worker's filter while all marketing is paused hands over nothing, a row with no From address included.
func TestEmailQueueFetch_MarketingPause_OnPostgres(t *testing.T) {
	repo, db := newEmailQueueFetchPG(t)
	for id, from := range map[string]string{"with-from": "news@example.com", "no-from": ""} {
		seedNightQueueRow(t, db, "intg-1", id, "bc", from)
	}
	fetch := func(filter *domain.NightPauseFetchFilter) int {
		rows, err := repo.FetchPendingForIntegrationWithNightPause(context.Background(), emailQueueFetchPGWorkspace, "intg-1", 100, nil, nil, filter)
		require.NoError(t, err)
		return len(rows)
	}
	assert.Equal(t, 0, fetch(&domain.NightPauseFetchFilter{WorkspacePaused: true}))
	assert.Equal(t, 2, fetch(&domain.NightPauseFetchFilter{}), "the same rows go after the resume")
}
