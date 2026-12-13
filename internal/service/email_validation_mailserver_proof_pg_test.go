package service_test

// A proving mailbox that died is not a Microsoft that refuses us. When the mailbox that passed before is refused as proof, the next newest
// one that passed (another address) is asked before the lane stops; the first refused one is remembered on the gate's row (until a proof is
// good or the lane stops) and is not asked again as proof for 30 days if another exists. A second refusal, or no second mailbox: the stop. But a
// good mailbox that is refused may be the first sign of a spell, so when the first is refused and the second is safe the lane goes on and the
// people who wait are NOT confirmed by that: they are released as at a stop, and the notes younger than ask_again_hours are taken back.
// Real PostgreSQL, the real worker with a restart before every pass, a local checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// proofBed: good people at hotmail.com have passed (the newest is the last), and two more were confirmed once a moment ago (young notes).
func proofBed(t *testing.T, good int) (*evBed, []string, []string) {
	t.Helper()
	b := mailInvalidBed(t)
	people := mailFile("mmsafe", "hotmail.com", 1, good)
	first := b.upload("good", people...)
	b.runRestarting(first.JobID, 600, 20*time.Second, func() bool { return b.job(first.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State, "%s", b.log.text())
	require.Equal(t, good, b.job(first.JobID).PassedSafe)
	noted := refusedFile(21, 2)
	res := b.upload("noted", noted...)
	b.runRestarting(res.JobID, 100, 20*time.Second, func() bool { return b.laneGate().MailInvalidStreak == 2 })
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	require.Equal(t, 2, n)
	b.untilOnce(res.JobID, noted, 10, 20*time.Second)
	return b, people, noted
}

func (b *evBed) proofGate() domain.EmailValidationGate { return b.laneGate() }

// The newest one dead, the next one safe: no stop, nobody confirmed by it (the five who wait are ordinary waiting rows again, and the young
// notes are taken back), the refused one is remembered and never asked again as proof; the next proof (by the second one) confirms.
func TestMailProof_TheNewestOneDeadTheNextOneSafe(t *testing.T) {
	b, people, noted := proofBed(t, 20)
	newest, next := people[19], people[18]
	b.answerBy(newest, "mmrefused")
	dead := refusedFile(1, 8)
	res := b.upload("dead", dead...)
	notedJob := b.rowJob(noted[0])

	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.proofGate().MailProofRefused != "" })
	gate := b.proofGate()
	require.Equal(t, newest, gate.MailProofRefused, "%s", b.log.text())
	require.NotNil(t, gate.MailProofRefusedAt)
	assert.False(t, gate.MailProofPending, "the proof was good: nothing is pending")
	assert.False(t, gate.Mail.Stopped, "no stop: a mailbox that died is no Microsoft that refuses us\n%s", b.log.text())
	assert.Equal(t, 2, b.probe.askedFor(newest), "asked as proof, and refused")
	assert.Equal(t, 2, b.probe.askedFor(next), "the next newest asked as proof, and safe")
	assert.Zero(t, gate.MailInvalidStreak, "nobody who waited counts any more")
	for _, email := range dead[:5] {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, "not confirmed by that answer: %s", email)
		assert.Empty(t, d.Reason, "an ordinary waiting row again: %s", email)
		assert.Nil(t, d.RetryAt, email)
		assert.Zero(t, d.Attempts, "tries and place kept: %s", email)
	}
	for _, email := range noted {
		d := b.detail(notedJob, email)
		assert.Equal(t, domain.EmailValidationRowRetry, d.State, "still a second check: %s", email)
		assert.Empty(t, d.Reason, "its young note is taken back: %s", email)
	}
	assert.Zero(t, b.job(res.JobID).Rejected)
	assert.Equal(t, 0, b.mailStops(), "%s", b.log.text())
	assert.Contains(t, b.log.text(), "nobody who waits is confirmed by that answer")
	b.countersAddUp(res.JobID)

	// They are asked again as ordinary people; the next proof is a normal one, by the second mailbox, which confirms them.
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool {
		for _, email := range dead[:5] {
			if b.detail(res.JobID, email).Reason != domain.EmailValidationReasonMSInvalidOnce {
				return false
			}
		}
		return true
	})
	for _, email := range dead[:5] {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, d.Reason, "confirmed by the next proof, once: %s\n%s", email, b.log.text())
		assert.Equal(t, domain.EmailValidationRowRetry, d.State, email)
	}
	assert.Equal(t, 2, b.probe.askedFor(newest), "the refused one is not asked again as proof")
	assert.GreaterOrEqual(t, b.probe.askedFor(next), 3, "the next proof is the second mailbox's")
	assert.False(t, b.laneGate().Mail.Stopped)
	assert.Zero(t, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)

	// The import ends: everybody who is dead is rejected after the second refusal, and the lane never stopped.
	b.untilJobFinished(res.JobID)
	assert.Equal(t, 8, b.job(res.JobID).Rejected)
	assert.Equal(t, 0, b.mailStops(), "%s", b.log.text())
	assert.Equal(t, 2, b.probe.askedFor(newest), "the dead mailbox was never asked as proof again")
}

