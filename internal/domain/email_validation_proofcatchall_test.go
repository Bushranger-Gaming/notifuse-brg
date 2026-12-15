package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Round 3, C13: the proof that came back "risky, catch-all" is owed again, at most three times in all and a minute apart; an answer older than ten
// minutes is not counted.
func TestEmailValidationGate_TheProofsCatchAllAnswersWaitAMinute(t *testing.T) {
	last := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	gate := EmailValidationGate{MailProofCatchAll: 1, MailProofCatchAllAt: &last}
	assert.True(t, gate.ProofCatchAllWaits(last.Add(30*time.Second)), "a minute has not passed")
	assert.False(t, gate.ProofCatchAllWaits(last.Add(time.Minute)), "a minute has passed: the proof is asked")
	gate.MailProofCatchAll = EmailValidationMailProofCatchAllTries
	assert.False(t, gate.ProofCatchAllWaits(last.Add(time.Second)), "the third ended it: nothing more is owed")
	gate.MailProofCatchAll = 2
	assert.Equal(t, 2, gate.ProofCatchAllCount(last.Add(9*time.Minute)))
	assert.Zero(t, gate.ProofCatchAllCount(last.Add(11*time.Minute)), "older than ten minutes is not counted")
	assert.False(t, gate.ProofCatchAllWaits(last.Add(11*time.Minute)))
	assert.False(t, EmailValidationGate{}.ProofCatchAllWaits(last), "no answer, nothing owed")
}

// R14: a server that rests is one that can not ask, with its words in the status; after the rest, until the one question after it is good, it still is.
func TestEmailValidationServerFact_ARestingServerCanNotAsk(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	until := now.Add(3 * time.Minute)
	assert.Equal(t, "", EmailValidationServerFact{}.StrandedWhy(now))
	assert.Equal(t, "port 25 stalls: rests until 09:03 UTC", EmailValidationServerFact{RestingUntil: &until}.StrandedWhy(now))
	assert.Equal(t, "port 25 stalls: asked once more before it goes on", EmailValidationServerFact{RestingUntil: &until}.StrandedWhy(until.Add(time.Second)),
		"after its rest it is still one that can not ask until the try is good")
	// The numbers of the rule are named, beside each other.
	assert.Equal(t, 12*time.Second, EmailValidationStallAfter)
	assert.Equal(t, 2, EmailValidationStallsToRest)
	assert.Equal(t, 10*time.Minute, EmailValidationStallWithin)
	assert.Equal(t, 5*time.Minute, EmailValidationStallRest)
}
