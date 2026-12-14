package repository

// Round 3, C13: the count of answers "risky, catch-all" of the mailbox that proves the mail-server lane (mail_proof_catchall). One more each time, the
// count starts at one when the last was older than ten minutes, SetMailConfirmAsked starts it over, and every server's row keeps its own. Real
// PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_TheProofsCatchAllAnswersAreCountedInARow(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	day := t0.Format("2006-01-02")
	gateOf := func(r domain.EmailValidationRepository) domain.EmailValidationGate {
		g, err := r.GateState(ctx, evWorkspace, day)
		require.NoError(t, err)
		return g
	}

	for i, at := range []time.Time{t0, t0.Add(time.Minute), t0.Add(2 * time.Minute)} {
		n, err := repo.NoteMailProofCatchAll(ctx, evWorkspace, at)
		require.NoError(t, err)
		assert.Equal(t, i+1, n, "one more each time")
	}
	g := gateOf(repo)
	assert.Equal(t, 3, g.MailProofCatchAll)
	require.NotNil(t, g.MailProofCatchAllAt)
	assert.True(t, g.MailProofCatchAllAt.Equal(t0.Add(2*time.Minute)))
	assert.Equal(t, 3, g.ProofCatchAllCount(t0.Add(3*time.Minute)))

	// Another server's row has its own count.
	other := repo.ForServer(2)
	n, err := other.NoteMailProofCatchAll(ctx, evWorkspace, t0.Add(3*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, 3, gateOf(repo).MailProofCatchAll, "server 1's count is not touched")

	// Any other answer (SetMailConfirmAsked) starts it over.
	require.NoError(t, repo.SetMailConfirmAsked(ctx, evWorkspace, t0.Add(4*time.Minute)))
	g = gateOf(repo)
	assert.Zero(t, g.MailProofCatchAll)
	assert.Nil(t, g.MailProofCatchAllAt)
	assert.Equal(t, 1, gateOf(other).MailProofCatchAll, "and only server 1's")

	// One older than ten minutes is not counted: the count starts at one again.
	n, err = repo.NoteMailProofCatchAll(ctx, evWorkspace, t0.Add(10*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	n, err = repo.NoteMailProofCatchAll(ctx, evWorkspace, t0.Add(19*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 2, n, "nine minutes after: still in a row")
	n, err = repo.NoteMailProofCatchAll(ctx, evWorkspace, t0.Add(30*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 1, n, "eleven minutes after: a new count")
}
