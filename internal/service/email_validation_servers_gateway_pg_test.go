package service_test

// A proxy's 502, 503 and 504, and Cloudflare's 530. They are no answer about the address, and no proof the checker is down: the control inbox decides, as it
// did before several servers existed (and with one server still does): good, and the fault is the person's try (the retry policy ends him as no answer after
// his tries); not good, and the checker is the one at fault, nobody is charged. Real PostgreSQL, the real worker, a fake checker per server.

import (
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// One server: a 502 (and a 504) is the person's try once the control inbox has answered safe.
func TestServers_AProxysFaultWithOneServerIsThePersonsTryAfterAFreshSafeControl(t *testing.T) {
	for _, code := range []int{502, 504} {
		t.Run(fmt.Sprintf("%d", code), func(t *testing.T) {
			b := newMultiBed(t, 1, defaultEvSettings())
			b.controlsGood()
			person := "person1@gmail.com"
			b.answers(1, func(email string) string {
				if email == person {
					return fmt.Sprintf("status%d", code)
				}
				return ""
			})
			res := b.upload("proxy", person)
			b.runOn([]int{1}, 1, 0, nil)
			f := b.facts(res.JobID, person)
			assert.Equal(t, domain.EmailValidationRowRetry, f.State, "alone, the fault is his try after a fresh safe control: %+v", f)
			assert.Equal(t, 1, f.Attempts)
		})
	}
}

// Two servers, a person whose check draws a 504 on both of them every time (a gate that cuts a long check does it on live), twenty people behind him: the
// control inbox decides each time and is good, so the fault is his try, he ends as no answer after his two tries, the twenty are decided, and nobody else is
// charged or rejected.
func TestServers_APersonWhoDrawsA504OnEveryServerEndsAsNoAnswerAndNobodyElseIsCharged(t *testing.T) {
	person := "status504@gmail.com"
	b := newMultiBed(t, 2, defaultEvSettings())
	b.controlsGood()
	for _, id := range []int{1, 2} {
		b.answers(id, func(email string) string {
			if email == person {
				return "status504" // the gate in front of the checker cuts his check, on every server, every time
			}
			return ""
		})
	}
	queue := make([]string, 20)
	for i := range queue {
		queue[i] = "person" + string(rune('a'+i)) + "@gmail.com" // the same provider class as he is
	}
	res := b.upload("504", append([]string{person}, queue...)...)
	b.runAll(res.JobID, 900, 20*time.Second, b.finished(res.JobID))
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "the job ends\n%s", b.log.text())

	him := b.facts(res.JobID, person)
	assert.Equal(t, domain.EmailValidationRowRejected, him.State, "he ends: %+v", him)
	assert.Equal(t, domain.EmailValidationReasonNoAnswer, him.Reason)
	assert.Equal(t, 2, him.Attempts, "after his two tries")
	assert.Equal(t, 1, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state = 'rejected'`, res.JobID), "nobody else is rejected")
	for _, e := range queue {
		f := b.facts(res.JobID, e)
		assert.Contains(t, []string{domain.EmailValidationRowApproved, domain.EmailValidationRowPassed}, f.State, e)
		assert.Equal(t, 1, f.Attempts, "nobody of the queue is charged: %s", e)
	}
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`), "nobody is blocked")
}
