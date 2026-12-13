package service_test

// The numbers of the mailbox checks as settings (13 Dec 2026): mail_lane_per_minute here, the mail server's rests,
// refusals, control and second tries and what becomes of the unconfirmed in the other tests of this file.

import (
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// threeProviders is a file of Gmail, Apple and other people, the same number of each, in turn.
func threeProviders(each int) []string {
	var out []string
	for i := 1; i <= each; i++ {
		out = append(out, fmt.Sprintf("safe%d@gmail.com", i), fmt.Sprintf("safe%d@icloud.com", i), fmt.Sprintf("risky%d@example.test", i))
	}
	return out
}

// fastProviders is settings where no provider's own pace gets in the way of the slot's: 4 a minute each.
func fastProviders(settings domain.EmailValidationSettings) domain.EmailValidationSettings {
	if settings.Groups == nil {
		settings.Groups = map[string]*domain.EmailValidationGroupSettings{}
	}
	for _, group := range []string{domain.EmailValidationGroupGmail, domain.EmailValidationGroupApple, domain.EmailValidationGroupOther} {
		settings.Groups[group] = &domain.EmailValidationGroupSettings{PacePerMinute: 4}
	}
	return settings
}

// every start of the port-25 slot, the control inbox's own included: they all take the same minute.
func slotStarts(b *evBed) []evAsk {
	var out []evAsk
	for _, a := range b.asked(nil) {
		if a.lane == "" {
			out = append(out, a)
		}
	}
	return out
}

// mail_lane_per_minute: how many checks may start in a minute on the port-25 slot, every provider and the control inbox
// together. 2 never gives a third start in a minute, with the mail-server way off and on; a value stored out of range
// reads as 4 (never as no limit, never more than 4); nothing set is 4, as before.
func TestMailLanePerMinute_ASavedValueActsOnTheSlot(t *testing.T) {
	for _, mailOn := range []bool{false, true} {
		for _, c := range []struct {
			name   string
			stored int
			most   int
		}{
			{"missing is 4", 0, 4}, {"1", 1, 1}, {"2", 2, 2}, {"3", 3, 3}, {"4", 4, 4},
			{"stored 5 reads as 4", 5, 4}, {"stored 60 reads as 4, not as no limit", 60, 4}, {"stored -3 reads as 4", -3, 4},
		} {
			t.Run(fmt.Sprintf("mail server %v, %s", mailOn, c.name), func(t *testing.T) {
				settings := fastProviders(evBrowserSettings())
				if mailOn {
					settings = fastProviders(evMailSettings(true, false, 4))
				}
				settings.MailLanePerMinute = c.stored
				b := newEvBed(t, "UTC", settings)
				file := threeProviders(40)
				if mailOn {
					file = append(file, mailFile("mmsafe", "hotmail.com", 1, 40)...)
				}
				b.upload("slot", file...)
				b.run(600, time.Second, nil)
				starts := slotStarts(b)
				require.NotEmpty(t, starts)
				assert.Equal(t, c.most, mostInAMinute(starts), "starts in the busiest minute")
				assert.GreaterOrEqual(t, len(starts), c.most*9, "and it does reach its number: %d starts in 10 minutes", len(starts))
			})
		}
	}
}

// The slot's number applies to the control inbox too: it takes its start out of the same minute.
func TestMailLanePerMinute_TheControlInboxIsOneOfTheStarts(t *testing.T) {
	settings := fastProviders(evBrowserSettings())
	settings.MailLanePerMinute = 1
	b := newEvBed(t, "UTC", settings)
	b.upload("control", "msinvalid1@hotmail.com", "safe1@gmail.com", "safe2@gmail.com", "safe3@gmail.com")
	b.run(300, time.Second, nil)
	asks := slotStarts(b)
	require.NotEmpty(t, asks)
	assert.Equal(t, 1, mostInAMinute(asks))
	assert.Positive(t, b.probe.askedFor(domain.EmailValidationTestAddress), "the control inbox was asked, inside the same number")
}

// The estimate reads the setting: the finish of a job of the mail server's people at 4 a minute of its own pace is
// the slot's number when that is lower, and the seconds per probe say it.
func TestMailLanePerMinute_TheEstimateUsesTheSetting(t *testing.T) {
	etaOf := func(t *testing.T, lane int) *domain.EmailValidationETA {
		t.Helper()
		settings := evMailSettings(true, true, 4)
		settings.MailLanePerMinute = lane
		b := newEvBed(t, "UTC", settings)
		res := b.upload("eta", mailFile("mmsafe", "hotmail.com", 1, 40)...)
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		require.NotNil(t, status.Job.ETA)
		require.NotNil(t, status.Job.ETA.FinishAt)
		return status.Job.ETA
	}
	for _, c := range []struct {
		lane    int
		took    time.Duration
		seconds int
	}{{0, 10 * time.Minute, 15}, {4, 10 * time.Minute, 15}, {2, 20 * time.Minute, 30}, {1, 40 * time.Minute, 60}, {9, 10 * time.Minute, 15}} {
		eta := etaOf(t, c.lane)
		assert.Equal(t, c.took, eta.FinishAt.Sub(*eta.NextStartAt), "40 people with the slot at %d", c.lane)
		assert.Equal(t, c.seconds, eta.SecondsPerProbe, "seconds per probe with the slot at %d", c.lane)
	}
}

// The next start of a job is pushed back by the slot's number: with 2 a minute two starts spend the minute.
func TestMailLanePerMinute_TheNextStartWaitsForTheSlotsOwnNumber(t *testing.T) {
	nextAfterTwoStarts := func(t *testing.T, lane int) (next, first time.Time) {
		t.Helper()
		settings := evMailSettings(true, false, 4)
		settings.MailLanePerMinute = lane
		b := newEvBed(t, "UTC", settings)
		res := b.upload("next", mailFile("mmsafe", "hotmail.com", 1, 40)...)
		first = b.clock.Now()
		b.run(2, time.Second, nil)
		require.Len(t, slotStarts(b), 2)
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		require.NotNil(t, status.Job.ETA)
		require.NotNil(t, status.Job.ETA.NextStartAt)
		return *status.Job.ETA.NextStartAt, first
	}
	next, first := nextAfterTwoStarts(t, 2)
	assert.Equal(t, first.Add(time.Minute).Unix(), next.Unix(), "two starts spent the minute of 2 a minute: the next opens when the first leaves it")
	next, first = nextAfterTwoStarts(t, 4)
	assert.Less(t, next.Sub(first), 30*time.Second, "at 4 a minute the slot is still open")
}
