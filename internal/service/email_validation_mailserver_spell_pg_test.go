package service_test

// A stop that proves a spell of refusals takes back the first confirmations made during it. Microsoft refuses most checks for some
// hours; one "safe" in between confirms up to five real people (they become second checks that remember a first refusal,
// ms_invalid_once); then the lane stops for refusals in a row. After the rest the same pattern could reject them, so every note whose
// second check is not due yet at the stop (confirmed less than ask_again_hours ago) is taken back: the row stays a second check, behind the rest
// like the others, with its tries, and a refusal it gets then is the first again. Real PostgreSQL, the real worker, a local checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// requireNoteGone: each is still a second check with its tries and its place (state retry, the lane's), with no note, due behind the rest.
func (b *evBed) requireNoteGone(jobID string, emails []string, tries int, rest time.Time, what string) {
	b.t.Helper()
	for _, email := range emails {
		d := b.detail(jobID, email)
		assert.Equal(b.t, domain.EmailValidationRowRetry, d.State, "%s: still a second check: %s", what, email)
		assert.Empty(b.t, d.Reason, "%s: the note is taken back: %s", what, email)
		assert.Equal(b.t, tries, d.Attempts, "%s: the tries are kept, the note never was one: %s", what, email)
		assert.Equal(b.t, domain.EmailValidationLaneMicrosoftMail, d.Lane, "%s: %s", what, email)
		require.NotNil(b.t, d.RetryAt, "%s: %s", what, email)
		assert.False(b.t, d.RetryAt.Before(rest.Add(domain.EmailValidationLaneRetryAfterRest)), "%s: behind the rest like the others: %s", what, email)
	}
	assert.Equal(b.t, len(emails), b.job(jobID).Retry, what)
	assert.Zero(b.t, b.job(jobID).Rejected, what)
	b.countersAddUp(jobID)
}

// afterTheRestOneMoreRefusalRejectsNobodyAndTwoDo: the rest is over and the people are asked again. One more refusal (and its
// confirmation) is the first again: a second check that remembers it, nobody rejected. The second refusal, confirmed, rejects.
func (b *evBed) afterTheRestOneMoreRefusalRejectsNobodyAndTwoDo(jobID string, emails []string, rest time.Time, asksBefore int) {
	b.t.Helper()
	b.cancelOthers(jobID)
	b.clock.t = rest.Add(time.Minute)
	b.runRestarting(jobID, 1, 0, nil)
	require.False(b.t, b.laneGate().Mail.Stopped, "the lane went on by itself")
	b.clock.Advance(3 * time.Hour) // the second checks are due two hours after it
	b.runRestarting(jobID, 200, 20*time.Second, func() bool {
		for _, email := range emails {
			if b.detail(jobID, email).Reason != domain.EmailValidationReasonMSInvalidWaiting {
				return false
			}
		}
		return true
	})
	for _, email := range emails {
		d := b.detail(jobID, email)
		require.Equal(b.t, domain.EmailValidationReasonMSInvalidWaiting, d.Reason, "a refusal it gets now is the first again: %s\n%s", email, b.log.text())
		assert.Equal(b.t, domain.EmailValidationRowWaiting, d.State, email)
	}
	n, err := b.repo.ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(b.t, err)
	require.Equal(b.t, len(emails), n)
	for _, email := range emails {
		b.untilOnce(jobID, []string{email}, 10, 20*time.Second)
	}
	assert.Zero(b.t, b.job(jobID).Rejected, "nobody rejected after one more refusal")
	b.secondRefusalThenReject(jobID, emails, asksBefore+2)
	assert.Equal(b.t, len(emails), b.job(jobID).Rejected, "rejected after two")
}