// Both refused: the stop, as now; the people who wait are a spell's, the young notes are taken back, and nothing is confirmed.
func TestMailProof_BothRefusedStopTheLane(t *testing.T) {
	b, people, noted := proofBed(t, 20)
	newest, next := people[19], people[18]
	b.answerBy(newest, "mmrefused")
	b.answerBy(next, "mmrefused")
	dead := refusedFile(1, 8)
	res := b.upload("dead", dead...)
	notedJob := b.rowJob(noted[0])

	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationMailStopRefusals, gate.Mail.StopReason)
	assert.Equal(t, 2, b.probe.askedFor(newest))
	assert.Equal(t, 2, b.probe.askedFor(next))
	assert.False(t, gate.MailProofPending, "the stop ends it")
	assert.Equal(t, newest, gate.MailProofRefused)
	assert.Equal(t, 1, b.mailStops(), "%s", b.log.text())
	for _, email := range dead[:5] {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, "not confirmed: %s", email)
	}
	b.requireNoteGone(notedJob, noted, 0, *gate.Mail.RestUntil, "both refused")
	assert.Zero(t, b.job(res.JobID).Rejected)
}

// Only one mailbox passed before: refused, nobody else to ask, the stop as now.
func TestMailProof_OnlyOneExistsTheStop(t *testing.T) {
	b, people, _ := proofBed(t, 1)
	b.answerBy(people[0], "mmrefused")
	res := b.upload("dead", refusedFile(1, 8)...)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	gate := b.laneGate()
	require.True(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Equal(t, domain.EmailValidationMailStopRefusals, gate.Mail.StopReason)
	assert.Equal(t, 2, b.probe.askedFor(people[0]))
	assert.False(t, gate.MailProofPending)
	assert.Zero(t, b.job(res.JobID).Rejected)
}

// The first is refused and the second cannot be answered at that moment (a timeout): the first refusal waits on the gate's row, a restart of the
// worker changes nothing, and the next pass asks the second at once, whoever waits; it is safe and confirms nobody.
func TestMailProof_TheFirstRefusalWaitsOnTheGateForTheSecondsAnswer(t *testing.T) {
	b, people, _ := proofBed(t, 20)
	newest, next := people[19], people[18]
	b.answerBy(newest, "mmrefused")
	b.answerBy(next, "msnoanswer", "")
	dead := refusedFile(1, 8)
	res := b.upload("dead", dead...)

	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.proofGate().MailProofPending })
	gate := b.proofGate()
	require.True(t, gate.MailProofPending, "%s", b.log.text())
	assert.Equal(t, newest, gate.MailProofRefused)
	assert.Equal(t, 2, b.probe.askedFor(newest))
	assert.False(t, gate.Mail.Stopped)
	for _, email := range dead[:5] {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, "still waiting, confirmed by nobody: %s", email)
	}
	b.restart()

	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return !b.proofGate().MailProofPending })
	gate = b.proofGate()
	require.False(t, gate.MailProofPending, "%s", b.log.text())
	assert.False(t, gate.Mail.Stopped, "%s", b.log.text())
	assert.Equal(t, 2, b.probe.askedFor(newest), "never asked again")
	for _, email := range dead[:5] {
		d := b.detail(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowWaiting, d.State, email)
		assert.Empty(t, d.Reason, "released, not confirmed: %s", email)
	}
	assert.Zero(t, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)
}

