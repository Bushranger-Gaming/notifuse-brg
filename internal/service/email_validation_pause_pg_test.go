package service_test

// The pause setting of a provider group, on real PostgreSQL with the worker writing everything:
// a paused group is asked nothing and decided nothing, its people wait (also with the method off -
// paused wins), the five minutes of the off grace hold for everyone (the rules stage and the
// reroute count them from one clock), and unpausing goes on where it stopped.

import (
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// evPauseGroup switches the pause setting of one provider group, as a save of the integration does.
func evPauseGroup(b *evBed, group string, paused bool) {
	b.t.Helper()
	settings := b.ws.Integrations[0].EmailValidationSettings
	if settings.Groups == nil {
		settings.Groups = map[string]*domain.EmailValidationGroupSettings{}
	}
	stored := settings.Groups[group]
	if stored == nil {
		stored = &domain.EmailValidationGroupSettings{}
		settings.Groups[group] = stored
	}
	stored.Paused = &paused
}

// evMicrosoftSMTP asks Microsoft's consumer mailboxes over port 25.
func evMicrosoftSMTP() domain.EmailValidationSettings {
	settings := defaultEvSettings()
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{
		domain.EmailValidationGroupMicrosoft: {Method: domain.EmailValidationMethodSMTP},
	}
	return settings
}

// A group paused in the middle of a run is asked nothing and decided nothing: its people wait for
// days of clock time, nobody is added, the job is not finished (it says why it waits, and its ETA
// promises no finish while a paused group still has people), and unpausing finishes the job where
// it stopped. The others go on and finish meanwhile.
func TestEmailValidationPause_InTheMiddleItsPeopleWait(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("pause mid-run", "u1@gmail.com", "u2@gmail.com", "s1@example.test", "s2@example.test")
	// Stop in the pass that asked the first Gmail address: the rules have run, u1 is decided, the
	// rest still waits.
	b.run(10, 30*time.Second, func() bool { return b.probe.askedFor("u1@gmail.com") == 1 })
	require.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, "u2@gmail.com").State, "%s", b.log.text())

	evPauseGroup(b, domain.EmailValidationGroupGmail, true)

	// Days of clock time: the paused people wait, decided by nothing.
	b.run(240, 30*time.Minute, nil)
	row := b.rowState(res.JobID, "u2@gmail.com")
	assert.Equal(t, domain.EmailValidationRowWaiting, row.State)
	assert.NotEqual(t, domain.EmailValidationResultNotChecked, row.Result)
	assert.Zero(t, b.probe.askedFor("u2@gmail.com"), "a paused group is asked nothing")
	job := b.job(res.JobID)
	assert.Equal(t, domain.EmailValidationJobRunning, job.State, "a job with only paused people left is not finished")
	assert.Equal(t, 1, job.Waiting, "the paused person waits")
	assert.Zero(t, job.NotChecked, "nobody was added unchecked")

	// The job says why it waits, and promises no finish while a paused group still has people.
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingProviderPaused, status.Job.WaitingReason)
	require.NotNil(t, status.Job.ETA)
	assert.Equal(t, map[string]int{domain.EmailValidationGroupGmail: 1}, status.Job.ETA.PausedByGroup)
	assert.NotContains(t, status.Job.ETA.PendingByGroup, domain.EmailValidationGroupGmail, "the ETA leaves the paused group out")
	assert.Nil(t, status.Job.ETA.FinishAt, "no finish is promised while a paused group still has people")
	assert.Nil(t, status.Job.ETA.NextStartAt)

	// The status block names the paused groups and the waiting people of the uploads.
	block, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Equal(t, []string{domain.EmailValidationGroupGmail}, block.PausedGroups)
	assert.Equal(t, 1, block.WaitingByGroup[domain.EmailValidationGroupGmail])
	for _, group := range []string{domain.EmailValidationGroupApple, domain.EmailValidationGroupMicrosoft, domain.EmailValidationGroupYahoo, domain.EmailValidationGroupOther} {
		assert.Zero(t, block.WaitingByGroup[group], group)
	}

	// The others went on and finished; nothing of the paused group was inserted.
	assert.Equal(t, []string{"s1@example.test", "s2@example.test", "u1@gmail.com"}, b.importer.emails())

	// Unpausing goes on where it stopped: the job finishes, everybody asked, the counters the rows' own.
	evPauseGroup(b, domain.EmailValidationGroupGmail, false)
	b.run(60, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v", b.job(res.JobID).Counts())
	assert.Equal(t, 1, b.probe.askedFor("u2@gmail.com"))
	assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, "u2@gmail.com").State)
	assert.Equal(t, domain.EmailValidationResultSafe, b.rowState(res.JobID, "u2@gmail.com").Result)
	evCountsAreTheRowsOwn(b, res.JobID)
	block, err = b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Zero(t, block.WaitingByGroup[domain.EmailValidationGroupGmail], "nothing waits any more")
}

