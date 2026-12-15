package repository

// The "since" columns of a server's row (round 3, point 1 and C4): the moment a listing was FIRST seen and the moment the failures BEGAN are set
// once and kept by every later look and failure, and cleared by what ends them. Real PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_ASinceMomentIsTheFirstOneAndAnyLaterLookKeepsIt(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	server := repo.ForServer(2)
	require.NoError(t, server.EnsureServer(ctx, evWorkspace))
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
	t0 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

	// A listing: the first look sets it, the looks after it (one every minute) keep it, a clean look clears it, the next listing is a new one.
	for i := 0; i < 70; i++ {
		at := t0.Add(time.Duration(i) * time.Minute)
		require.NoError(t, server.SetIPListed(ctx, evWorkspace, &at))
	}
	require.NotNil(t, read().IPListedAt)
	assert.True(t, t0.Equal(*read().IPListedAt), "listed since the first look, not the 70th: %s", read().IPListedAt)
	assert.NotEmpty(t, read().StrandedWhy(t0.Add(70*time.Minute)), "after 70 minutes of looks it has been listed for more than an hour")
	require.NoError(t, server.SetIPListed(ctx, evWorkspace, nil))
	assert.Nil(t, read().IPListedAt)
	later := t0.Add(3 * time.Hour)
	require.NoError(t, server.SetIPListed(ctx, evWorkspace, &later))
	assert.True(t, later.Equal(*read().IPListedAt), "a new listing begins its own hour")
	// Another server's row is not touched.
	one := repo.ForServer(1)
	require.NoError(t, one.EnsureServer(ctx, evWorkspace))
	facts, err := repo.ServerFacts(ctx, evWorkspace)
	require.NoError(t, err)
	for _, f := range facts {
		if f.Server == 1 {
			assert.Nil(t, f.IPListedAt)
		}
	}

	// The failures: the first one after a success begins them, the later ones keep the moment, a success ends them.
	for i := 0; i < 70; i++ {
		require.NoError(t, server.RecordProbeResult(ctx, evWorkspace, t0.Add(time.Duration(i)*time.Minute), "the checker is down"))
	}
	f := read()
	require.NotNil(t, f.FailingSince)
	assert.True(t, t0.Equal(*f.FailingSince), "failing since the first failure, not the 70th: %s", f.FailingSince)
	assert.True(t, t0.Add(69*time.Minute).Equal(*f.LastErrorAt), "the last failure is still the last")
	assert.Equal(t, domain.EmailValidationStrandedFailingWhy, f.StrandedWhy(t0.Add(70*time.Minute)))
	require.NoError(t, server.RecordProbeResult(ctx, evWorkspace, t0.Add(71*time.Minute), ""))
	assert.Nil(t, read().FailingSince, "a success ends the failures")
	assert.Empty(t, read().StrandedWhy(t0.Add(72*time.Minute)))
	require.NoError(t, server.RecordProbeResult(ctx, evWorkspace, t0.Add(80*time.Minute), "the checker is down"))
	assert.True(t, t0.Add(80*time.Minute).Equal(*read().FailingSince), "the next failure begins a new hour")

	// A successful Test connection ends them too; a failed one does not.
	require.NoError(t, server.RecordTest(ctx, evWorkspace, domain.EmailValidationLastTest{At: t0.Add(85 * time.Minute), OK: false, Status: "502", Error: "bad gateway"}))
	assert.NotNil(t, read().FailingSince, "a failed test is not a success")
	require.NoError(t, server.RecordTest(ctx, evWorkspace, domain.EmailValidationLastTest{At: t0.Add(86 * time.Minute), OK: true, Status: "200"}))
	assert.Nil(t, read().FailingSince, "a successful test ends the failures")

	// Another address is another sender: what the old one failed at is forgotten with the rest.
	require.NoError(t, server.RecordProbeResult(ctx, evWorkspace, t0.Add(90*time.Minute), "the checker is down"))
	require.NoError(t, server.SetIPListed(ctx, evWorkspace, &later))
	_, err = server.ForgetAddress(ctx, evWorkspace, "https://one.example", t0.Add(91*time.Minute))
	require.NoError(t, err)
	forgot, err := server.ForgetAddress(ctx, evWorkspace, "https://two.example", t0.Add(92*time.Minute))
	require.NoError(t, err)
	assert.True(t, forgot)
	assert.Nil(t, read().FailingSince)
	assert.Nil(t, read().IPListedAt)
}
