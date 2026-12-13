package service_test

// The estimate's microsoft_lanes: for each way Microsoft's people of a job are asked in (the mail server, the browser,
// plain SMTP) their number, the way's own pace and the end of that way alone.

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func lanesEta(t *testing.T, b *evBed, jobID string) *domain.EmailValidationETA {
	t.Helper()
	status, err := b.svc.GetJob(b.ctx, evWS, jobID)
	require.NoError(t, err)
	require.NotNil(t, status.Job.ETA)
	return status.Job.ETA
}

func TestMicrosoftLanes_BothWaysWithTheirOwnPaceAndEnd(t *testing.T) {
	hotmail, outlook := mailFile("mmsafe", "hotmail.com", 1, 4), mailFile("msbrowser", "outlook.com", 1, 6)
	b := newEvBed(t, "UTC", evMailSettings(true, false, 3))
	res := b.upload("two ways", append(append([]string{}, hotmail...), outlook...)...)
	eta := lanesEta(t, b, res.JobID)
	require.NotNil(t, eta.NextStartAt)
	start := *eta.NextStartAt
	require.Len(t, eta.MicrosoftLanes, 2)

	mail := eta.MicrosoftLanes[domain.EmailValidationLaneMicrosoftMail]
	assert.Equal(t, 4, mail.Pending)
	assert.Equal(t, 3, mail.PacePerMinute, "the mail server's checks_per_minute")
	assert.Zero(t, mail.SecondsBetweenChecks)
	require.NotNil(t, mail.FinishAt)
	assert.Equal(t, 80*time.Second, mail.FinishAt.Sub(start), "4 people at 3 a minute")

	web := eta.MicrosoftLanes[domain.EmailValidationLaneWeb]
	assert.Equal(t, 6, web.Pending)
	assert.Equal(t, eta.PacePerGroup[domain.EmailValidationGroupMicrosoft], web.PacePerMinute, "what pace_per_group says")
	assert.Equal(t, 2, web.PacePerMinute)
	assert.Zero(t, web.SecondsBetweenChecks)
	require.NotNil(t, web.FinishAt)
	assert.Equal(t, 3*time.Minute, web.FinishAt.Sub(start), "6 people at 2 a minute")

	// The group's own numbers stay as they were: the later of the two.
	require.NotNil(t, eta.FinishAt)
	assert.Equal(t, web.FinishAt.Unix(), eta.FinishAt.Unix())
	assert.Equal(t, map[string]int{domain.EmailValidationLaneWeb: 6, domain.EmailValidationLaneMicrosoftMail: 4}, eta.MicrosoftByLane)
}

func TestMicrosoftLanes_ABrowserAskedLessThanOnceAMinuteShowsOneAndTheSeconds(t *testing.T) {
	settings := evMailSettings(true, false, 3)
	seconds := 180
	settings.Groups[domain.EmailValidationGroupMicrosoft].PacePerMinute = 5
	settings.Groups[domain.EmailValidationGroupMicrosoft].SecondsBetweenChecks = &seconds
	b := newEvBed(t, "UTC", settings)
	res := b.upload("slow web", append(mailFile("mmsafe", "hotmail.com", 1, 3), mailFile("msbrowser", "outlook.com", 1, 2)...)...)
	eta := lanesEta(t, b, res.JobID)
	start := *eta.NextStartAt

	web := eta.MicrosoftLanes[domain.EmailValidationLaneWeb]
	assert.Equal(t, 1, web.PacePerMinute)
	assert.Equal(t, 180, web.SecondsBetweenChecks)
	require.NotNil(t, web.FinishAt)
	assert.Equal(t, 6*time.Minute, web.FinishAt.Sub(start), "2 people, one every 180 seconds")

	mail := eta.MicrosoftLanes[domain.EmailValidationLaneMicrosoftMail]
	assert.Equal(t, 3, mail.PacePerMinute, "the mail server is not held by the browser's slow pace")
	assert.Zero(t, mail.SecondsBetweenChecks, "only for a way asked less than once a minute")
	require.NotNil(t, mail.FinishAt)
	assert.Equal(t, 60*time.Second, mail.FinishAt.Sub(start))
	raw, err := json.Marshal(eta.MicrosoftLanes[domain.EmailValidationLaneMicrosoftMail])
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "seconds_between_checks")
}