// Unpausing goes on where it stopped: the tries, the doubts and the file order stay. A row whose
// first ask could not tell is NOT asked again while the group is paused, however long its retry
// time is past, and its one retry is still its one retry after the unpause.
func TestEmailValidationPause_KeepsTheTriesAndTheFileOrder(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("tries", "unknown1@gmail.com", "safe1@gmail.com", "safe2@gmail.com")
	b.run(20, 30*time.Second, func() bool {
		state, attempts, _, _, _ := b.rowRaw(res.JobID, "unknown1@gmail.com")
		return state == domain.EmailValidationRowRetry && attempts == 1
	})
	require.Equal(t, 1, b.probe.askedFor("unknown1@gmail.com"))
	require.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, "safe2@gmail.com").State)

	evPauseGroup(b, domain.EmailValidationGroupGmail, true)
	// Long past the retry time: nobody is asked while the group is paused.
	b.clock.Advance(2 * time.Hour)
	b.run(10, 5*time.Minute, nil)
	assert.Equal(t, 1, b.probe.askedFor("unknown1@gmail.com"), "the retry waits for the unpause")
	state, attempts, _, _, _ := b.rowRaw(res.JobID, "unknown1@gmail.com")
	assert.Equal(t, domain.EmailValidationRowRetry, state)
	assert.Equal(t, 1, attempts, "the try is kept")

	evPauseGroup(b, domain.EmailValidationGroupGmail, false)
	b.run(60, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
	// The one retry, then the group's policy (rejected as unknown at Gmail), and the people behind
	// it in file order.
	state, attempts, _, _, code := b.rowRaw(res.JobID, "unknown1@gmail.com")
	assert.Equal(t, domain.EmailValidationRowRejected, state)
	assert.Equal(t, domain.EmailValidationReasonUnknown, code)
	assert.Equal(t, 2, attempts)
	assert.Equal(t, 2, b.probe.askedFor("unknown1@gmail.com"))
	b.probe.mu.Lock()
	var order []string
	seen := map[string]bool{}
	for _, a := range b.probe.asked {
		if !seen[a.email] {
			seen[a.email] = true
			order = append(order, a.email)
		}
	}
	b.probe.mu.Unlock()
	assert.Equal(t, []string{"unknown1@gmail.com", "safe1@gmail.com", "safe2@gmail.com"}, order, "asked in file order")
	evCountsAreTheRowsOwn(b, res.JobID)
}

