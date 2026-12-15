package service_test

// Round 6, F3: a failed recovery is never recorded as safe. The control inbox's answer after a rest is judged BEFORE anything is recorded about it: a safe
// answer that took more than 12 seconds records the control as not good (no fresh proof, failing_since as it was) and is a bad try; and when writing the
// proof returns an error the try is a bad one (no "good" without its proof written). Real PostgreSQL, the real worker, a fake checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingSince is when the failures of a server began, nil when it has none.
func (b *multiBed) failingSince(id int) *time.Time {
	b.t.Helper()
	facts, err := b.repo.ServerFacts(b.ctx, evWS)
	require.NoError(b.t, err)
	for _, f := range facts {
		if f.Server == id {
			return f.FailingSince
		}
	}
	return nil
}

func TestRest_ASafeAnswerThatCameTooSlowIsNotAFreshProof(t *testing.T) {
	b := newMultiBed(t, 1, defaultEvSettings())
	b.controlsGood()
	control := b.mailSettings().ControlAddressOf()
	b.stallsOf(1, func(email string) bool { return email == control }) // safe, but after 13 seconds
	require.NoError(t, b.repo.ForServer(1).RecordProbeResult(b.ctx, evWS, b.clock.Now().Add(-10*time.Minute), "the checker is down"))
	require.NotNil(t, b.failingSince(1))
	until := b.restNow(1)
	b.upload("slow", mixedPeople(3)...)
	before := b.gateOf(1)
	b.clock.t = until.Add(time.Second)
	b.worker.ProcessWorkspace(b.ctx, b.ws)

	g := b.gateOf(1)
	require.NotNil(t, g.CanaryOK)
	assert.False(t, *g.CanaryOK, "a safe answer after 13 seconds records the control as not good")
	require.NotNil(t, g.CanaryAt)
	assert.NotNil(t, before.CanaryAt)
	assert.True(t, g.CanaryAt.After(*before.CanaryAt), "it was recorded, as not good: no fresh proof")
	assert.NotNil(t, b.failingSince(1), "the spell of failures is not ended by it")
	require.NotNil(t, g.RestingUntil)
	assert.True(t, g.RestingUntil.After(b.clock.Now().Add(4*time.Minute)), "the server rests again")
	assert.Equal(t, 1, g.RestBadTries, "and it is a bad try")
	assert.Empty(t, b.asksOf(1), "nobody is asked")
}

func TestRest_ATryWhoseProofCanNotBeWrittenIsABadTry(t *testing.T) {
	b := newMultiBed(t, 1, defaultEvSettings())
	b.controlsGood()
	until := b.restNow(1)
	b.upload("proof", mixedPeople(3)...)
	// Writing the proof fails: the update that ends the rest with a safe control inbox is refused by the database.
	b.exec(`CREATE FUNCTION refuse_the_proof() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'the proof can not be written'; END $$ LANGUAGE plpgsql`)
	b.exec(`CREATE TRIGGER refuse_the_proof BEFORE UPDATE ON email_validation_state FOR EACH ROW
		WHEN (NEW.canary_ok IS TRUE AND OLD.resting_until IS NOT NULL AND NEW.resting_until IS NULL) EXECUTE FUNCTION refuse_the_proof()`)
	before := b.gateOf(1)
	b.clock.t = until.Add(time.Second)
	b.worker.ProcessWorkspace(b.ctx, b.ws)

	g := b.gateOf(1)
	require.NotNil(t, g.RestingUntil, "no \"good\" without its proof written: the server still rests")
	assert.True(t, g.RestingUntil.After(b.clock.Now().Add(4*time.Minute)), "for another five minutes")
	assert.Equal(t, 1, g.RestBadTries, "the try is a bad one")
	assert.True(t, g.CanaryAt.Equal(*before.CanaryAt), "nothing was recorded about the control inbox")
	assert.Empty(t, b.asksOf(1))
	assert.Contains(t, b.log.text(), "could not record the control inbox's answer after a rest")
	assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(b.firstJob(), mixedPeople(3)[0]).State)
}

// firstJob is the id of the only job of the bed.
func (b *multiBed) firstJob() string {
	b.t.Helper()
	var id string
	require.NoError(b.t, b.db.QueryRow(`SELECT id FROM email_validation_jobs ORDER BY created_at LIMIT 1`).Scan(&id))
	return id
}