func TestMicrosoftLanes_OnlyOneWayIsStillAKey(t *testing.T) {
	t.Run("mail server", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, true, 2))
		res := b.upload("mail only", append(mailFile("mmsafe", "hotmail.com", 1, 4), "mmsafe9@outlook.com")...)
		eta := lanesEta(t, b, res.JobID)
		require.Len(t, eta.MicrosoftLanes, 1)
		lane := eta.MicrosoftLanes[domain.EmailValidationLaneMicrosoftMail]
		assert.Equal(t, 5, lane.Pending)
		assert.Equal(t, 2, lane.PacePerMinute)
		require.NotNil(t, lane.FinishAt)
		assert.Equal(t, 150*time.Second, lane.FinishAt.Sub(*eta.NextStartAt))
		assert.Equal(t, eta.FinishAt.Unix(), lane.FinishAt.Unix(), "the same end as the group's")
	})
	t.Run("browser", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		res := b.upload("browser only", mailFile("msbrowser", "outlook.com", 1, 4)...)
		eta := lanesEta(t, b, res.JobID)
		require.Len(t, eta.MicrosoftLanes, 1)
		lane := eta.MicrosoftLanes[domain.EmailValidationLaneWeb]
		assert.Equal(t, 4, lane.Pending)
		assert.Equal(t, 2, lane.PacePerMinute)
		require.NotNil(t, lane.FinishAt)
		assert.Equal(t, 2*time.Minute, lane.FinishAt.Sub(*eta.NextStartAt))
	})
	t.Run("plain SMTP is the lane port25", func(t *testing.T) {
		b := newEvBed(t, "UTC", defaultEvSettings())
		evSetMicrosoft(b, domain.EmailValidationMethodSMTP)
		res := b.upload("smtp", mailFile("mssmtp", "hotmail.com", 1, 4)...)
		eta := lanesEta(t, b, res.JobID)
		require.Len(t, eta.MicrosoftLanes, 1)
		lane, ok := eta.MicrosoftLanes[domain.EmailValidationLanePort25]
		require.True(t, ok, "the key is the lane's name: %v", eta.MicrosoftLanes)
		assert.Equal(t, 4, lane.Pending)
		assert.Equal(t, eta.PacePerGroup[domain.EmailValidationGroupMicrosoft], lane.PacePerMinute)
		require.NotNil(t, lane.FinishAt)
		assert.Equal(t, eta.Groups[domain.EmailValidationGroupMicrosoft].FinishAt.Unix(), lane.FinishAt.Unix())
	})
}

func TestMicrosoftLanes_AStoppedWayHasNoEndAndTheOtherKeepsIts(t *testing.T) {
	setup := func(t *testing.T) (*evBed, string) {
		t.Helper()
		b := newEvBed(t, "UTC", evMailSettings(true, false, 4))
		res := b.upload("two ways", append(mailFile("mmsafe", "hotmail.com", 1, 4), mailFile("msbrowser", "outlook.com", 1, 4)...)...)
		return b, res.JobID
	}
	t.Run("browser stopped", func(t *testing.T) {
		b, jobID := setup(t)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneWeb, b.clock.Now(), "", domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		eta := lanesEta(t, b, jobID)
		require.Len(t, eta.MicrosoftLanes, 2)
		web := eta.MicrosoftLanes[domain.EmailValidationLaneWeb]
		assert.Equal(t, 4, web.Pending, "the people are still shown")
		assert.Equal(t, 2, web.PacePerMinute)
		assert.Nil(t, web.FinishAt)
		mail := eta.MicrosoftLanes[domain.EmailValidationLaneMicrosoftMail]
		require.NotNil(t, mail.FinishAt)
		assert.Equal(t, time.Minute, mail.FinishAt.Sub(*eta.NextStartAt))
	})
	t.Run("mail server stopped", func(t *testing.T) {
		b, jobID := setup(t)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), "", domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		eta := lanesEta(t, b, jobID)
		require.Len(t, eta.MicrosoftLanes, 2)
		assert.Nil(t, eta.MicrosoftLanes[domain.EmailValidationLaneMicrosoftMail].FinishAt)
		web := eta.MicrosoftLanes[domain.EmailValidationLaneWeb]
		require.NotNil(t, web.FinishAt)
		assert.Equal(t, 2*time.Minute, web.FinishAt.Sub(*eta.NextStartAt))
	})
	t.Run("a stopped way with nobody of the job in it has no key", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 4))
		res := b.upload("hotmail only", mailFile("mmsafe", "hotmail.com", 1, 4)...)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneWeb, b.clock.Now(), "", domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		eta := lanesEta(t, b, res.JobID)
		require.Len(t, eta.MicrosoftLanes, 1)
		assert.NotNil(t, eta.MicrosoftLanes[domain.EmailValidationLaneMicrosoftMail].FinishAt)
	})
}

