package service_test

// What happens to the people still waiting for their check when the way their provider is asked is
// changed while the job runs, on real PostgreSQL with the fixture checker.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// evSetMicrosoft changes the stored method of Microsoft, as a save of the integration does.
func evSetMicrosoft(b *evBed, method string) {
	b.t.Helper()
	b.ws.Integrations[0].EmailValidationSettings.Groups = map[string]*domain.EmailValidationGroupSettings{
		domain.EmailValidationGroupMicrosoft: {Method: method},
	}
}

func evCountsAreTheRowsOwn(b *evBed, jobID string) {
	b.t.Helper()
	job := b.job(jobID)
	counted, err := b.repo.RecountJob(b.ctx, evWS, jobID)
	require.NoError(b.t, err)
	assert.Equal(b.t, counted.Counts(), job.Counts(), "the counters are the rows' own numbers")
	assert.Equal(b.t, job.Total, job.Counts().Sum(), "every person is in exactly one count")
	assert.Equal(b.t, counted.PendingGroups[domain.EmailValidationGroupMicrosoft], job.PendingGroups[domain.EmailValidationGroupMicrosoft])
}

// Browser to SMTP: the waiting rows were stamped with the web lane, which nobody works any more.
// They move to port 25 and are asked there; a row waiting for its retry keeps its try, and waits the port's
// 30 minutes for it, not the browser lane's 12 hours.
func TestEmailValidationReroute_MicrosoftFromBrowserToSMTPIsAskedOverPort25(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	b.run(1, 30*time.Second, nil) // a pass before the upload: the settings are known
	res := b.upload("switch", "mspage1@hotmail.com", "safe1@hotmail.com", "safe2@hotmail.com")
	b.run(40, 30*time.Second, func() bool {
		return b.rowState(res.JobID, "mspage1@hotmail.com").State == domain.EmailValidationRowRetry
	})
	before := b.rowState(res.JobID, "mspage1@hotmail.com")
	require.Equal(t, domain.EmailValidationRowRetry, before.State, "%s", b.log.text())
	require.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, "safe2@hotmail.com").State)

	evSetMicrosoft(b, domain.EmailValidationMethodSMTP)
	b.probe.mu.Lock()
	b.probe.kind = func(email string) string {
		if email == "mspage1@hotmail.com" {
			return "safe"
		}
		return ""
	}
	b.probe.mu.Unlock()
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	moved := b.rowState(res.JobID, "mspage1@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowRetry, moved.State)
	assert.Equal(t, before.Attempts, moved.Attempts, "its try is kept")
	_, _, _, retryAt, _ := b.rowRaw(res.JobID, "mspage1@hotmail.com")
	require.NotNil(t, retryAt)
	assert.LessOrEqual(t, retryAt.Sub(b.clock.Now()), 30*time.Minute)

	b.run(120, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "the job ends: %s", b.log.text())
	for _, email := range []string{"mspage1@hotmail.com", "safe2@hotmail.com"} {
		ask, ok := b.probe.ask(email)
		require.True(t, ok)
		assert.Equal(t, "Smtp", ask.hotmail, email)
		assert.Empty(t, ask.lane, "asked over port 25")
	}
	assert.ElementsMatch(t, []string{"mspage1@hotmail.com", "safe1@hotmail.com", "safe2@hotmail.com"}, b.importer.emails())
	evCountsAreTheRowsOwn(b, res.JobID)
}

// Browser to off: the waiting people are added as not checked, like the people of a provider that
// was off from the start; nobody is rejected for it, nobody is asked about any more, the job ends.
func TestEmailValidationReroute_MicrosoftSwitchedOffEndsTheWaitingRows(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	b.run(1, 30*time.Second, nil)
	up := b.upload("off", "msinvalid1@hotmail.com", "msinvalid2@hotmail.com", "msbrowser3@hotmail.com", "safe1@gmail.com")
	list := b.check("off, a check", "msbrowser4@hotmail.com")
	b.run(40, 30*time.Second, func() bool {
		return b.rowState(up.JobID, "msinvalid1@hotmail.com").State == domain.EmailValidationRowRejected
	})
	require.Equal(t, domain.EmailValidationRowWaiting, b.rowState(up.JobID, "msbrowser3@hotmail.com").State, "%s", b.log.text())

	evSetMicrosoft(b, domain.EmailValidationMethodOff)
	// A slip of the switch: off for four minutes and on again adds nobody unchecked.
	b.run(8, 30*time.Second, nil)
	require.Equal(t, domain.EmailValidationRowWaiting, b.rowState(up.JobID, "msbrowser3@hotmail.com").State, "not before five minutes")
	require.Equal(t, 0, b.probe.askedFor("msbrowser3@hotmail.com"), "nor asked about while it is off")
	evSetMicrosoft(b, domain.EmailValidationMethodBrowser)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	evSetMicrosoft(b, domain.EmailValidationMethodOff)
	b.run(8, 30*time.Second, nil)
	require.NotEqual(t, domain.EmailValidationResultNotChecked, b.rowState(list.JobID, "msbrowser4@hotmail.com").Result)

	asked := b.probe.askedFor("msbrowser3@hotmail.com") + b.probe.askedFor("msbrowser4@hotmail.com")
	b.run(40, 30*time.Second, func() bool {
		return b.job(up.JobID).State == domain.EmailValidationJobFinished && b.job(list.JobID).State == domain.EmailValidationJobFinished
	})
	require.Equal(t, domain.EmailValidationJobFinished, b.job(up.JobID).State, "the upload ends")
	require.Equal(t, domain.EmailValidationJobFinished, b.job(list.JobID).State, "the check ends")
	assert.Equal(t, asked, b.probe.askedFor("msbrowser3@hotmail.com")+b.probe.askedFor("msbrowser4@hotmail.com"), "nobody is asked about any more")
	row := b.rowState(up.JobID, "msbrowser3@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowPassed, row.State)
	assert.Equal(t, domain.EmailValidationResultNotChecked, row.Result)
	assert.Equal(t, "We can't check Microsoft mailboxes", row.Reason)
	assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(up.JobID, "msinvalid1@hotmail.com").State, "what was decided stays")
	assert.Contains(t, b.importer.emails(), "msbrowser3@hotmail.com")
	assert.NotContains(t, b.importer.emails(), "msinvalid1@hotmail.com")
	assert.NotContains(t, b.importer.emails(), "msbrowser4@hotmail.com", "a check adds nobody")
	evCountsAreTheRowsOwn(b, up.JobID)
	evCountsAreTheRowsOwn(b, list.JobID)
}

// A later part of a file that names no hash of the whole file is not "the same file" as an earlier
// upload that happens to hold the same addresses.
func TestEmailValidationStaging_ALaterPartWithoutAHashIsNoSameFile(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.upload("small", "a1@example.test")
	big := b.upload("big, part 1", "b1@example.test", "b2@example.test")
	part, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, JobID: big.JobID,
		Contacts: []*domain.Contact{{Email: "a1@example.test"}}})
	require.NoError(t, err)
	assert.Nil(t, part.SameFileJob)
	assert.Equal(t, 1, part.AlreadyInJob, "the address itself is still known")
}
