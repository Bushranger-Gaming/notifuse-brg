package service_test

// D11: one address that makes the checker answer HTTP 500 every time must not stop its lane, and a
// checker that answers 500 to everything must still use up no row's try.

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationD11_OneAddressThatMakesTheCheckerFailStopsNobodyBehindIt(t *testing.T) {
	b := newEvBed(t, "UTC", evAllGroupsSettings())
	others := []string{"safe1@gmail.com", "safe1@icloud.com", "msbrowser1@hotmail.com", "safe1@yahoo.com", "safe1@example.test", "safe2@example.test"}
	res := b.upload("fault", append([]string{"fault1@example.test"}, others...)...)
	passed := func() bool {
		n := 0
		for _, e := range others {
			// The Yahoo person is ready at once and joins with the last of the checked ones.
			if state := b.rowState(res.JobID, e).State; state == domain.EmailValidationRowPassed || state == domain.EmailValidationRowApproved {
				n++
			}
		}
		return n == len(others)
	}
	b.run(80, 20*time.Second, passed)
	require.True(t, passed(), "everyone behind the address was reached: %+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	state, attempts, _, retryAt, _ := b.rowRaw(res.JobID, "fault1@example.test")
	assert.Equal(t, domain.EmailValidationRowRetry, state, "the control inbox answered safe: the fault is this address's, its try")
	assert.Equal(t, 1, attempts)
	require.NotNil(t, retryAt)
	assert.Equal(t, 1, b.probe.askedFor("fault1@example.test"), "asked once, not at every slot")
	assert.Equal(t, domain.EmailValidationJobRunning, b.job(res.JobID).State)

	b.clock.Advance(31 * time.Minute)
	b.run(20, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	state, attempts, _, _, code := b.rowRaw(res.JobID, "fault1@example.test")
	assert.Equal(t, domain.EmailValidationRowRejected, state)
	assert.Equal(t, domain.EmailValidationReasonNoAnswer, code)
	assert.Equal(t, 2, attempts)
	assert.Equal(t, 2, b.probe.askedFor("fault1@example.test"), "one try and one retry, then it ends")
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
}

func TestEmailValidationD11_ACheckerThatAnswers500ToEverythingUsesNoTry(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(broken.Close)
	b.ws.Integrations[0].EmailValidationSettings.EndpointURL = broken.URL
	// The control inbox answered safe a minute ago, before the checker broke: that proves nothing
	// about the checker now, so a 500 may not be taken for the address's own fault because of it.
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	res := b.upload("all 500", "safe1@example.test", "safe2@example.test", "safe3@example.test")
	for i := 0; i < 30; i++ {
		b.clock.Advance(40 * time.Second)
		b.worker.ProcessWorkspace(b.ctx, b.ws)
	}
	for _, e := range []string{"safe1@example.test", "safe2@example.test", "safe3@example.test"} {
		state, attempts, _, retryAt, _ := b.rowRaw(res.JobID, e)
		assert.Equal(t, domain.EmailValidationRowWaiting, state, "nothing ends")
		assert.Zero(t, attempts, "the whole checker is at 500: no row's try is used")
		assert.Nil(t, retryAt)
	}
	assert.Equal(t, domain.EmailValidationJobRunning, b.job(res.JobID).State)
}
