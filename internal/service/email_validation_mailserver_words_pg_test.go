package service_test

// The words of the 12 hours. A row with ms_invalid_once is a person whose mailbox Microsoft's mail server said does not exist and who is asked once
// more before anybody is left out: its reason says so, and the rows the API lists carry asked_again_at (its retry time) for rows in state retry.
// Real PostgreSQL, the real worker.

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMailWords_ARowWithTheNoteSaysWhyAndWhenItIsAskedAgain(t *testing.T) {
	b, jobID, dead := onceBed(t)
	rows, err := b.svc.JobRows(b.ctx, evWS, jobID, 0, 100, nil, nil)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, row.ReasonCode)
		assert.Equal(t, "Microsoft said this mailbox doesn't exist; it is asked once more before anybody is left out", row.Reason)
		require.NotNil(t, row.AskedAgainAt)
		d := b.detail(jobID, row.Email)
		require.NotNil(t, d.RetryAt)
		assert.True(t, row.AskedAgainAt.Equal(*d.RetryAt), "its retry time: %s", row.Email)
		assert.WithinDuration(t, b.clock.Now().Add(domain.EmailValidationMailAskAgainAfter), *row.AskedAgainAt, 30*time.Minute)
		raw, err := json.Marshal(row)
		require.NoError(t, err)
		var parsed map[string]any
		require.NoError(t, json.Unmarshal(raw, &parsed))
		assert.Contains(t, parsed, "asked_again_at")
		assert.Equal(t, "Microsoft said this mailbox doesn't exist; it is asked once more before anybody is left out", parsed["reason"])
	}
	assert.Equal(t, dead[0], rows[0].Email)
}

// Rows that are not in state retry carry no asked_again_at; a row in retry without the note carries it and no such words.
func TestMailWords_OnlyRowsInStateRetryCarryTheTime(t *testing.T) {
	b := mailInvalidBed(t)
	silent, waiting := msSilent(1, 2), refusedFile(1, 2)
	res := b.upload("mixed", append(append([]string{}, silent...), waiting...)...)
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool {
		return b.rowState(res.JobID, silent[1]).State == domain.EmailValidationRowRetry && b.laneGate().MailInvalidStreak == 2
	})
	rows, err := b.svc.JobRows(b.ctx, evWS, res.JobID, 0, 100, nil, nil)
	require.NoError(t, err)
	require.Len(t, rows, 4)
	for _, row := range rows {
		switch row.State {
		case domain.EmailValidationRowRetry:
			require.NotNil(t, row.AskedAgainAt, "a second check: %s", row.Email)
			assert.NotEqual(t, "Microsoft said this mailbox doesn't exist; it is asked once more before anybody is left out", row.Reason, "no note on it: %s", row.Email)
		default:
			assert.Nil(t, row.AskedAgainAt, "%s in state %s", row.Email, row.State)
			raw, err := json.Marshal(row)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), "asked_again_at")
		}
	}
}
