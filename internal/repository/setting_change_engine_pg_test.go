package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// The engine's own changes in the record of changes (docs/setting-changes.md), on a real PostgreSQL and the real engine: the judging of a day and
// the 5% stop say "engine" and which part; an owner's save says who; and with the record broken an owner's save stops and the 5% stop goes through.

type recordedChange struct {
	What, Which, Operation, WhoKind, Who, WhoName, Route, Reason string
	Changes                                                      map[string]map[string]any
}

func recordedChanges(t *testing.T, db *sql.DB, where string, args ...any) []recordedChange {
	t.Helper()
	query := `SELECT what, which, operation, who_kind, who, who_name, route, reason, changes FROM setting_changes`
	if where != "" {
		query += ` WHERE ` + where
	}
	rows, err := db.Query(query+` ORDER BY id`, args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []recordedChange
	for rows.Next() {
		var c recordedChange
		var raw []byte
		require.NoError(t, rows.Scan(&c.What, &c.Which, &c.Operation, &c.WhoKind, &c.Who, &c.WhoName, &c.Route, &c.Reason, &raw))
		require.NoError(t, json.Unmarshal(raw, &c.Changes))
		out = append(out, c)
	}
	require.NoError(t, rows.Err())
	return out
}

func entryJSON(t *testing.T, entry map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(entry)
	require.NoError(t, err)
	return string(raw)
}

func TestSettingChanges_TheJudgingOfADayAndTheStopSayEngine(t *testing.T) {
	yesterday := utc(2026, 12, 11, 12, 0)
	now := utc(2026, 12, 12, 0, 20)

	t.Run("the judging of a day", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.setUp("mail.example.com", warmingFromMessageHistory(5))
		rig.sends("mail.example.com", 700, 56, yesterday)
		var last int64
		require.NoError(t, rig.db.QueryRow(`SELECT coalesce(max(id), 0) FROM setting_changes`).Scan(&last))

		rig.run(now)

		rows := recordedChanges(t, rig.db, `id > $1`, last)
		require.Len(t, rows, 1, "one judging, one row")
		row := rows[0]
		assert.Equal(t, "sender_domains", row.What)
		assert.Equal(t, "mail.example.com", row.Which)
		assert.Equal(t, "changed", row.Operation)
		assert.Equal(t, "engine", row.WhoKind)
		assert.Equal(t, domain.ChangePartWarmupJudging, row.Who)
		assert.Empty(t, row.Route)
		assert.JSONEq(t, `{"old":5,"new":6}`, entryJSON(t, row.Changes["warmup_day"]), "a cut by the judging says from what to what")
		assert.Equal(t, domain.SenderWarmupStatusSteppedBack, row.Changes["warmup_status"]["new"])
		assert.Contains(t, row.Changes, "warmup_cap")
	})

	t.Run("the 5% stop", func(t *testing.T) {
		rig := newWarmupRig(t)
		rig.plain("mail.example.com", nil)
		rig.sends("mail.example.com", 100, 5, utc(2026, 12, 12, 9, 0))
		var last int64
		require.NoError(t, rig.db.QueryRow(`SELECT coalesce(max(id), 0) FROM setting_changes`).Scan(&last))

		rig.run(utc(2026, 12, 12, 10, 0))

		rows := recordedChanges(t, rig.db, `id > $1`, last)
		require.Len(t, rows, 1)
		assert.Equal(t, "engine", rows[0].WhoKind)
		assert.Equal(t, domain.ChangePartBounceStop, rows[0].Who)
		assert.JSONEq(t, `{"old":"active","new":"held_gate"}`, entryJSON(t, rows[0].Changes["state"]))
		assert.Equal(t, "5% of today's emails bounced", rows[0].Changes["state_reason"]["new"])
		assert.NotContains(t, rows[0].Changes, "bounce_stop_today_rate", "today's rate changes by itself and is not recorded")
	})
}

// A save by an owner stops when the record cannot be written, with a clear error and nothing changed; the 5% stop in the same state goes
// through, and the failure is counted where the server reads it.
func TestSettingChanges_ABrokenRecordStopsAnOwnersSaveAndNotTheStop(t *testing.T) {
	rig := newWarmupRig(t)
	rig.plain("mail.example.com", nil)
	rig.sends("mail.example.com", 100, 5, utc(2026, 12, 12, 9, 0))
	rig.plain("other.example.com", nil)

	// Both the record and its counter renamed away: the worst case.
	for _, table := range []string{"setting_changes", "setting_change_failures"} {
		_, err := rig.db.Exec(`ALTER TABLE ` + table + ` RENAME TO ` + table + `_away`)
		require.NoError(t, err)
	}

	ownerCtx := domain.WithChangeActor(domain.WithChangeWho(context.Background(), domain.ChangeWho{Route: "/api/senderDomains.update"}), "owner-1", "user")
	req := domain.UpdateSenderDomainRequest{WorkspaceID: senderDomainPGWorkspace, Domain: "other.example.com", DailyCap: intp(777)}
	_, _, _, err := rig.domains.Patch(ownerCtx, senderDomainPGWorkspace, &req, domain.DefaultCancelOnReleaseRule(), time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC), "owner")
	var pgErr *pq.Error
	require.True(t, errors.As(err, &pgErr), "%v", err)
	assert.Equal(t, pq.ErrorCode(schema.SettingChangeFailureState), pgErr.Code)
	assert.NotEqual(t, 777, rig.record("other.example.com").DailyCap, "the owner's save did not happen")

	rig.run(utc(2026, 12, 12, 10, 0))
	state, _ := rig.stateOf("mail.example.com")
	assert.Equal(t, domain.SenderDomainStateHeldGate, state, "the 5% stop went through without its record")

	for _, table := range []string{"setting_changes", "setting_change_failures"} {
		_, err := rig.db.Exec(`ALTER TABLE ` + table + `_away RENAME TO ` + table)
		require.NoError(t, err)
	}
	// With the record back and its counter there, the stop of the other domain is recorded again, and an owner's save too.
	_, _, _, err = rig.domains.Patch(ownerCtx, senderDomainPGWorkspace, &req, domain.DefaultCancelOnReleaseRule(), time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC), "owner")
	require.NoError(t, err)
	rows := recordedChanges(t, rig.db, `who = 'owner-1'`)
	require.Len(t, rows, 1)
	assert.Equal(t, "user", rows[0].WhoKind)
	assert.Equal(t, "/api/senderDomains.update", rows[0].Route)
	assert.JSONEq(t, `{"new":777,"old":480}`, entryJSON(t, rows[0].Changes["daily_cap"]))
}
