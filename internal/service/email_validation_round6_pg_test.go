package service_test

// Round 6 of the verified upload on real PostgreSQL: what the worker does when one address does
// not answer, when the checker itself is down, when its own gate is full, and what it does with
// the control inbox. The probe is the fixture server of email_validation_pg_test.go.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func evBrowserSettings() domain.EmailValidationSettings {
	settings := defaultEvSettings()
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{
		domain.EmailValidationGroupMicrosoft: {Method: domain.EmailValidationMethodBrowser},
	}
	return settings
}

// D2: the web lane can ask the control inbox. A Microsoft "invalid" is decided once the port-25
// lane has nothing to do, the inbox is asked in ITS lane's slot, and within its fresh minutes it
// is not asked again.
func TestEmailValidationD2_TheWebLaneAsksTheControlInboxInItsOwnLane(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	res := b.upload("web invalids", "msinvalid1@hotmail.com", "msinvalid2@hotmail.com")
	b.run(40, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
	for _, email := range []string{"msinvalid1@hotmail.com", "msinvalid2@hotmail.com"} {
		row := b.rowState(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowRejected, row.State)
		assert.Equal(t, domain.EmailValidationReasonInvalid, row.ReasonCode)
	}
	ask, ok := b.probe.ask("emilyypondd@gmail.com")
	require.True(t, ok, "the control inbox was asked")
	assert.Empty(t, ask.lane, "in the lane of its own group (port 25), not the web lane's")
	assert.Equal(t, 1, b.probe.askedFor("emilyypondd@gmail.com"), "a good answer within its 15 minutes is not asked again")
}

// D2: no slot to ask the control inbox is "could not ask now": it is no answer, it is recorded
// nowhere (not as canary_ok = false) and it counts as no no-answer.
func TestEmailValidationD2_NoSlotForTheControlInboxIsNotAFailedControl(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	res := b.upload("busy", "msinvalid1@hotmail.com")
	// Another worker's check holds the port-25 lane for ten minutes.
	slot, err := b.repo.AcquireProbeSlot(b.ctx, evWS, domain.EmailValidationSlotRequest{
		Now: b.clock.Now(), Lane: domain.EmailValidationLanePort25, Group: domain.EmailValidationGroupGmail, GroupPace: 60,
		Lease: 10 * time.Minute, Day: "2026-12-12", Token: "other-worker", DontCount: true})
	require.NoError(t, err)
	require.True(t, slot.Acquired)

	b.run(8, 30*time.Second, nil)
	row := b.rowState(res.JobID, "msinvalid1@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowWaiting, row.State, "nothing is decided")
	gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
	require.NoError(t, err)
	assert.Nil(t, gate.CanaryOK, "not asked: nothing recorded")
	assert.Equal(t, 0, gate.NoAnswerStreak, "not asked: not a no-answer")
	assert.Equal(t, 0, b.probe.askedFor("emilyypondd@gmail.com"))

	b.clock.Advance(10 * time.Minute)
	b.run(20, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, "msinvalid1@hotmail.com").State)
}

// D3: a safe answer of the control inbox ends the streak of checks without an answer, so after it
// the next address does not cost another control check first.
func TestEmailValidationD3_ASafeControlAnswerResetsTheStreak(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	for i := 0; i < 5; i++ {
		_, err := b.repo.NoteNoAnswer(b.ctx, evWS, b.clock.Now())
		require.NoError(t, err)
	}
	// An address the checker refuses to answer for (403): the row itself ends no streak.
	b.upload("streak", "forbidden1@example.test")
	b.run(1, 30*time.Second, nil)
	require.Equal(t, 1, b.probe.askedFor("emilyypondd@gmail.com"), "five without an answer: the control inbox first")
	gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
	require.NoError(t, err)
	require.NotNil(t, gate.CanaryOK)
	assert.True(t, *gate.CanaryOK)
	assert.Less(t, gate.NoAnswerStreak, 5, "the control inbox said safe: the streak is over")
}
