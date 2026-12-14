package service_test

// Round 3, C13: a proving mailbox that comes back "risky, catch-all" (Microsoft takes every address for a moment: about 16 of 100 answers of real
// outlook.com mailboxes on 13 December), or, as C9 reads it, a plain "safe" at a name other than the three hotmail names, is neither a good answer
// nor a refusal. The proof stays owed: asked again at the lane's next turn, at most three times in all and a minute apart, before the next person is
// asked, and no silent check is counted for it; after the third the round goes on as before the rule. Real PostgreSQL, the real worker with a restart
// before every pass, a local checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// asksAsProof are the askings of the mailbox as the proof of the lane (the checker is told so: kind known-good), in time order.
func (b *evBed) asksAsProof(email string) []evAsk {
	return b.asked(func(a evAsk) bool { return a.email == email && a.kind == "known-good" })
}

// Five refusals wait and the proof is due. It answers catch-all twice and then safe: the proof is asked three times in all, a minute apart, nobody else is
// asked meanwhile, no silent check is counted, and the five are confirmed; the lane never stops.
func TestMailProofCatchAll_TheProofIsAskedAgainAndTheNextPersonWaitsForIt(t *testing.T) {
	b, people, _ := proofBed(t, 20)
	newest := people[19]
	b.answerBy(newest, "mmrisky", "mmrisky", "mmsafe")
	dead := refusedFile(1, 8)
	res := b.upload("dead", dead...)
	checksAfterFirst, checksAfterThird := -1, -1
	b.runRestarting(res.JobID, 600, 20*time.Second, func() bool {
		switch n := len(b.asksAsProof(newest)); {
		case n == 1 && checksAfterFirst < 0:
			checksAfterFirst = b.laneChecks() // the first answer is in: it is no silent check
		case n == 3 && checksAfterThird < 0:
			checksAfterThird = b.laneChecks()
		}
		return b.detail(res.JobID, dead[0]).Reason == domain.EmailValidationReasonMSInvalidOnce
	})
	require.Equal(t, domain.EmailValidationReasonMSInvalidOnce, b.detail(res.JobID, dead[0]).Reason, "%s", b.log.text())
	b.requireOnce(res.JobID, dead[:5])
	proofs := b.asksAsProof(newest)
	require.Len(t, proofs, 3, "asked as proof three times: two catch-all answers and the good one")
	assert.GreaterOrEqual(t, proofs[1].at.Sub(proofs[0].at), time.Minute, "a minute between the askings")
	assert.GreaterOrEqual(t, proofs[2].at.Sub(proofs[1].at), time.Minute, "a minute between the askings")
	for _, a := range b.asksOfAddress(dead[5]) {
		assert.True(t, a.at.After(proofs[2].at), "the next person was not asked before the proof was done")
	}
	assert.Equal(t, checksAfterFirst, checksAfterThird, "no silent check was counted for the answers that said nothing")
	assert.Equal(t, 0, b.mailStops(), "%s", b.log.text())
	assert.False(t, b.laneGate().Mail.Stopped)
	assert.Zero(t, b.laneGate().MailProofCatchAll, "a good answer starts the count over")
	assert.Zero(t, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)
}

func (b *evBed) asksOfAddress(email string) []evAsk {
	return b.asked(func(a evAsk) bool { return a.email == email })
}

// Three times catch-all: the third counts as it did before the rule (one silent check, the round's proof is done), nobody is confirmed, and the very next
// refusal is the sixth in a row and stops the lane.
func TestMailProofCatchAll_AfterTheThirdTheRoundGoesOnAsBefore(t *testing.T) {
	b, people, _ := proofBed(t, 20)
	newest := people[19]
	b.answerBy(newest, "mmrisky")
	dead := refusedFile(1, 8)
	res := b.upload("dead", dead...)
	b.runRestarting(res.JobID, 600, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationMailStopRefusals, gate.Mail.StopReason)
	proofs := b.asksAsProof(newest)
	require.Len(t, proofs, 3, "asked as proof three times: not a fourth")
	assert.GreaterOrEqual(t, proofs[1].at.Sub(proofs[0].at), time.Minute)
	assert.GreaterOrEqual(t, proofs[2].at.Sub(proofs[1].at), time.Minute)
	assert.Zero(t, gate.MailProofCatchAll, "the third one ended it")
	for _, email := range dead[:5] {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, "confirmed by nobody: %s", email)
	}
	assert.Zero(t, b.job(res.JobID).Rejected)
	assert.Equal(t, 1, b.mailStops(), "%s", b.log.text())
}

// A first refusal that waits for the next one's answer (MailProofPending) is as it was: a catch-all answer then is one silent check each time and the
// mailbox is asked at every turn, with no minute between.
func TestMailProofCatchAll_WhileAFirstRefusalIsPendingItIsAsBefore(t *testing.T) {
	b, people, _ := proofBed(t, 20)
	newest, next := people[19], people[18]
	b.answerBy(newest, "mmrefused")
	b.answerBy(next, "mmrisky")
	res := b.upload("dead", refusedFile(1, 8)...)
	var checks []int // the lane's checks after each asking of the second mailbox
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool {
		for n := len(b.asksAsProof(next)); len(checks) < n; {
			checks = append(checks, b.laneChecks())
		}
		return len(checks) >= 3
	})
	proofs := b.asksAsProof(next)
	require.GreaterOrEqual(t, len(proofs), 3, "%s", b.log.text())
	assert.Less(t, proofs[1].at.Sub(proofs[0].at), time.Minute, "no minute is waited while the first refusal is pending")
	assert.Equal(t, checks[0]+1, checks[1], "each answer of it is one silent check, as before")
	assert.Equal(t, checks[1]+1, checks[2], "each answer of it is one silent check, as before")
	assert.Zero(t, b.laneGate().MailProofCatchAll, "and nothing is counted as owed")
}

