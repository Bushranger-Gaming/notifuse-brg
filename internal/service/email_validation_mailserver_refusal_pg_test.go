package service_test

// A refusal that does carry a text. An unknown whose error text holds 5.7., blocked, S3140, S3150, RP-00 or rate
// limit (whatever the case, and not inside the special answer) is not about the mailbox: the row keeps its tries
// and its place, nobody is rejected, no try is used, and the mail-server lane rests at once by the same rests.

import (
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// say makes Microsoft's mail server answer an address named mmerr* with this text in its temporary error.
func (b *evBed) say(text string) {
	b.probe.mu.Lock()
	b.probe.mailError = func(string) string { return text }
	b.probe.mu.Unlock()
}

func TestMailRefusal_EachMarkerRestsTheLaneAtOnceAndRejectsNobody(t *testing.T) {
	for name, text := range map[string]string{
		"5.7.":         "transient: 550 5.7.1 Service unavailable, client host [203.0.113.7] blocked",
		"5.7. alone":   "550 5.7.606 Access denied, banned sending IP",
		"blocked":      "transient: 4.7.0 the sending server is blocked until further notice",
		"BLOCKED":      "TRANSIENT: 4.7.0 THE SENDING SERVER IS BLOCKED",
		"S3140":        "transient: 4.7.0 Temporary server error S3140",
		"S3150":        "transient: 4.7.0 Temporary server error S3150",
		"RP-001":       "transient: 4.7.0 Unfortunately, messages from your IP weren't sent. RP-001",
		"rate limit":   "transient: 4.7.0 too many connections, rate limit reached",
		"Rate Limited": "transient: 4.7.0 Rate Limit",
	} {
		t.Run(name, func(t *testing.T) {
			b := mailRestBed(t)
			b.say(text)
			refused, fine, gmail := "mmerr1@hotmail.com", mailFile("mmsafe", "hotmail.com", 1, 3), mailFile("safe", "gmail.com", 1, 4)
			res := b.upload("refusal", append(append([]string{refused}, fine...), gmail...)...)
			b.untilMailStopped()
			gate := b.laneGate()
			assert.Equal(t, 1, b.probe.askedFor(refused))
			assert.Equal(t, 1, mailAsks(b), "it rests at once: not one more check of the lane")
			assert.Equal(t, domain.EmailValidationMailStopRefused, gate.Mail.StopReason)
			assert.Equal(t, 12, gate.Mail.RestHours)
			assert.Zero(t, gate.Mail.StoppedOf, "no count of checks without an answer")
			assert.Empty(t, gate.Mail.StoppedWindow)
			require.NotNil(t, gate.Mail.RestUntil)
			assert.Equal(t, gate.Mail.StoppedAt.Add(12*time.Hour).Unix(), gate.Mail.RestUntil.Unix())
			assert.False(t, gate.WebStopped)
			assert.Zero(t, gate.Mail.AOf, "the check is recorded in no window")

			// The row keeps its place and its tries; nobody is rejected or decided.
			d := b.detail(res.JobID, refused)
			assert.Equal(t, domain.EmailValidationRowWaiting, d.State)
			assert.Zero(t, d.Attempts, "no try is used")
			assert.Empty(t, d.Reason)
			for _, email := range fine {
				assert.Equal(t, domain.EmailValidationRowWaiting, b.detail(res.JobID, email).State, email)
			}
			assert.Zero(t, b.job(res.JobID).Rejected)
			assert.Zero(t, b.job(res.JobID).NotChecked)
			b.countersAddUp(res.JobID)

			// Gmail goes on; the log holds no address and none of Microsoft's words; the status says why.
			b.run(200, 31*time.Second, func() bool { return b.rowState(res.JobID, gmail[3]).State == domain.EmailValidationRowPassed })
			assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, gmail[3]).State)
			assert.Equal(t, 1, mailAsks(b))
			logText := b.log.text()
			assert.Contains(t, logText, "refused a check")
			assert.NotContains(t, logText, "mmerr1")
			assert.NotContains(t, strings.ToLower(logText), "203.0.113.7")
			status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
			require.NoError(t, err)
			require.NotNil(t, status.Validator.MicrosoftMailLane)
			assert.Equal(t, domain.EmailValidationMailStopRefused, status.Validator.MicrosoftMailLane.Text)
			assert.Equal(t, domain.EmailValidationWaitingMicrosoftStopped, status.Job.WaitingReason)

			// After the rest the same person is asked first again, and a second refusal rests twice as long.
			b.clock.t = *gate.Mail.RestUntil
			b.run(20, 31*time.Second, func() bool { return b.laneGate().Mail.Stopped })
			gate = b.laneGate()
			require.True(t, gate.Mail.Stopped, "%s", b.log.text())
			assert.Equal(t, 2, b.probe.askedFor(refused), "its place is kept")
			assert.Equal(t, 24, gate.Mail.RestHours)
			assert.Zero(t, b.detail(res.JobID, refused).Attempts)
			assert.Zero(t, b.job(res.JobID).Rejected)
			b.countersAddUp(res.JobID)
		})
	}
}