// Paused wins over off: with the method off AND the group paused nobody is added as not checked,
// whatever the off grace says - also when the pause comes within the five minutes, and with people
// staged and waiting at the switch. Off alone does add them, after the five minutes.
func TestEmailValidationPause_PausedWinsOverOff(t *testing.T) {
	// The browser method is asked through the web lane, whose answers the fixture serves for the
	// msbrowser* addresses.
	waitingAndStaged := func(b *evBed, jobID string) {
		b.t.Helper()
		// Stop in the pass that asked the first address, before the one behind it is asked.
		b.run(10, 30*time.Second, func() bool { return b.probe.askedFor("msbrowser1@hotmail.com") == 1 })
		require.Equal(t, domain.EmailValidationRowWaiting, b.rowState(jobID, "msbrowser2@hotmail.com").State, "%s", b.log.text())
		_, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, JobID: jobID,
			Contacts: []*domain.Contact{{Email: "msbrowser4@hotmail.com"}, {Email: "msbrowser5@hotmail.com"}}})
		require.NoError(b.t, err)
	}

	t.Run("off and paused together, people staged and waiting", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		res := b.upload("off and paused", "msbrowser1@hotmail.com", "msbrowser2@hotmail.com", "msbrowser3@hotmail.com")
		waitingAndStaged(b, res.JobID)
		evSetMicrosoft(b, domain.EmailValidationMethodOff)
		evPauseGroup(b, domain.EmailValidationGroupMicrosoft, true)
		b.run(40, 10*time.Minute, nil)
		for _, email := range []string{"msbrowser2@hotmail.com", "msbrowser3@hotmail.com", "msbrowser4@hotmail.com", "msbrowser5@hotmail.com"} {
			row := b.rowState(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowWaiting, row.State, email)
			assert.NotEqual(t, domain.EmailValidationResultNotChecked, row.Result, email)
		}
		assert.Zero(t, b.job(res.JobID).NotChecked, "nobody added, however long the off lasts")
		// People staged long after the off began wait like the rest: the rules stage adds nobody
		// of a paused group, however old the off is.
		_, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, JobID: res.JobID,
			Contacts: []*domain.Contact{{Email: "msbrowser6@hotmail.com"}, {Email: "msbrowser7@hotmail.com"}}})
		require.NoError(t, err)
		b.run(2, time.Minute, nil)
		for _, email := range []string{"msbrowser6@hotmail.com", "msbrowser7@hotmail.com"} {
			row := b.rowState(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowWaiting, row.State, "%s waits, staged long after the off began", email)
			assert.NotEqual(t, domain.EmailValidationResultNotChecked, row.Result, email)
		}
		assert.Zero(t, b.job(res.JobID).NotChecked, "still nobody added")
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		assert.Equal(t, domain.EmailValidationWaitingProviderPaused, status.Job.WaitingReason)
		// And unpausing (with the method off) lets the off take over after its own five minutes.
		evPauseGroup(b, domain.EmailValidationGroupMicrosoft, false)
		b.run(40, time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
		assert.Equal(t, 6, b.job(res.JobID).Counts().NotChecked)
		evCountsAreTheRowsOwn(b, res.JobID)
	})

	t.Run("paused within the five minutes", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		res := b.upload("paused in the grace", "msbrowser1@hotmail.com", "msbrowser2@hotmail.com", "msbrowser3@hotmail.com")
		waitingAndStaged(b, res.JobID)
		evSetMicrosoft(b, domain.EmailValidationMethodOff)
		b.run(2, time.Minute, nil) // within the five minutes
		evPauseGroup(b, domain.EmailValidationGroupMicrosoft, true)
		b.run(40, 10*time.Minute, nil)
		for _, email := range []string{"msbrowser2@hotmail.com", "msbrowser3@hotmail.com", "msbrowser4@hotmail.com", "msbrowser5@hotmail.com"} {
			assert.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, email).State, email)
		}
		assert.Zero(t, b.job(res.JobID).NotChecked, "nobody added, also long after the five minutes")
	})

	t.Run("off alone does add them", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		res := b.upload("off alone", "msbrowser1@hotmail.com", "msbrowser2@hotmail.com", "msbrowser3@hotmail.com")
		waitingAndStaged(b, res.JobID)
		evSetMicrosoft(b, domain.EmailValidationMethodOff)
		b.run(40, time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
		assert.Equal(t, 4, b.job(res.JobID).Counts().NotChecked)
		for _, email := range []string{"msbrowser2@hotmail.com", "msbrowser4@hotmail.com"} {
			assert.Equal(t, domain.EmailValidationResultNotChecked, b.rowState(res.JobID, email).Result, email)
		}
		evCountsAreTheRowsOwn(b, res.JobID)
	})
}

