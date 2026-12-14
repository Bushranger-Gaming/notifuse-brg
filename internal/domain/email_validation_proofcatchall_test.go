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