func TestMicrosoftLanes_AWayWaitsBehindItsShareOfTheEarlierJobs(t *testing.T) {
	b := newEvBed(t, "UTC", evMailSettings(true, false, 3))
	b.upload("earlier", append(mailFile("mmsafe", "hotmail.com", 1, 6), mailFile("msbrowser", "outlook.com", 1, 2)...)...)
	b.worker.ProcessWorkspace(b.ctx, b.ws) // the rules; nothing of Microsoft has started yet in a way that matters below
	res := b.upload("later", append(mailFile("mmsafe", "hotmail.com", 101, 3), mailFile("msbrowser", "outlook.com", 101, 3)...)...)
	eta := lanesEta(t, b, res.JobID)
	require.Equal(t, 6, eta.RowsAhead, "the earlier job's 8 people, 2 of them asked by the first pass")
	require.NotNil(t, eta.NextStartAt)
	// Shared out in the proportion of this job's own (3 and 3): half of the 6 people ahead each.
	mail, web := eta.MicrosoftLanes[domain.EmailValidationLaneMicrosoftMail], eta.MicrosoftLanes[domain.EmailValidationLaneWeb]
	require.NotNil(t, mail.FinishAt)
	require.NotNil(t, web.FinishAt)
	assert.Equal(t, 2*time.Minute, mail.FinishAt.Sub(*eta.NextStartAt), "3 + 3 people at 3 a minute")
	assert.Equal(t, 3*time.Minute, web.FinishAt.Sub(*eta.NextStartAt), "3 + 3 people at 2 a minute")
}

func TestMicrosoftLanes_NoneWhenMicrosoftIsPausedOffOrHasNoPeopleOfTheJob(t *testing.T) {
	absent := func(t *testing.T, eta *domain.EmailValidationETA) {
		t.Helper()
		assert.Nil(t, eta.MicrosoftLanes)
		raw, err := json.Marshal(eta)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "microsoft_lanes")
	}
	files := append(mailFile("mmsafe", "hotmail.com", 1, 3), append(mailFile("msbrowser", "outlook.com", 1, 3), mailFile("safe", "gmail.com", 1, 2)...)...)
	t.Run("paused", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 3))
		res := b.upload("paused", files...)
		require.NotNil(t, lanesEta(t, b, res.JobID).MicrosoftLanes, "there before the pause")
		b.pauseMicrosoft(true)
		eta := lanesEta(t, b, res.JobID)
		absent(t, eta)
		assert.NotZero(t, eta.PausedByGroup[domain.EmailValidationGroupMicrosoft], "it stays in paused_by_group")
	})
	t.Run("method off", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 3))
		res := b.upload("off", files...)
		require.NotNil(t, lanesEta(t, b, res.JobID).MicrosoftLanes)
		evSetMicrosoft(b, domain.EmailValidationMethodOff)
		absent(t, lanesEta(t, b, res.JobID))
	})
	t.Run("none left", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 3))
		res := b.upload("gmail", mailFile("safe", "gmail.com", 1, 3)...)
		absent(t, lanesEta(t, b, res.JobID))
	})
}