// The five minutes of the off grace hold for EVERYONE: until the provider has been off for five
// minutes the rules stage sends its people to waiting (a slip of the switch adds nobody in a
// minute), and the reroute adds them afterwards. Off and on again within the five minutes: the
// waiting people are checked after all, staged people included, and nobody was added unchecked.
func TestEmailValidationPause_OffAndOnAgainWithinFiveMinutes(t *testing.T) {
	b := newEvBed(t, "UTC", evMicrosoftSMTP())
	res := b.upload("slip", "ms1@hotmail.com", "ms2@hotmail.com", "ms3@hotmail.com")
	// Stop in the pass that asked the first address, before the one behind it is asked.
	b.run(10, 30*time.Second, func() bool { return b.probe.askedFor("ms1@hotmail.com") == 1 })
	require.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, "ms2@hotmail.com").State)

	evSetMicrosoft(b, domain.EmailValidationMethodOff)
	// People staged while it is off, within the five minutes.
	_, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, JobID: res.JobID,
		Contacts: []*domain.Contact{{Email: "ms4@hotmail.com"}, {Email: "ms5@hotmail.com"}}})
	require.NoError(t, err)
	b.run(4, time.Minute, nil) // four minutes: still inside the grace
	for _, email := range []string{"ms2@hotmail.com", "ms3@hotmail.com", "ms4@hotmail.com", "ms5@hotmail.com"} {
		assert.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, email).State, "%s waits, nobody added", email)
	}
	evSetMicrosoft(b, domain.EmailValidationMethodSMTP)
	b.run(80, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
	assert.Zero(t, b.job(res.JobID).Counts().NotChecked, "nobody was added unchecked")
	for _, email := range []string{"ms2@hotmail.com", "ms3@hotmail.com", "ms4@hotmail.com", "ms5@hotmail.com"} {
		row := b.rowState(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowPassed, row.State, email)
		assert.Equal(t, domain.EmailValidationResultSafe, row.Result, email)
		assert.Equal(t, 1, b.probe.askedFor(email), "%s was checked after all", email)
	}
	evCountsAreTheRowsOwn(b, res.JobID)
}

// A provider that has been off for longer adds its staged people directly, as today: the pass that
// runs the rules on them decides them, they never wait.
func TestEmailValidationPause_OffForLongerAddsStagedPeopleDirectly(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings()) // Microsoft ships off
	b.run(1, time.Second, nil)                   // the worker learns the routes
	b.clock.Advance(10 * time.Minute)
	res := b.upload("long off", "ms1@hotmail.com", "ms2@hotmail.com")
	b.run(1, time.Second, nil) // one pass: the rules stage alone decides them
	job := b.job(res.JobID)
	require.Equal(t, domain.EmailValidationJobFinished, job.State, "%+v", job.Counts())
	assert.Equal(t, 2, job.Counts().NotChecked)
	for _, email := range []string{"ms1@hotmail.com", "ms2@hotmail.com"} {
		row := b.rowState(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowPassed, row.State, email)
		assert.Equal(t, domain.EmailValidationResultNotChecked, row.Result, email)
	}
	assert.Zero(t, b.probe.count())
	evCountsAreTheRowsOwn(b, res.JobID)
}

// An upload started while the provider has long been off behaves as today, also right after a
// restart of the server: the new worker counts its own five minutes from its own first pass, and
// at most five minutes later the people are added.
func TestEmailValidationPause_OffSinceBeforeBehavesAsTodayAlsoAfterARestart(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings()) // Microsoft ships off
	res := b.upload("restart", "ms1@hotmail.com", "ms2@hotmail.com")
	// The server starts: within the five minutes after the start the staged people wait.
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	for _, email := range []string{"ms1@hotmail.com", "ms2@hotmail.com"} {
		assert.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, email).State, email)
	}
	b.clock.Advance(10 * time.Minute)
	// A restart: a new worker, its own memory empty.
	restarted := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	restarted.SetClock(b.clock.Now)
	restarted.ProcessWorkspace(b.ctx, b.ws)
	for _, email := range []string{"ms1@hotmail.com", "ms2@hotmail.com"} {
		assert.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, email).State, "the restarted worker counts its own five minutes")
	}
	b.clock.Advance(6 * time.Minute)
	restarted.ProcessWorkspace(b.ctx, b.ws)
	job := b.job(res.JobID)
	require.Equal(t, domain.EmailValidationJobFinished, job.State, "%+v", job.Counts())
	assert.Equal(t, 2, job.Counts().NotChecked)
	assert.Zero(t, b.probe.count())
	evCountsAreTheRowsOwn(b, res.JobID)
}