// A second check keeps its tries too, and goes behind the rest.
func TestMailRefusal_ASecondCheckKeepsItsTries(t *testing.T) {
	b := mailRestBed(t)
	b.say("transient: 550 5.7.1 blocked")
	res := b.upload("second", "mmerr1@hotmail.com")
	b.mailSettings().DailyCap = 1 // staged, sent on to the lane, not asked yet
	b.exec(`INSERT INTO email_validation_state (id, day, probes_today) VALUES (1, $1, 5) ON CONFLICT (id) DO UPDATE SET day = $1, probes_today = 5`, b.clock.Now().Format("2006-01-02"))
	b.run(3, time.Second, nil)
	b.mailSettings().DailyCap = 0
	b.exec(`UPDATE email_validation_rows SET state = 'retry', attempts = 1, retry_at = $2 WHERE job_id = $1`, res.JobID, b.clock.Now())
	b.exec(`UPDATE email_validation_jobs SET n_waiting = 0, n_retry = 1 WHERE id = $1`, res.JobID)
	b.untilMailStopped()
	rest := *b.laneGate().Mail.RestUntil
	d := b.detail(res.JobID, "mmerr1@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowRetry, d.State)
	assert.Equal(t, 1, d.Attempts, "no try is used")
	assert.Equal(t, 1, b.probe.askedFor("mmerr1@hotmail.com"))
	assert.Zero(t, b.job(res.JobID).Rejected)
	b.countersAddUp(res.JobID)
	b.clock.t = rest
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	d = b.detail(res.JobID, "mmerr1@hotmail.com")
	require.NotNil(t, d.RetryAt)
	assert.Equal(t, rest.Add(domain.EmailValidationLaneRetryAfterRest).Unix(), d.RetryAt.Unix(), "behind the rest, like every second check")
}

// Another 4.5.3 text, or another temporary error, is an unknown like any other: asked once more, then the group's
// policy; it stops nothing by itself and is not read as a refusal.
func TestMailRefusal_AnotherTemporaryErrorIsAnUnknownLikeAnyOther(t *testing.T) {
	for name, text := range map[string]string{
		"another 4.5.3 text":              "transient: 4.5.3 Too many recipients",
		"4.7.0 try again":                 "transient: 4.7.0 try again later",
		"4.4.1 timed out":                 "transient: 4.4.1 connection timed out",
		"the special words but not 4.5.3": "transient: 4.7.0 Recipients belong to multiple regions",
	} {
		t.Run(name, func(t *testing.T) {
			b := mailRestBed(t)
			b.say(text)
			res := b.upload("unknown", "mmerr1@hotmail.com", "mmsafe1@hotmail.com")
			b.run(60, 31*time.Second, func() bool {
				return b.rowState(res.JobID, "mmerr1@hotmail.com").State == domain.EmailValidationRowRetry &&
					b.rowState(res.JobID, "mmsafe1@hotmail.com").State == domain.EmailValidationRowPassed
			})
			d := b.detail(res.JobID, "mmerr1@hotmail.com")
			assert.Equal(t, domain.EmailValidationRowRetry, d.State, "asked once more later: %s", b.log.text())
			assert.Equal(t, 1, d.Attempts, "the try is used, as for any unknown")
			gate := b.laneGate()
			assert.False(t, gate.Mail.Stopped, "not a refusal")
			assert.Empty(t, gate.Mail.StopReason)
			assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, "mmsafe1@hotmail.com").State)
			assert.NotContains(t, b.log.text(), "refused a check")
		})
	}
}

// The words of a refusal inside the special answer do not make it one: the text has the special answer's shape (4.5.3
// and the words of the setting), so it is the special answer's, here an unknown like any other (the switch is off).
func TestMailRefusal_WordsInsideTheSpecialAnswerAreNoRefusal(t *testing.T) {
	b := mailRestBed(t)
	b.say("transient: 4.5.3 Recipients belong to multiple regions ATTR38 [blocked.example.test rate limit 5.7.1]")
	res := b.upload("inside", "mmerr1@hotmail.com")
	b.run(60, 31*time.Second, func() bool {
		return b.rowState(res.JobID, "mmerr1@hotmail.com").State == domain.EmailValidationRowRetry
	})
	assert.Equal(t, domain.EmailValidationRowRetry, b.rowState(res.JobID, "mmerr1@hotmail.com").State, "%s", b.log.text())
	assert.False(t, b.laneGate().Mail.Stopped)
}
