package service_test

// "Due" does not mean "at its limit": whether a mail-server person is due is asked without the lane's
// pace, so a lane that spent its minute still counts as having somebody due — it is only not given the
// turn, as every class at its own limit is not. While that is so the port-25 slot keeps its fair turns
// (nextTurn), it does not fall back to the file's order, and the confirmation that belongs to the end of
// an import does not run. Real PostgreSQL, the real worker, a local checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedStart writes a start of the pace table as if a check of the group had begun then (the starts are
// what the turns and the limits are counted from; lane 'port25' is the slot the mail-server way shares).
func (b *evBed) seedStart(at time.Time, group string) {
	b.t.Helper()
	b.exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group) VALUES ($1, 'port25', $2)`, at, group)
}

// The mail server at its limit (one start, its pace is one a minute) with people left, Gmail started a
// minute ago (not idle, not at its own limit) and Apple idle for over 5 minutes, Gmail first in the file:
// the slot goes to Apple, the idle class — not to Gmail by the file's order.
func TestMailTurns_WhileTheMailServerIsAtItsLimitTheSlotKeepsItsFairTurns(t *testing.T) {
	b := newEvBed(t, "UTC", evMailSettings(true, false, 1))
	file := []string{"safe1@gmail.com", "safe2@gmail.com", "safe1@icloud.com", "safe2@icloud.com", "mmsafe1@hotmail.com", "mmsafe2@hotmail.com"}
	b.upload("order", file...)
	now := b.clock.Now()
	b.seedStart(now.Add(-30*time.Second), domain.EmailValidationPaceMicrosoftMail) // the mail lane has spent its minute
	b.seedStart(now.Add(-70*time.Second), domain.EmailValidationGroupGmail)        // Gmail started a minute ago
	b.seedStart(now.Add(-6*time.Minute), domain.EmailValidationGroupApple)         // Apple has been idle for over 5 minutes

	from := len(b.asked(nil))
	b.run(1, time.Second, nil)
	var got []string
	for _, a := range b.asked(nil)[from:] {
		if a.email != domain.EmailValidationTestAddress && !controlAsks(a) {
			got = append(got, a.email)
		}
	}
	assert.Equal(t, []string{"safe1@icloud.com"}, got, "Apple, idle the longest, not Gmail by the file's order")
}

// The mail server at its limit with people left and somebody waiting for a confirmation: the end of an
// import has not come, so nothing of it runs — the mailbox that passed before is not asked, and the hour's
// mark of the confirm is not set. With nobody left it has: the mailbox is asked and its good answer decides
// the people who waited.
func TestMailTurns_WhilePeopleAreLeftTheEndOfTheImportDoesNotRun(t *testing.T) {
	t.Run("with a mailbox that passed before: it is asked only when nobody is left", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 1))
		require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
		file := []string{"mmsafe1@hotmail.com", "mmrefused1@hotmail.com", "mmrefused2@hotmail.com"}
		res := b.upload("confirm", file...)
		b.run(30, 20*time.Second, func() bool { return b.probe.askedFor(file[1]) >= 1 })
		require.Equal(t, 1, b.probe.askedFor(file[1]), "%s", b.log.text())

		// The rest of the minute the refusal was asked in: people are left (the second refusal), the lane is
		// at its limit, and somebody waits for a confirmation. Nobody is asked, the mailbox that passed
		// before included.
		from := len(b.asked(nil))
		b.run(2, 20*time.Second, nil)
		var asked []string
		for _, a := range b.asked(nil)[from:] {
			if a.email != domain.EmailValidationTestAddress && !controlAsks(a) {
				asked = append(asked, a.email)
			}
		}
		assert.Empty(t, asked, "the lane is at its limit with people left: nobody is asked")
		assert.Equal(t, 1, b.probe.askedFor(file[0]), "the mailbox that passed before is not asked")

		// With nobody left it is: its good answer confirms the people who waited.
		// Nobody is rejected on one refusal: the good answer confirms them once and each is a second check, rejected only after the
		// second round (a confirmation of the second refusal too).
		b.untilOnce(res.JobID, file[1:], 90, 20*time.Second)
		assert.Equal(t, 2, b.probe.askedFor(file[0]), "asked again once nobody is left")
		b.untilJobFinished(res.JobID)
		for _, email := range file[1:] {
			assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, email).State, email)
		}
	})
	t.Run("with no mailbox that passed before: the hour's mark is not set while people are left", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 1))
		require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
		file := refusedFile(1, 2)
		res := b.upload("no proven", file...)
		b.run(30, 20*time.Second, func() bool { return b.probe.askedFor(file[0]) >= 1 })
		require.Equal(t, 1, b.probe.askedFor(file[0]), "%s", b.log.text())

		// The mark says the confirm looked and found no mailbox to ask; it belongs to the end of the import,
		// and this is not it: a person is still left. The second refusal is asked in the next minute.
		b.run(2, 20*time.Second, nil)
		assert.Nil(t, b.laneGate().MailConfirmAskedAt, "the confirm of the end of an import did not run: people are left")
		b.run(30, 20*time.Second, func() bool { return b.probe.askedFor(file[1]) >= 1 })
		require.Equal(t, 1, b.probe.askedFor(file[1]), "%s", b.log.text())
		for _, email := range file {
			assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, b.detail(res.JobID, email).Reason, email)
		}
	})
}