// Switched off while the upload (the job) is paused: nobody is added until it is resumed, and a
// resumed job triggers the matching of its waiting rows at the next pass - not at the reroute's
// own ten-minute interval.
func TestEmailValidationPause_SwitchedOffWhileTheJobIsPaused(t *testing.T) {
	b := newEvBed(t, "UTC", evMicrosoftSMTP())
	res := b.upload("job paused", "ms1@hotmail.com", "ms2@hotmail.com", "ms3@hotmail.com")
	// Stop in the pass that asked the first address, before the ones behind it are asked.
	b.run(10, 30*time.Second, func() bool { return b.probe.askedFor("ms1@hotmail.com") == 1 })
	require.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, "ms2@hotmail.com").State)
	require.NoError(t, b.svc.PauseJob(b.ctx, evWS, res.JobID))
	evSetMicrosoft(b, domain.EmailValidationMethodOff)
	b.clock.Advance(10 * time.Minute)
	// The off grace is long over, but a paused job is not worked on: nobody is added.
	b.run(10, time.Minute, nil)
	for _, email := range []string{"ms2@hotmail.com", "ms3@hotmail.com"} {
		assert.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, email).State, email)
	}
	assert.Zero(t, b.job(res.JobID).NotChecked)

	// The resumed job is answered at the next pass.
	require.NoError(t, b.svc.ResumeJob(b.ctx, evWS, res.JobID))
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	job := b.job(res.JobID)
	assert.Equal(t, 2, job.NotChecked, "added in the first pass after the resume")
	for _, email := range []string{"ms2@hotmail.com", "ms3@hotmail.com"} {
		assert.Equal(t, domain.EmailValidationResultNotChecked, b.rowState(res.JobID, email).Result, email)
	}
	b.run(10, time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
	evCountsAreTheRowsOwn(b, res.JobID)
}

// Cancel works on the people of a paused group as on any waiting row: the job ends, what was
// inserted stays, the rest is cancelled.
func TestEmailValidationPause_CancelWorksOnTheWaitingPeopleOfAPausedGroup(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("cancel", "g1@gmail.com", "g2@gmail.com", "ok1@example.test")
	evPauseGroup(b, domain.EmailValidationGroupGmail, true)
	b.run(40, 30*time.Second, func() bool {
		return b.rowState(res.JobID, "ok1@example.test").State == domain.EmailValidationRowPassed
	})
	require.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, "g1@gmail.com").State)
	assert.Zero(t, b.probe.askedFor("g1@gmail.com"))

	require.NoError(t, b.svc.CancelJob(b.ctx, evWS, res.JobID))
	b.run(5, 30*time.Second, nil)
	job := b.job(res.JobID)
	assert.Equal(t, domain.EmailValidationJobCancelled, job.State)
	counts := job.Counts()
	assert.Equal(t, 2, counts.Cancelled)
	assert.Equal(t, 1, counts.Inserted)
	assert.Equal(t, []string{"ok1@example.test"}, b.importer.emails())
	assert.Zero(t, b.probe.askedFor("g1@gmail.com"), "never asked, also not by the cancel")
	evCountsAreTheRowsOwn(b, res.JobID)
}