// While the first refusal waits, a good answer of an ordinary person confirms nobody either: it may be the one "safe" in the middle of a spell.
func TestMailProof_WhileTheFirstRefusalWaitsAnOrdinarySafeConfirmsNobody(t *testing.T) {
	b, people, _ := proofBed(t, 20)
	b.answerBy(people[19], "mmrefused")
	b.answerBy(people[18], "msnoanswer", "msnoanswer", "msnoanswer", "msnoanswer", "msnoanswer")
	res := b.upload("dead", refusedFile(1, 8)...)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.proofGate().MailProofPending })
	require.True(t, b.proofGate().MailProofPending, "%s", b.log.text())
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	assert.Zero(t, n, "a good answer in between confirms nobody while the first refusal waits")
	for _, email := range refusedFile(1, 5) {
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, email)
	}
}

// A refused mailbox is not asked again as proof for 30 days if another exists; after 30 days it is, and a good answer confirms as ever.
func TestMailProof_TheRefusedOneIsNotAskedAgainFor30Days(t *testing.T) {
	b, people, _ := proofBed(t, 3)
	newest, next := people[2], people[1]
	b.answerBy(newest, "mmrefused", "mmrefused", "mmsafe")
	res := b.upload("first batch", refusedFile(1, 6)...)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.proofGate().MailProofRefused != "" })
	require.Equal(t, newest, b.proofGate().MailProofRefused, "%s", b.log.text())
	askedNewest, askedNext := b.probe.askedFor(newest), b.probe.askedFor(next)

	// 29 days later another spell of dead mailboxes comes: the proof is the second mailbox, never the refused one.
	b.clock.Advance(29 * 24 * time.Hour)
	b.runRestarting(res.JobID, 5, time.Second, nil)
	second := b.upload("second batch", refusedFile(31, 6)...)
	b.runRestarting(second.JobID, 600, 20*time.Second, func() bool { return b.probe.askedFor(next) > askedNext })
	assert.Greater(t, b.probe.askedFor(next), askedNext, "%s", b.log.text())
	assert.Equal(t, askedNewest, b.probe.askedFor(newest), "29 days: not asked again as proof")

	// 31 days after the refusal it is asked again, as the newest.
	b.clock.Advance(3 * 24 * time.Hour)
	third := b.upload("third batch", refusedFile(61, 6)...)
	b.runRestarting(third.JobID, 800, 20*time.Second, func() bool { return b.probe.askedFor(newest) > askedNewest })
	assert.Greater(t, b.probe.askedFor(newest), askedNewest, "after 30 days it is asked again\n%s", b.log.text())
	assert.False(t, b.laneGate().Mail.Stopped, "%s", b.log.text())
}

// "If another exists": the refused one is the only mailbox, refused five days ago: it is asked, since nobody else can be.
func TestMailProof_TheRefusedOneIsAskedWhenNoOtherExists(t *testing.T) {
	b, people, _ := proofBed(t, 1)
	b.exec(`UPDATE email_validation_state SET mail_proof_refused = $1, mail_proof_refused_at = $2`, people[0], b.clock.Now().Add(-5*24*time.Hour))
	before := b.probe.askedFor(people[0])
	res := b.upload("dead", refusedFile(1, 8)...)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.probe.askedFor(people[0]) > before })
	assert.Equal(t, before+1, b.probe.askedFor(people[0]), "asked as proof though it was refused five days ago: no other exists\n%s", b.log.text())
	assert.False(t, b.laneGate().Mail.Stopped, "%s", b.log.text())
}

// The reason a first refusal waits on the gate is kept apart from the lane's pause and its start by hand: both forget it.
func TestMailProof_APauseForgetsAFirstRefusalThatWaits(t *testing.T) {
	b, people, _ := proofBed(t, 20)
	b.answerBy(people[19], "mmrefused")
	b.answerBy(people[18], "msnoanswer", "msnoanswer", "msnoanswer", "msnoanswer", "msnoanswer")
	res := b.upload("dead", refusedFile(1, 8)...)
	b.runRestarting(res.JobID, 400, 20*time.Second, func() bool { return b.proofGate().MailProofPending })
	require.True(t, b.proofGate().MailProofPending)
	b.pauseMicrosoft(true)
	b.runRestarting(res.JobID, 3, 20*time.Second, nil)
	b.pauseMicrosoft(false)
	assert.False(t, b.proofGate().MailProofPending, "a pause forgets what the lane learned")
}

// rowJob is the job a row of that address is in.
func (b *evBed) rowJob(email string) string {
	b.t.Helper()
	var id string
	require.NoError(b.t, b.db.QueryRow(`SELECT job_id FROM email_validation_rows WHERE email = $1 ORDER BY id LIMIT 1`, email).Scan(&id))
	return id
}