// A plain "safe" of a proving mailbox at outlook.com is read as the same kind of answer (C9): owed again, and the special answer at the third asking is
// the good one.
func TestMailProofCatchAll_APlainSafeAtOutlookIsOwedAgainToo(t *testing.T) {
	b := mailInvalidBed(t)
	proof := "mmspecial1@outlook.com"
	first := b.upload("proof", proof)
	b.untilFinished(first.JobID, 100)
	require.Equal(t, domain.EmailValidationResultSafe, b.detail(first.JobID, proof).Result, "%s", b.log.text())
	b.answerBy(proof, "mmsafe", "mmsafe", "mmspecial")
	dead := refusedFile(1, 8)
	res := b.upload("dead", dead...)
	b.runRestarting(res.JobID, 600, 20*time.Second, func() bool {
		return b.detail(res.JobID, dead[0]).Reason == domain.EmailValidationReasonMSInvalidOnce
	})
	b.requireOnce(res.JobID, dead[:5])
	proofs := b.asksAsProof(proof)
	require.Len(t, proofs, 3, "%s", b.log.text())
	assert.GreaterOrEqual(t, proofs[2].at.Sub(proofs[1].at), time.Minute)
	assert.Equal(t, 0, b.mailStops(), "%s", b.log.text())
	for _, a := range b.asksOfAddress(dead[5]) {
		assert.True(t, a.at.After(proofs[2].at), "nobody else was asked while the proof was owed")
	}
}

// B1: while the proof waits its minute after a catch-all answer the mail lane is not ready, as while it rests, and port 25 goes on with the other
// classes: Gmail people are asked during that minute (and nobody of the mail lane is). Before, mailProof answered "this turn goes to nobody" and the turns
// went on choosing the mail lane (nobody of it had started, so it was the idle one): everybody else stood still for up to two minutes.
func TestMailProofCatchAll_TheOtherClassesGoOnDuringTheMinute(t *testing.T) {
	b, people, _ := proofBed(t, 20)
	newest := people[19]
	b.answerBy(newest, "mmrisky", "mmrisky", "mmsafe")
	dead := refusedFile(1, 8)
	gmail := mailFile("safe", "gmail.com", 1, 30)
	res := b.upload("dead and gmail", append(append([]string{}, dead...), gmail...)...)
	b.runRestarting(res.JobID, 600, 10*time.Second, func() bool { return len(b.asksAsProof(newest)) >= 1 })
	require.Len(t, b.asksAsProof(newest), 1, "the proof was asked and said catch-all: %s", b.log.text())
	// The mail lane is the idle class (it started nothing for five minutes) and Gmail started one two minutes ago: the turns go to the mail lane first.
	b.exec(`DELETE FROM email_validation_pace_starts WHERE provider_group = $1`, domain.EmailValidationPaceMicrosoftMail)
	b.exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group) VALUES ($1, 'port25', 'gmail')`, b.clock.Now().Add(-2*time.Minute))
	from := b.clock.Now()
	b.runRestarting(res.JobID, 2, 20*time.Second, nil) // inside the minute
	require.Len(t, b.asksAsProof(newest), 1, "the proof waits its minute")
	var gmailAsks, mailAsks int
	for _, a := range b.asked(func(a evAsk) bool { return a.kind == "" && !a.at.Before(from) }) {
		switch classOf(a.email) {
		case "gmail":
			gmailAsks++
		case "microsoft_mail":
			mailAsks++
		}
	}
	assert.GreaterOrEqual(t, gmailAsks, 1, "Gmail people are asked while the proof waits its minute\n%s", b.log.text())
	assert.Zero(t, mailAsks, "and nobody of the mail lane")
}

// B7: at the end of an import (nobody of the mail lane is due, the proof is asked for the people who wait) the proof comes back "risky, catch-all" and is
// owed again. A new person who comes after it is not asked before it, though the refusals in a row are far below the threshold of a stop.
func TestMailProofCatchAll_AtTheEndOfAnImportTheOwedProofComesBeforeANewPerson(t *testing.T) {
	b := mailInvalidBed(t)
	good := mailFile("mmsafe", "hotmail.com", 1, 20)
	first := b.upload("good", good...)
	b.runRestarting(first.JobID, 600, 20*time.Second, func() bool { return b.job(first.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State, "%s", b.log.text())
	newest := good[19]
	b.answerBy(newest, "mmrisky", "mmrisky", "mmsafe")
	dead := refusedFile(1, 3)
	res := b.upload("dead", dead...)
	b.runRestarting(res.JobID, 200, 20*time.Second, func() bool { return len(b.asksAsProof(newest)) >= 1 })
	require.Len(t, b.asksAsProof(newest), 1, "the proof was asked at the end of the import: %s", b.log.text())
	require.Equal(t, 3, b.laneGate().MailInvalidStreak, "three refusals wait: far below the threshold of a stop")

	fresh := "mmsafe99@hotmail.com"
	b.upload("fresh", fresh)
	b.runRestarting(res.JobID, 200, 20*time.Second, func() bool { return b.probe.askedFor(fresh) >= 1 })
	require.GreaterOrEqual(t, b.probe.askedFor(fresh), 1, "%s", b.log.text())
	freshAt := b.asksOfAddress(fresh)[0].at
	before := 0
	for _, a := range b.asksAsProof(newest) {
		if a.at.Before(freshAt) {
			before++
		}
	}
	assert.Equal(t, domain.EmailValidationMailProofCatchAllTries, before, "the proof was done (asked three times in all) before the new person was asked")
}
