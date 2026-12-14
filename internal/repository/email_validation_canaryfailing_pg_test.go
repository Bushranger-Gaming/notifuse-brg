package repository

// Round 5, B6: a safe control inbox ends the spell of failures. RecordCanary with ok clears failing_since (until now only a person's answer did), so a
// server that answers its control inbox is not treated as one that has had only failures for an hour. A control inbox that is not safe changes nothing.
// Real PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_ASafeControlInboxEndsTheSpellOfFailures(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	server := repo.ForServer(2)
	require.NoError(t, server.EnsureServer(ctx, evWorkspace))
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	read := func() domain.EmailValidationServerFact {
		facts, err := repo.ServerFacts(ctx, evWorkspace)
		require.NoError(t, err)
		for _, f := range facts {
			if f.Server == 2 {
				return f
			}
		}
		t.Fatal("no row for server 2")
		return domain.EmailValidationServerFact{}
	}
	for i := 0; i < 3; i++ {
		require.NoError(t, server.RecordProbeResult(ctx, evWorkspace, t0.Add(time.Duration(i)*time.Minute), "the checker is down"))
	}
	require.NotNil(t, read().FailingSince)
	assert.NotEmpty(t, read().StrandedWhy(t0.Add(70*time.Minute)), "an hour of only failures")

	require.NoError(t, server.RecordCanary(ctx, evWorkspace, t0.Add(30*time.Minute), false))
	assert.NotNil(t, read().FailingSince, "a control inbox that did not answer safe ends nothing")

	require.NoError(t, server.RecordCanary(ctx, evWorkspace, t0.Add(40*time.Minute), true))
	assert.Nil(t, read().FailingSince, "a safe one ends the spell")
	assert.Empty(t, read().StrandedWhy(t0.Add(70*time.Minute)), "and the server is not stranded")

	// Only its own row: another server's spell goes on.
	other := repo.ForServer(3)
	require.NoError(t, other.EnsureServer(ctx, evWorkspace))
	require.NoError(t, other.RecordProbeResult(ctx, evWorkspace, t0, "down"))
	require.NoError(t, server.RecordCanary(ctx, evWorkspace, t0.Add(50*time.Minute), true))
	facts, err := repo.ServerFacts(ctx, evWorkspace)
	require.NoError(t, err)
	for _, f := range facts {
		if f.Server == 3 {
			assert.NotNil(t, f.FailingSince, "server 3's spell is its own")
		}
	}
}