// waiting_by_group on the status block: the people of every running AND paused upload not decided
// yet (staged, waiting, retry), whatever the group's method or pause; a check adds nobody.
func TestEmailValidationStatus_WaitingByGroupCountsTheUploads(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	first := b.upload("first", "unknown1@gmail.com", "safe1@gmail.com", "ok1@example.test")
	second := b.upload("second", "b1@gmail.com", "b2@gmail.com")
	require.NoError(t, b.svc.PauseJob(b.ctx, evWS, second.JobID)) // a paused upload's people count too
	checked := b.check("a check adds nobody", "c1@gmail.com", "c2@yahoo.com")

	b.run(40, 30*time.Second, func() bool {
		state, attempts, _, _, _ := b.rowRaw(first.JobID, "unknown1@gmail.com")
		return state == domain.EmailValidationRowRetry && attempts == 1 &&
			b.rowState(first.JobID, "safe1@gmail.com").State == domain.EmailValidationRowPassed &&
			b.rowState(first.JobID, "ok1@example.test").State == domain.EmailValidationRowPassed
	})

	block, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	// The first job's retrying person and the second job's two staged people, all Gmail.
	assert.Equal(t, map[string]int{
		domain.EmailValidationGroupGmail:     3,
		domain.EmailValidationGroupApple:     0,
		domain.EmailValidationGroupMicrosoft: 0,
		domain.EmailValidationGroupYahoo:     0,
		domain.EmailValidationGroupOther:     0,
	}, block.WaitingByGroup)
	_ = checked
}

// The 1,000-row run with a pause and an unpause of one group: the other group goes on while the
// one is paused, nobody of the paused group is asked or added meanwhile, and after the unpause
// the whole file ends decided, the counters exactly the rows' own.
func TestEmailValidationPause_ThousandRowsWithAPauseAndAnUnpause(t *testing.T) {
	sixty := 60
	settings := defaultEvSettings()
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{
		domain.EmailValidationGroupGmail: {PacePerMinute: sixty},
		domain.EmailValidationGroupOther: {PacePerMinute: sixty},
	}
	b := newEvBed(t, "UTC", settings)
	hook := b.realContacts()

	const gmailRows, otherRows = 500, 500
	contacts := make([]*domain.Contact, 0, gmailRows+otherRows)
	for i := 0; i < gmailRows; i++ {
		contacts = append(contacts, &domain.Contact{Email: fmt.Sprintf("safe%04d@gmail.com", i)})
	}
	for i := 0; i < otherRows; i++ {
		contacts = append(contacts, &domain.Contact{Email: fmt.Sprintf("risky%04d@example.test", i)})
	}
	res := b.stage(service.VerifiedStageInput{Name: "thousand", ListIDs: []string{"newsletter"}, Contacts: contacts})
	require.Equal(t, gmailRows+otherRows, res.NewRows)

	paused, asksWhilePaused := false, 0
	for pass := 0; pass < 6000 && b.job(res.JobID).State != domain.EmailValidationJobFinished; pass++ {
		if !paused && b.probe.count() >= 200 {
			evPauseGroup(b, domain.EmailValidationGroupGmail, true)
			paused = true
		} else if paused && b.probe.count() >= 500 {
			evPauseGroup(b, domain.EmailValidationGroupGmail, false)
			paused = false
		}
		before := b.probe.count()
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		if paused {
			b.probe.mu.Lock()
			for _, a := range b.probe.asked[before:] {
				if a.email != domain.EmailValidationTestAddress {
					assert.NotContains(t, a.email, "@gmail.com", "no Gmail address asked while the group is paused")
				}
			}
			b.probe.mu.Unlock()
			asksWhilePaused += b.probe.count() - before
		}
		b.clock.Advance(15 * time.Second)
	}
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
	assert.Greater(t, asksWhilePaused, 0, "the other group went on while Gmail was paused")

	job := b.job(res.JobID)
	counts := job.Counts()
	assert.Equal(t, gmailRows+otherRows, counts.Total)
	assert.Zero(t, counts.NotChecked, "nobody of the paused group was added")
	assert.Equal(t, gmailRows, counts.PassedSafe)
	assert.Equal(t, otherRows, counts.PassedRisky)
	evCountsAreTheRowsOwn(b, res.JobID)
	assertJobIdentity(t, b, res.JobID)
	var contactsWritten int
	require.NoError(t, b.db.QueryRow(`SELECT COUNT(*) FROM contacts`).Scan(&contactsWritten))
	assert.Equal(t, gmailRows+otherRows, contactsWritten, "every row that passed was written, through the real import")
	_ = hook
}

