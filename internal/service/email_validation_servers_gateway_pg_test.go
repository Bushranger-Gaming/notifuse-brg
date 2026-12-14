package service_test

// Round 6, F5: a proxy's 502, 503 and 504, and Cloudflare's 530, are the checker's fault, never a person's. With several servers (R13) the server that gets one
// is found down: its next question waits 60 seconds, the person is left as he was (no try used) and nobody asks its control inbox for him. With ONE server
// nothing changes (R11): a 5xx or a 504 is the person's try once the control inbox has answered safe, as it is on the trunk. Real PostgreSQL, the real
// worker, a fake checker per server.

import (
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServers_F5_AProxysFaultIsAServerFoundDownNeverAPersonsTry(t *testing.T) {
	for _, code := range []int{502, 503, 504, 530} {
		t.Run(fmt.Sprintf("%d with two servers", code), func(t *testing.T) {
			b := newMultiBed(t, 2, defaultEvSettings())
			b.controlsGood()
			person := "person1@gmail.com"
			b.answers(2, func(email string) string {
				if email == person {
					return fmt.Sprintf("status%d", code)
				}
				return ""
			})
			res := b.upload("proxy", person)
			controls := b.controlInboxAsks(2)
			b.runOn([]int{2}, 1, 0, nil)
			require.Equal(t, 1, b.probes[2].askedFor(person), "server 2 asked him, and a proxy answered\n%s", b.log.text())
			f := b.facts(res.JobID, person)
			assert.Equal(t, domain.EmailValidationRowWaiting, f.State, "he is left as he was")
			assert.Zero(t, f.Attempts, "no try is used")
			assert.Equal(t, controls, b.controlInboxAsks(2), "nobody asked the control inbox of the server that was found down")

			// Its next question waits 60 seconds (its own lease is held), whichever lane asks.
			b.clock.Advance(30 * time.Second)
			b.runOn([]int{2}, 1, 0, nil)
			assert.Equal(t, 1, b.probes[2].askedFor(person), "server 2 asks nothing in its wait")

			// The other server takes him, and decides him on its own answer.
			b.runOn([]int{1}, 3, 20*time.Second, func() bool { return b.facts(res.JobID, person).State == domain.EmailValidationRowApproved })
			assert.Equal(t, domain.EmailValidationRowApproved, b.facts(res.JobID, person).State, "%s", b.log.text())
		})
	}
	// One server: nothing changes. A 502 (and a 504) is the person's try once the control inbox has answered safe.
	for _, code := range []int{502, 504} {
		t.Run(fmt.Sprintf("%d with one server, as before", code), func(t *testing.T) {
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
