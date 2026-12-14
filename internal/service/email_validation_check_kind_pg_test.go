package service_test

// X-Check-Kind: the header a router in front of several checkers reads to ask every checker for a control. Sent only for
// our own control questions (known-good: the control inbox, Test connection's address, the mailbox that passed before;
// made-up: the invented addresses at outlook.com and hotmail.com) and never for a person.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func kindsOf(asks []evAsk) map[string]int {
	out := map[string]int{}
	for _, a := range asks {
		out[a.kind]++
	}
	return out
}

// The control inbox: known-good; the person who made it be asked has none.
func TestCheckKind_TheControlInboxCarriesItAndPeopleDoNot(t *testing.T) {
	b := newEvBed(t, "UTC", fastProviders(evBrowserSettings()))
	b.upload("control", "msinvalid1@hotmail.com", "safe1@gmail.com", "safe2@gmail.com", "safe3@gmail.com")
	b.run(300, time.Second, nil)
	canary := b.asked(func(a evAsk) bool { return a.email == domain.EmailValidationTestAddress })
	require.NotEmpty(t, canary, "the control inbox was asked")
	for _, a := range canary {
		assert.Equal(t, "known-good", a.kind, "the control inbox")
	}
	people := b.asked(func(a evAsk) bool { return a.email != domain.EmailValidationTestAddress })
	require.NotEmpty(t, people)
	for _, a := range people {
		assert.Empty(t, a.kind, "a person's check has no kind: %s", a.email)
	}
}

// The made-up addresses at outlook.com and at hotmail.com: made-up; the people around them have none.
func TestCheckKind_TheMadeUpAddressesCarryItAndPeopleDoNot(t *testing.T) {
	b := hotmailBed(t)
	res := b.upload("kinds", "mmsafe1@hotmail.com", "mmspecial1@outlook.com")
	b.runRestarting(res.JobID, 200, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())

	outlook, hotmail := b.asked(specialControlAsks), b.asked(hotmailControlAsks)
	require.NotEmpty(t, outlook, "the made-up address at outlook.com was asked")
	require.NotEmpty(t, hotmail, "the made-up address at hotmail.com was asked")
	for _, a := range append(append([]evAsk{}, outlook...), hotmail...) {
		assert.Equal(t, "made-up", a.kind, "the made-up address %s", a.email)
	}
	people := b.asked(func(a evAsk) bool { return a.email != domain.EmailValidationTestAddress && !controlAsks(a) })
	require.NotEmpty(t, people)
	for _, a := range people {
		assert.Empty(t, a.kind, "a person's check has no kind: %s", a.email)
	}
}

// The mailbox that passed before is the known-good control of the end of an import; the same address as a person had none.
func TestCheckKind_TheMailboxThatPassedBeforeCarriesItAndTheSameAddressAsAPersonDoesNot(t *testing.T) {
	hot := "mmsafe1@hotmail.com"
	b, job, _ := confirmBed(t, []string{hot})
	b.answerBy(hot, "mmrefused", "mmsafe")
	b.runRestarting(job.id, 100, 20*time.Second, func() bool { return b.laneGate().Mail.Stopped })
	asks := b.asked(func(a evAsk) bool { return a.email == hot })
	require.Len(t, asks, 2, "once as a person, once as the mailbox that passed")
	assert.Equal(t, "", asks[0].kind, "as a person")
	assert.Equal(t, "known-good", asks[1].kind, "as the mailbox that passed before")
}

// Test connection's address is a known-good one.
func TestCheckKind_TestConnectionsAddressCarriesIt(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.svc.SetTestAddress("safe1@example.test")
	b.svc.SetClock(func() time.Time { return time.Now() })
	result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1"})
	require.NoError(t, err)
	require.True(t, result.Reachable)
	asks := b.asked(nil)
	require.Len(t, asks, 1)
	assert.Equal(t, "known-good", asks[0].kind)
}

// A person's check through the check-a-list page has none.
func TestCheckKind_AnUploadedPersonHasNone(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("people", "safe1@example.test", "safe2@example.test")
	b.run(100, time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	people := b.asked(func(a evAsk) bool { return a.email != domain.EmailValidationTestAddress })
	require.NotEmpty(t, people)
	for _, a := range people {
		assert.Empty(t, a.kind, a.email)
	}
	assert.Equal(t, map[string]int{"": len(people)}, kindsOf(people))
}
