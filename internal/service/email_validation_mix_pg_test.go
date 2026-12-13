package service_test

// People without a mailbox check join an upload's lists mixed in with the checked ones (Adrian, 12 Dec
// 2026: "throttle yahoo entries into lists at the same rate as the rest so its mixed in"). Real
// PostgreSQL, the worker with its clock set, the checker a local server.

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mixFile is checked people (one in six of them invalid) and yahoo ones, shuffled the same way every time.
func mixFile(checked, yahoo int) []string {
	var out []string
	for i := 0; i < checked; i++ {
		if i%6 == 5 {
			out = append(out, fmt.Sprintf("invalid%d@example.test", i))
		} else {
			out = append(out, fmt.Sprintf("safe%d@example.test", i))
		}
	}
	for i := 0; i < yahoo; i++ {
		out = append(out, fmt.Sprintf("qa%d@yahoo.com", i))
	}
	rand.New(rand.NewSource(7)).Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func msFine(from, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("msbrowser%d@hotmail.com", from+i)
	}
	return out
}

func yahooOf(emails []string) []string {
	var out []string
	for _, e := range emails {
		if strings.HasSuffix(e, "@yahoo.com") {
			out = append(out, e)
		}
	}
	return out
}

// decidedByCheck is how many people of the job a mailbox check has decided, read from the rows.
func (b *evBed) decidedByCheck(jobID string) int {
	return b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND stage = 'probe' AND state IN ('approved', 'passed', 'rejected')`, jobID)
}

func TestMix_YahooJoinsAtThePaceOfTheCheckedPeople(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	const checked, yahoo = 60, 12
	file := mixFile(checked, yahoo)
	b.run(1, 6*time.Minute, nil) // Yahoo has been off for longer than the grace
	res := b.upload("like his file", file...)

	half, inOrder := 0, yahooOf(file)
	for i := 0; i < 3000 && b.job(res.JobID).State != domain.EmailValidationJobFinished; i++ {
		before := b.decidedByCheck(res.JobID)
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		joined, decided := len(yahooOf(b.importer.emails())), b.decidedByCheck(res.JobID)
		require.LessOrEqual(t, joined*checked, yahoo*max(before, decided), "%d Yahoo people after %d decided", joined, decided)
		job := b.job(res.JobID)
		if i == 1 {
			assert.Equal(t, yahoo, job.ReadyUnchecked, "ready, and none has joined")
			assert.Zero(t, joined)
			status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
			require.NoError(t, err)
			assert.Equal(t, yahoo, status.Job.ReadyUnchecked)
			assert.LessOrEqual(t, status.Job.Counts.Inserted, decided, "only checked people are in")
		}
		assert.Equal(t, job.Total, job.Counts().Sum(), "everybody is in exactly one count")
		if decided == checked/2 {
			half = joined
			assert.ElementsMatch(t, inOrder[:joined], yahooOf(b.importer.emails()), "in the file's order")
		}
		if i%40 == 39 { // a restart of the server changes nothing
			b.worker = service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
			b.worker.SetClock(b.clock.Now)
		}
		b.clock.Advance(16 * time.Second)
	}
	job := b.job(res.JobID)
	require.Equal(t, domain.EmailValidationJobFinished, job.State, "%+v %s", job.Counts(), b.log.text())
	assert.InDelta(t, yahoo/2, half, 1, "half of them at half way")
	assert.Zero(t, job.ReadyUnchecked)
	assert.ElementsMatch(t, inOrder, yahooOf(b.importer.emails()), "every one of them once")
}

func TestMix_AFileNobodyCanCheckJoinsAtOnce(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.run(1, 6*time.Minute, nil)
	res := b.upload("yahoo only", "a1@yahoo.com", "a2@yahoo.com", "a3@yahoo.com")
	b.run(2, time.Second, nil)
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
	assert.Len(t, b.importer.emails(), 3)
}

// Microsoft stands still, paused by hand or because its checks stopped themselves: the others and Yahoo go
// on without it. With nobody else left the rest of Yahoo joins; when Microsoft goes on nobody joins twice.
func TestMix_AProviderThatStandsStillHoldsNobodyBack(t *testing.T) {
	paused := false
	for name, still := range map[string]func(b *evBed, on bool){
		"paused by hand": func(_ *evBed, on bool) { paused = on },
		"stopped itself": func(b *evBed, on bool) {
			b.exec(`INSERT INTO email_validation_state (id) VALUES (1) ON CONFLICT DO NOTHING`)
			b.exec(`UPDATE email_validation_state SET web_stopped = $1, web_stopped_at = $2`, on, b.clock.Now())
		},
	} {
		t.Run(name, func(t *testing.T) {
			paused = false
			b := newEvBed(t, "UTC", evBrowserSettings())
			b.ws.Integrations[0].EmailValidationSettings.Groups[domain.EmailValidationGroupMicrosoft].Paused = &paused
			b.run(1, 6*time.Minute, nil)
			still(b, true)
			res := b.upload("with microsoft", append(mixFile(12, 6), msFine(1, 30)...)...)
			b.run(400, 16*time.Second, func() bool { return len(yahooOf(b.importer.emails())) == 6 })
			assert.Len(t, yahooOf(b.importer.emails()), 6, "%+v", b.job(res.JobID).Counts())
			assert.Equal(t, 12, b.decidedByCheck(res.JobID))
			assert.Equal(t, domain.EmailValidationJobRunning, b.job(res.JobID).State)
			still(b, false)
			b.run(400, 31*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
			require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
			assert.Len(t, yahooOf(b.importer.emails()), 6, "once each")
			assert.Len(t, b.importer.emails(), 10+6+30)
		})
	}
}

// Nobody has been checked and everybody who could be stands still: Yahoo would be all there is on the
// list, and adding people cannot be undone.
func TestMix_NobodyJoinsBeforeAnybodyIsChecked(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	b.run(1, 6*time.Minute, nil)
	paused := true
	microsoft := b.ws.Integrations[0].EmailValidationSettings.Groups[domain.EmailValidationGroupMicrosoft]
	microsoft.Paused = &paused
	res := b.upload("microsoft and yahoo", append(msFine(1, 4), "a1@yahoo.com", "a2@yahoo.com")...)
	b.run(20, 31*time.Second, nil)
	assert.Empty(t, b.importer.emails())
	assert.Equal(t, 2, b.job(res.JobID).ReadyUnchecked)
	paused = false
	b.run(100, 31*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Len(t, b.importer.emails(), 6)
}

// A paused import adds nobody; a cancelled one drops the people who were ready, and its counts and the
// day's say so.
func TestMix_PausedAndCancelled(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.run(1, 6*time.Minute, nil)
	res := b.upload("stopped halfway", mixFile(24, 8)...)
	b.run(400, 16*time.Second, func() bool { return len(yahooOf(b.importer.emails())) == 3 })
	require.Len(t, yahooOf(b.importer.emails()), 3)
	require.NoError(t, b.svc.PauseJob(b.ctx, evWS, res.JobID))
	b.run(30, 31*time.Second, nil)
	assert.Len(t, yahooOf(b.importer.emails()), 3, "paused")
	assert.Equal(t, 5, b.job(res.JobID).ReadyUnchecked)

	require.NoError(t, b.svc.CancelJob(b.ctx, evWS, res.JobID))
	b.run(30, 31*time.Second, nil)
	assert.Len(t, yahooOf(b.importer.emails()), 3, "cancelled: the others don't join")
	job := b.job(res.JobID)
	assert.Equal(t, 3, job.NotChecked)
	assert.Zero(t, job.Approved)
	assert.Equal(t, job.Total, job.Counts().Sum())
	recounted, err := b.repo.RecountJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, recounted.Counts(), job.Counts())
	assert.Equal(t, 3, b.count(`SELECT SUM(n) FROM email_validation_daily WHERE outcome = 'not_checked' AND kind = 'upload'`))
}