func TestMicrosoftLanes_NoEndWhileTheValidatorIsDownOrBlocked(t *testing.T) {
	files := append(mailFile("mmsafe", "hotmail.com", 1, 3), mailFile("msbrowser", "outlook.com", 1, 3)...)
	check := func(t *testing.T, eta *domain.EmailValidationETA) {
		t.Helper()
		assert.Nil(t, eta.FinishAt)
		require.Len(t, eta.MicrosoftLanes, 2, "the people and the paces are still there")
		for lane, entry := range eta.MicrosoftLanes {
			assert.NotZero(t, entry.Pending, lane)
			assert.NotZero(t, entry.PacePerMinute, lane)
			assert.Nil(t, entry.FinishAt, "nothing is asked: %s", lane)
		}
	}
	t.Run("integration off", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 3))
		res := b.upload("off", files...)
		require.NotNil(t, lanesEta(t, b, res.JobID).MicrosoftLanes[domain.EmailValidationLaneWeb].FinishAt, "an end while it is on")
		b.mailSettings().Enabled = false
		check(t, lanesEta(t, b, res.JobID))
	})
	t.Run("blocked by a fault", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 3))
		res := b.upload("blocked", files...)
		require.NoError(t, b.repo.SetBlocked(b.ctx, evWS, "an answer by a method that was not chosen", b.clock.Now()))
		check(t, lanesEta(t, b, res.JobID))
	})
}

// The end of the mail server's way cannot be earlier than the slot allows: with mail_lane_per_minute below
// checks_per_minute the smaller of the two decides that way's end and the pace_per_minute it says.
func TestMicrosoftLanes_TheMailsEndFollowsTheSlotWhenTheSlotIsSlower(t *testing.T) {
	settings := evMailSettings(true, true, 4)
	settings.MailLanePerMinute = 1
	b := newEvBed(t, "UTC", settings)
	res := b.upload("slower slot", mailFile("mmsafe", "hotmail.com", 1, 20)...)
	eta := lanesEta(t, b, res.JobID)
	require.NotNil(t, eta.NextStartAt)
	lane := eta.MicrosoftLanes[domain.EmailValidationLaneMicrosoftMail]
	assert.Equal(t, 20, lane.Pending)
	assert.Equal(t, 1, lane.PacePerMinute, "the pace says the slot's 1, not checks_per_minute's 4")
	require.NotNil(t, lane.FinishAt)
	assert.Equal(t, 20*time.Minute, lane.FinishAt.Sub(*eta.NextStartAt), "20 people at one a minute")
	// Every Microsoft person is in this one way: the group says the way's pace and end, not the browser's.
	assert.Equal(t, 1, eta.PacePerGroup[domain.EmailValidationGroupMicrosoft])
	require.NotNil(t, eta.FinishAt)
	assert.Equal(t, lane.FinishAt.Unix(), eta.FinishAt.Unix(), "the same end as the group's")
}

// The end of a way is counted from the same start as the group's, also when that start is not now (here the day's cap
// is spent and the start is midnight).
func TestMicrosoftLanes_TheEndIsCountedFromTheStartOfTheGroup(t *testing.T) {
	b := newEvBed(t, "UTC", evMailSettings(true, false, 3))
	b.mailSettings().DailyCap = 1
	b.exec(`INSERT INTO email_validation_state (id, day, probes_today) VALUES (1, $1, 5) ON CONFLICT (id) DO UPDATE SET day = $1, probes_today = 5`, b.clock.Now().Format("2006-01-02"))
	res := b.upload("capped", append(mailFile("mmsafe", "hotmail.com", 1, 3), mailFile("msbrowser", "outlook.com", 1, 4)...)...)
	eta := lanesEta(t, b, res.JobID)
	require.NotNil(t, eta.NextStartAt)
	require.True(t, eta.NextStartAt.After(b.clock.Now().Add(time.Hour)), "the start is at midnight: %s", eta.NextStartAt)
	mail, web := eta.MicrosoftLanes[domain.EmailValidationLaneMicrosoftMail], eta.MicrosoftLanes[domain.EmailValidationLaneWeb]
	require.NotNil(t, mail.FinishAt)
	require.NotNil(t, web.FinishAt)
	assert.Equal(t, time.Minute, mail.FinishAt.Sub(*eta.NextStartAt))
	assert.Equal(t, 2*time.Minute, web.FinishAt.Sub(*eta.NextStartAt))
}
