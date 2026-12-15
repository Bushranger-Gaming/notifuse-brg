package repository

// Round 3, C3: the hold of a person whose timeout a server is owed a proof for. Real PostgreSQL (NOTIFUSE_TEST_PG_DSN).

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// C3: a person whose timeout another server is owed a proof for is left to that server for a while, so two servers can not take the person by turns
// for ever (each leaving its control inbox owed); the hold ends, and with one server nothing is left aside.
func TestEmailValidationRepo_APersonOwedAProofByOneServerIsLeftToItForAWhile(t *testing.T) {
	ctx := context.Background()
	b := newAskedHostBed(t)
	b.exec(`UPDATE email_validation_rows SET state = 'waiting', lane = 'port25', provider_group = 'other' WHERE id = $1`, b.ids[0])
	b.counters()
	claim := func(server int, now time.Time) bool {
		found, err := b.repo.ForServer(server).ProcessNextProbe(ctx, evWorkspace, now, domain.EmailValidationLanePort25, nil,
			func(domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
				return domain.EmailValidationDecision{}, nil
			})
		require.NoError(t, err)
		return found
	}
	has := func(server int, now time.Time) bool {
		ok, err := b.repo.ForServer(server).HasProbeWork(ctx, evWorkspace, now, domain.EmailValidationLanePort25, nil)
		require.NoError(t, err)
		return ok
	}
	b.exec(`UPDATE email_validation_rows SET owed_server = 2, owed_at = $2 WHERE id = $1`, b.ids[0], b.at)
	inHold := b.at.Add(time.Minute)
	assert.False(t, has(3, inHold), "another server does not see the person as work")
	assert.False(t, claim(3, inHold), "and does not take it")
	assert.True(t, has(2, inHold), "the server it is owed by does")
	assert.True(t, claim(2, inHold), "and takes it")
	// After the hold any server takes it.
	b.exec(`UPDATE email_validation_rows SET owed_server = 2, owed_at = $2 WHERE id = $1`, b.ids[0], b.at)
	assert.True(t, claim(3, b.at.Add(domain.EmailValidationOwedHold+time.Second)), "a server that is gone strands nobody for longer than the hold")
	// A person nobody is owed anything for, and one owed to the server itself (the only server there is), is nobody's to leave aside.
	b.exec(`UPDATE email_validation_rows SET owed_server = NULL, owed_at = NULL WHERE id = $1`, b.ids[0])
	assert.True(t, claim(3, inHold))
	b.exec(`UPDATE email_validation_rows SET owed_server = 1, owed_at = $2 WHERE id = $1`, b.ids[0], b.at)
	assert.True(t, claim(1, inHold))
}