// The Yahoo group: aol.com, aim.com, ymail.com and yahoo.com.au by name, a domain whose MX is
// under yahoodns.net by its mail server (btinternet.com) - also a person staged under "other",
// whose group the rules stage changes when it looks up the mail server. They all end as not
// checked, never as risky or rejected, and are never asked.
func TestEmailValidationYahooGroupIsNeverAsked(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings()) // Yahoo ships off
	res := b.upload("yahoo group", "y1@aol.com", "y2@aim.com", "y3@ymail.com", "y4@yahoo.com.au",
		"y5@btinternet.com", "y6@regroup.example")
	b.run(40, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
	for _, email := range []string{"y1@aol.com", "y2@aim.com", "y3@ymail.com", "y4@yahoo.com.au", "y5@btinternet.com", "y6@regroup.example"} {
		row := b.rowState(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowPassed, row.State, email)
		assert.Equal(t, domain.EmailValidationResultNotChecked, row.Result, email)
		assert.Equal(t, domain.EmailValidationReasonNotChecked, row.ReasonCode, email)
		assert.Equal(t, "We can't check Yahoo mailboxes", row.Reason, email)
		assert.Equal(t, domain.EmailValidationGroupYahoo, row.ProviderGroup, "%s is Yahoo (by name or by its mail server)", email)
		assert.Zero(t, b.probe.askedFor(email), "%s was never asked", email)
	}
	assert.Equal(t, 6, b.job(res.JobID).Counts().NotChecked)
	evCountsAreTheRowsOwn(b, res.JobID)
}

// The control inbox is asked whatever its provider's pause says (like D14): the trust guard of an
// "invalid" answer at another group asks it although its own group's checks are stopped.
func TestEmailValidationPause_TheControlInboxIsAskedWhateverItsProvidersPauseSays(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	evPauseGroup(b, domain.EmailValidationGroupGmail, true) // the control address is a Gmail inbox
	res := b.upload("control while paused", "invalid1@example.test")
	b.run(10, 30*time.Second, nil)
	assert.GreaterOrEqual(t, b.probe.askedFor(domain.EmailValidationTestAddress), 1,
		"the control inbox was asked although its group is paused")
	row := b.rowState(res.JobID, "invalid1@example.test")
	assert.Equal(t, domain.EmailValidationRowRejected, row.State, "the guard held: the invalid was acted on")
	assert.Zero(t, b.probe.askedFor("nothing-else@gmail.com"), "no Gmail row was asked")
}

// The rows of a job can be read by result too: everyone who passed a check, and everyone nobody checked,
// though both end in the state passed.
func TestEmailValidationRows_FilteredByResult(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.run(1, time.Second, nil)
	b.clock.Advance(10 * time.Minute) // Yahoo has long been off
	res := b.check("a list", "safe1@gmail.com", "risky1@example.test", "invalid1@example.test", "someone@yahoo.com")
	b.run(40, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	read := func(states, results []string) []string {
		t.Helper()
		rows, err := b.svc.JobRows(b.ctx, evWS, res.JobID, 0, 100, states, results)
		require.NoError(t, err)
		emails := []string{}
		for _, row := range rows {
			emails = append(emails, row.Email)
		}
		return emails
	}
	passed := []string{domain.EmailValidationRowPassed}
	assert.Equal(t, []string{"safe1@gmail.com", "risky1@example.test", "someone@yahoo.com"}, read(passed, nil), "the state alone holds both")
	assert.Equal(t, []string{"safe1@gmail.com", "risky1@example.test"}, read(passed, []string{"safe", "risky", "delivered"}))
	assert.Equal(t, []string{"someone@yahoo.com"}, read(nil, []string{"not_checked"}))
	assert.Len(t, read(nil, nil), 4)
}