// The stops that prove a spell, each through the real worker: six refusals in a row, a refusal text, and the mailbox that passed before
// refused as proof (nothing else to ask). The two people confirmed once a moment before are second checks that lose their note; their
// tries are kept (one is made one before); and after the rest one more refusal rejects nobody and two do.
func TestMailSpell_AStopThatProvesASpellTakesBackTheYoungNotes(t *testing.T) {
	spells := map[string]func(b *evBed, jobID string) time.Time{
		"six refusals in a row": func(b *evBed, jobID string) time.Time {
			b.upload("six", refusedFile(11, 6)...)
			b.run(400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
			require.True(b.t, b.laneGate().Mail.Stopped, "%s", b.log.text())
			require.Equal(b.t, domain.EmailValidationMailStopRefusals, b.laneGate().Mail.StopReason)
			return *b.laneGate().Mail.RestUntil
		},
		"a stop by a refusal text": func(b *evBed, jobID string) time.Time {
			b.say("transient: 550 5.7.1 Service unavailable, client host blocked")
			b.upload("blocked", "mmerr1@hotmail.com")
			b.untilMailStopped()
			require.Equal(b.t, domain.EmailValidationMailStopRefused, b.laneGate().Mail.StopReason)
			return *b.laneGate().Mail.RestUntil
		},
		"the mailbox that passed before refused as proof": func(b *evBed, jobID string) time.Time {
			// One mailbox passed, and it is refused when it is asked as proof (the sixth refusal in a row is not waited for).
			good := "mmsafe1@hotmail.com"
			passed := b.upload("good", good)
			b.runRestarting(passed.JobID, 100, 20*time.Second, func() bool { return b.rowState(passed.JobID, good).State == domain.EmailValidationRowPassed })
			require.Equal(b.t, domain.EmailValidationRowPassed, b.rowState(passed.JobID, good).State, "%s", b.log.text())
			b.answerBy(good, "mmrefused")
			b.upload("proof", refusedFile(11, 8)...)
			b.run(400, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
			require.True(b.t, b.laneGate().Mail.Stopped, "%s", b.log.text())
			require.Equal(b.t, domain.EmailValidationMailStopRefusals, b.laneGate().Mail.StopReason)
			require.Equal(b.t, 2, b.probe.askedFor(good), "asked again as proof, and refused")
			return *b.laneGate().Mail.RestUntil
		},
	}
	for name, spell := range spells {
		t.Run(name, func(t *testing.T) {
			b, jobID, dead := onceBed(t)
			b.requireStillOnce(jobID, dead, "before")
			rest := spell(b, jobID)
			b.requireNoteGone(jobID, dead, 0, rest, name)
			b.afterTheRestOneMoreRefusalRejectsNobodyAndTwoDo(jobID, dead, rest, 1)
		})
	}
}

// A person whose note is taken back keeps her tries: the note never was one.
func TestMailSpell_ThePersonWhoseNoteIsTakenBackKeepsHerTries(t *testing.T) {
	b, jobID, dead := onceBed(t)
	b.exec(`UPDATE email_validation_rows SET attempts = 1 WHERE job_id = $1`, jobID)
	stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefusalsText(6), b.mailSettings().MailRestsOf())
	require.NoError(t, err)
	require.True(t, stop.Stopped)
	b.requireNoteGone(jobID, dead, 1, stop.RestUntil, "tries")
}

// A note that was due already when the stop came is from before the spell and stays: the same stops, through the repository, at a moment
// when the second check is due (the worker would have asked it).
func TestMailSpell_ANoteThatWasDueAlreadyStays(t *testing.T) {
	for name, why := range map[string]string{
		"six refusals in a row":    domain.EmailValidationMailStopRefusalsText(6),
		"a stop by a refusal text": domain.EmailValidationMailStopRefused,
	} {
		t.Run(name, func(t *testing.T) {
			b, jobID, dead := onceBed(t)
			b.clock.t = b.clock.Now().Add(13 * time.Hour) // due since an hour
			stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), why, b.mailSettings().MailRestsOf())
			require.NoError(t, err)
			require.True(t, stop.Stopped)
			b.requireStillOnce(jobID, dead, name+": from before the spell")
			b.secondRefusalThenReject(jobID, dead, 2)
		})
	}
}

// A note not due yet stays through the stops that are no sign of a spell of refusals: silence, the made-up control at hotmail.com (taken
// three times in a row), a pause, a start by hand and the end of a rest. The first three are the worker's, the last two the lane's.
func TestMailSpell_TheOtherStopsKeepTheYoungNotes(t *testing.T) {
	events := map[string]func(b *evBed, jobID string){
		"a stop by silence": func(b *evBed, jobID string) {
			b.upload("silent", msSilent(1, 6)...)
			b.untilMailStopped()
			require.Empty(b.t, b.laneGate().Mail.StopReason)
		},
		"a stop by the control at hotmail.com": func(b *evBed, jobID string) {
			b.exec(`UPDATE email_validation_state SET mail_hotmail_control_check_id = NULL`) // stale: asked again before a safe is believed
			b.setMadeUpHotmail("safe")
			b.upload("accepts", "mmsafe1@hotmail.com")
			b.untilMailStopped()
			require.Equal(b.t, domain.EmailValidationMailStopHotmailAccepts, b.laneGate().Mail.StopReason)
		},
		"a pause": func(b *evBed, jobID string) {
			other := b.upload("other", "mmrefused9@hotmail.com")
			b.runRestarting(other.JobID, 100, 20*time.Second, func() bool { return b.laneGate().MailInvalidStreak == 1 })
			b.pauseMicrosoft(true)
			b.runRestarting(jobID, 3, 20*time.Second, nil)
			b.pauseMicrosoft(false)
		},
		"a start by hand": func(b *evBed, jobID string) {
			_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopHotmailAccepts, b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
			b.clock.Advance(time.Minute)
			require.NoError(b.t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers us again", "", 0))
		},
		"the end of a rest": func(b *evBed, jobID string) {
			stop, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopHotmailAccepts, b.mailSettings().MailRestsOf())
			require.NoError(b.t, err)
			b.clock.t = stop.RestUntil.Add(time.Minute)
			b.runRestarting(jobID, 2, 0, nil)
			require.False(b.t, b.laneGate().Mail.Stopped)
		},
	}
	for name, event := range events {
		t.Run(name, func(t *testing.T) {
			b, jobID, dead := onceBed(t)
			event(b, jobID)
			b.cancelOthers(jobID)
			b.requireStillOnce(jobID, dead, name)
		})
	}
}
