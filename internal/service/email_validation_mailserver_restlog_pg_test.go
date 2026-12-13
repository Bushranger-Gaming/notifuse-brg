package service_test

// The log of the mail-server lane's rests: one line when it begins a rest and one when it goes on by itself after it, each with the reason
// and no address, once each, also with a restart of the worker before every pass in between. Real PostgreSQL, the real worker.

import (
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// logLines are the lines of the log that hold the text.
func (b *evBed) logLines(text string) []string {
	var out []string
	for _, line := range strings.Split(b.log.text(), "\n") {
		if strings.Contains(line, text) {
			out = append(out, line)
		}
	}
	return out
}

func TestMailRestLog_OneLineWhenItBeginsAndOneWhenItGoesOnByItself(t *testing.T) {
	scenarios := map[string]struct {
		bed    func(t *testing.T) *evBed
		stop   func(b *evBed)
		reason string // what the line that goes on says: the status's words
		// beganWith is what the line that begins the rest says of it, when it is not those words.
		beganWith string
	}{
		"silence": {
			bed:    mailRestBed,
			stop:   func(b *evBed) { b.upload("silent", msSilent(1, 8)...) },
			reason: "6 of the last 6 checks of the Microsoft domains besides outlook.com got no answer",
		},
		"six refusals in a row": {
			bed:    mailInvalidBed,
			stop:   func(b *evBed) { b.upload("six", refusedFile(1, 8)...) },
			reason: domain.EmailValidationMailStopRefusals,
		},
		"a refusal text": {
			bed: mailRestBed,
			stop: func(b *evBed) {
				b.say("transient: 550 5.7.1 Service unavailable, client host blocked")
				b.upload("blocked", "mmerr1@hotmail.com")
			},
			reason:    domain.EmailValidationMailStopRefused,
			beganWith: "refused a check in words that are not about the mailbox",
		},
		"the made-up control at hotmail.com": {
			bed: hotmailBed,
			stop: func(b *evBed) {
				b.setMadeUpHotmail("safe")
				b.upload("accepts", "mmsafe1@hotmail.com")
			},
			reason: domain.EmailValidationMailStopHotmailAccepts,
		},
	}
	for name, sc := range scenarios {
		t.Run(name, func(t *testing.T) {
			eachWorker(t, func(t *testing.T, restart bool) {
				b := sc.bed(t)
				sc.stop(b)
				b.each(restart, b.rowJob(firstAddress(b)), 600, 31*time.Second, func() bool { return b.laneGate().Mail.Stopped })
				gate := b.laneGate()
				require.True(t, gate.Mail.Stopped, "%s", b.log.text())

				// The line that begins the rest: once, with the reason, how long, until when; no address.
				began := append(b.logLines("stopped the Microsoft mail-server lane"), b.logLines("stopped the Microsoft lane: ")...)
				require.Len(t, began, 1, "%s", b.log.text())
				assert.Contains(t, began[0], firstOf(sc.beganWith, sc.reason))
				assert.Contains(t, began[0], "rests 12 hours and goes on by itself at "+gate.Mail.RestUntil.UTC().Format(time.RFC3339))
				assert.NotContains(t, began[0], "@")
				assert.Empty(t, b.logLines("the rest of the Microsoft lane is over"), "not before the rest is over")

				// Passes while it rests, each by a new worker: still one line.
				b.passes(3)
				assert.Len(t, append(b.logLines("stopped the Microsoft mail-server lane"), b.logLines("stopped the Microsoft lane: ")...), 1)
				assert.Empty(t, b.logLines("the rest of the Microsoft lane is over"))

				// The rest is over: the lane goes on by itself, once, whatever the number of passes and workers; the line has the reason too.
				b.clock.t = gate.Mail.RestUntil.Add(time.Minute)
				b.passes(1)
				b.passes(4)
				over := b.logLines("the rest of the Microsoft lane is over")
				require.Len(t, over, 1, "%s", b.log.text())
				assert.Contains(t, over[0], sc.reason)
				assert.Contains(t, over[0], "lane=ms_mail")
				assert.Contains(t, over[0], "rest_hours=12")
				assert.NotContains(t, over[0], "@")
			})
		})
	}
}

// firstAddress is the address of the first row of the bed's only job: the job to look at.
func firstAddress(b *evBed) string {
	b.t.Helper()
	var email string
	if err := b.db.QueryRow(`SELECT email FROM email_validation_rows ORDER BY id LIMIT 1`).Scan(&email); err != nil {
		b.t.Fatal(err)
	}
	return email
}

func firstOf(first, second string) string {
	if first != "" {
		return first
	}
	return second
}
