package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// A refused save is counted by the server (in a row of its own, "refused:<table>"), and the keeper tells it on change like the others: one error
// line when saves begin to be refused, none while it goes on, one line when it has been quiet for an hour. It is not told as a change that went
// through without its record: nothing went through.
func TestSettingChangeKeeper_ARefusedSaveIsToldOnChange(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	refused := func(count int64, at time.Time) domain.SettingChangeFailure {
		return domain.SettingChangeFailure{Source: domain.SettingChangeSourceWorkspace, WorkspaceID: "ws-1", Table: "broadcasts", Refused: true, Failures: count,
			LastFailedAt: at, LastSQLState: "42P01", LastWhoKind: "key", LastWho: "key-3"}
	}
	repo := &fakeSettingChangeRepository{}
	log := newRecordingLog()
	keeper := NewSettingChangeKeeper(repo, 400, log)
	clock := now
	keeper.now = func() time.Time { return clock }

	repo.failures = []domain.SettingChangeFailure{refused(1, now)}
	keeper.Check(context.Background())
	lines := log.withEvent(SettingChangeSaveRefusedEvent)
	require.Len(t, lines, 1)
	assert.Equal(t, "error", lines[0]["level"])
	assert.Equal(t, "broadcasts", lines[0]["table"])
	assert.Equal(t, "ws-1", lines[0]["workspace_id"])
	assert.Equal(t, "key", lines[0]["who_kind"])
	assert.Equal(t, "key-3", lines[0]["who"])
	assert.EqualValues(t, 1, lines[0]["refused"])
	assert.Empty(t, log.withEvent(SettingChangeRecordFailedEvent), "nothing went through without its record")

	// the same count, then a count that grew: still the one line
	clock = now.Add(10 * time.Minute)
	keeper.Check(context.Background())
	repo.failures = []domain.SettingChangeFailure{refused(5, now.Add(11*time.Minute))}
	clock = now.Add(15 * time.Minute)
	keeper.Check(context.Background())
	assert.Len(t, log.withEvent(SettingChangeSaveRefusedEvent), 1)

	// the count of the table's own failures is another count: it begins its own line
	repo.failures = []domain.SettingChangeFailure{refused(5, now.Add(11*time.Minute)),
		{Source: domain.SettingChangeSourceWorkspace, WorkspaceID: "ws-1", Table: "broadcasts", Failures: 1, LastFailedAt: now.Add(16 * time.Minute)}}
	clock = now.Add(17 * time.Minute)
	keeper.Check(context.Background())
	assert.Len(t, log.withEvent(SettingChangeRecordFailedEvent), 1)
	assert.Len(t, log.withEvent(SettingChangeSaveRefusedEvent), 1)

	// quiet for an hour: one line, and a refusal after it begins again
	clock = now.Add(15*time.Minute + 61*time.Minute)
	keeper.Check(context.Background())
	assert.NotEmpty(t, log.withEvent(SettingChangeRecordQuietEvent))
	repo.failures = []domain.SettingChangeFailure{refused(6, now.Add(2*time.Hour))}
	clock = now.Add(2*time.Hour + time.Minute)
	keeper.Check(context.Background())
	assert.Len(t, log.withEvent(SettingChangeSaveRefusedEvent), 2)
}
