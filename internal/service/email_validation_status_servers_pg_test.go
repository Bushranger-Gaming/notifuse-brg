package service_test

// The status of several checker servers (part 2): the overall numbers are the numbers of all servers together, every server has its entry
// (what it is, whether it can ask and why not, its own numbers, its stopped lanes, its controls, its people who wait for it), the split of
// the checks of today per provider and server is judged on starts with the answers beside it, and a server that is ahead shows whom it waits
// for. No secret and no endpoint path beyond the host is in any of it.

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The status of every server while a job runs: both ask, one refuses some people, and the entry of
// each says what it did today and who waits for it.
func TestServers_TheStatusOfEveryServer(t *testing.T) {
	b := newMailBed(t, 2)
	b.answers(2, dualAnswers("mmrefused"))
	job := b.upload("mixed", append([]string{"dual1@hotmail.com", "dual2@hotmail.com"}, mailFile("mmsafe", "hotmail.com", 1, 6)...)...)
	b.runAll(job.JobID, 400, 20*time.Second, func() bool {
		return b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND email LIKE 'dual%' AND reason_code = 'ms_invalid_waiting'`, job.JobID) >= 2
	})
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.Len(t, status.Servers, 2)

	first, second := status.Servers[0], status.Servers[1]
	assert.Equal(t, 1, first.ID)
	assert.Equal(t, 2, second.ID)
	assert.Equal(t, "Checker 2", second.Name)
	for _, entry := range status.Servers {
		assert.True(t, entry.On, "both are switched on")
		assert.True(t, entry.CanAsk, "both can ask\n%s", b.log.text())
		assert.Empty(t, entry.WhyNot)
		assert.NotEmpty(t, entry.ProbeIP, "the block lists are asked about each server's own address")
		assert.False(t, strings.Contains(entry.ProbeIP, " "))
	}
	// The overall numbers are the numbers of all servers together; with one server they are what they always were.
	assert.Greater(t, status.ProbesToday, 0)
	assert.Equal(t, first.ChecksToday+second.ChecksToday, status.ProbesToday, "the probes of today are the sum")
	assert.Equal(t, (first.ChecksPerMinute+second.ChecksPerMinute)*24*60, status.DailyCapacity, "the capacity is the sum of the switched-on servers")
	assert.Equal(t, first.ChecksPerMinute+second.ChecksPerMinute, status.PacePerMinute)
	// The people who wait for an answer of exactly that server; everybody else belongs to no server.
	waitersAtTheRefusal := b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE server = 2 AND reason_code = 'ms_invalid_waiting'`)
	assert.GreaterOrEqual(t, second.WaitingForSecondCheck+b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE COALESCE(first_server, 1) = 2 AND reason_code = 'ms_invalid_once'`),
		waitersAtTheRefusal, "the people server 2 refused wait for its good answer (or were noted by it once it came)")
	assert.Zero(t, first.WaitingForSecondCheck)
	// The split of today per provider and server: starts with the answers beside them.
	require.NotNil(t, second.Providers)
	mail := second.Providers[domain.EmailValidationPaceMicrosoftMail]
	assert.Greater(t, mail.Starts, 0, "server 2 asked")
	assert.Greater(t, mail.Answers, 0, "and its checks about people got answers")
	if second.MicrosoftMailLane != nil {
		assert.False(t, second.MicrosoftMailLane.Stopped, "its lane never stopped")
	}
	// No secret of any server and no endpoint path beyond the host is in the answer.
	encoded, err := json.Marshal(status)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "qa-secret-value")
	assert.NotContains(t, string(encoded), "127.0.0.1")
}

// A server that can not ask says why: switched off, taken out, its address on the block list for
// more than an hour, only failures for an hour, or a fault.
func TestServers_TheStatusOfAServerThatCanNotAsk(t *testing.T) {
	b := newMailBed(t, 2)
	job := b.upload("one person", "mmsafe1@hotmail.com")
	b.runAll(job.JobID, 200, 20*time.Second, b.finished(job.JobID))
	require.Equal(t, domain.EmailValidationJobFinished, b.job(job.JobID).State)

	// Switched off.
	b.switchServer(2, false)
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.Len(t, status.Servers, 2)
	assert.False(t, status.Servers[1].CanAsk)
	assert.Equal(t, "switched off", status.Servers[1].WhyNot)
	assert.False(t, status.Servers[1].On)

	// Taken out: its row stays, its entry says what became of its people.
	b.removeServer(2)
	b.mailSettings()
	status, err = b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.Len(t, status.Servers, 2, "the row it left is still an entry")
	assert.False(t, status.Servers[1].CanAsk)
	assert.Contains(t, status.Servers[1].WhyNot, "taken out of the settings")
	assert.Zero(t, status.Servers[1].WaitingForSecondCheck, "its people were given back")

	// Its address on the block list for more than an hour.
	b2 := newMailBed(t, 2)
	b2.exec(`UPDATE email_validation_state SET ip_listed_at = $1 WHERE id = 2`, b2.clock.Now().Add(-2*time.Hour))
	status, err = b2.svc.Status(b2.ctx, evWS)
	require.NoError(t, err)
	assert.False(t, status.Servers[1].CanAsk)
	assert.Contains(t, status.Servers[1].WhyNot, "block list")
	assert.NotNil(t, status.Servers[1].ListedAt)

	// Only failures for an hour.
	b3 := newMailBed(t, 2)
	// (recorded the way the worker records it: the first failure after the last success is what the hour is counted from)
	require.NoError(t, b3.repo.ForServer(2).RecordProbeResult(b3.ctx, evWS, b3.clock.Now().Add(-2*time.Hour), "the checker refused the token"))
	status, err = b3.svc.Status(b3.ctx, evWS)
	require.NoError(t, err)
	assert.False(t, status.Servers[1].CanAsk)
	assert.Contains(t, status.Servers[1].WhyNot, "only failures")
	assert.Equal(t, "the checker refused the token", status.Servers[1].LastError)

	// A fault.
	b4 := newMailBed(t, 2)
	require.NoError(t, b4.repo.ForServer(2).SetBlocked(b4.ctx, evWS, "an answer came back by a method that was not chosen", b4.clock.Now()))
	status, err = b4.svc.Status(b4.ctx, evWS)
	require.NoError(t, err)
	assert.False(t, status.Servers[1].CanAsk)
	assert.Contains(t, status.Servers[1].WhyNot, "fault")
}

// A server that is 3 or more starts ahead of another on a provider waits for it (R12 shown): the
// entry says whom, per provider, and its own speed of the last hour.
func TestServers_TheStatusShowsWhoWaitsForWhom(t *testing.T) {
	b := newMailBed(t, 2)
	// Both servers started on the mail lane's key within the last hour: server 1 five times, server 2
	// once, and both started something within the last five minutes.
	now := b.clock.Now()
	for i := 0; i < 5; i++ {
		b.exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group, server) VALUES ($1, 'ms_mail', 'microsoft_mail', 1)`, now.Add(-time.Duration(i+1)*time.Minute))
	}
	b.exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group, server) VALUES ($1, 'ms_mail', 'microsoft_mail', 2)`, now.Add(-time.Minute))
	b.exec(`UPDATE email_validation_state SET last_started_at = $1 WHERE id IN (1, 2)`, now)
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.Len(t, status.Servers, 2)
	mail := status.Servers[0].Providers[domain.EmailValidationPaceMicrosoftMail]
	assert.Equal(t, []int{2}, mail.WaitsFor, "server 1 is 4 starts ahead and waits for the other servers on this provider")
	assert.Empty(t, status.Servers[1].Providers[domain.EmailValidationPaceMicrosoftMail].WaitsFor, "the one behind waits for nobody")
	assert.Equal(t, 720, status.Servers[0].AvgSecondsPerCheckLastHour, "five starts in the hour: one every 720 seconds")
	assert.Equal(t, 3600, status.Servers[1].AvgSecondsPerCheckLastHour, "one start in the hour")

	// A server that started nothing for five minutes holds nobody back.
	b.exec(`UPDATE email_validation_state SET last_started_at = $1 WHERE id = 2`, now.Add(-10*time.Minute))
	status, err = b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Empty(t, status.Servers[0].Providers[domain.EmailValidationPaceMicrosoftMail].WaitsFor, "the slow one is not asking: no limit, no waiting")
}

// A job says "waiting because ..." or "stopped" only when NO server can go on (part 2, 13 Dec): one
// server's fault, outage, listed address or stopped lane holds only its own asks back, and the ETA's
// rates are the rates of the servers that can ask added up.
func TestServers_AJobWaitsOnlyWhenNoServerCanGoOn(t *testing.T) {
	b := newMailBed(t, 2)
	job := b.upload("waiting", append(mailFile("mmsafe", "hotmail.com", 1, 4), "dual1@hotmail.com")...)
	// Both servers can ask: the job has an ETA whose rate is both servers' together.
	b.runAll(job.JobID, 2, 20*time.Second, nil)
	view, err := b.svc.GetJob(b.ctx, evWS, job.JobID)
	require.NoError(t, err)
	paces := statusPaces(t, b)
	assert.Empty(t, view.Job.WaitingReason, "both servers can ask: nothing to wait for beyond the work itself\n%s", b.log.text())
	require.NotNil(t, view.Job.ETA)
	assert.Equal(t, int(time.Minute/time.Duration(paces[0]+paces[1]))/int(time.Second), view.Job.ETA.SecondsPerProbe,
		"the ETA's rate is the rate of the servers that can ask, added up")

	// One server blocked by a fault: the other goes on, the job does not wait on the validator.
	require.NoError(t, b.repo.ForServer(1).SetBlocked(b.ctx, evWS, "an answer came back by a method that was not chosen", b.clock.Now()))
	view, err = b.svc.GetJob(b.ctx, evWS, job.JobID)
	require.NoError(t, err)
	assert.NotEqual(t, domain.EmailValidationWaitingValidatorUnreachable, view.Job.WaitingReason, "server 2 goes on")
	require.NotNil(t, view.Job.ETA)
	assert.Equal(t, int(time.Minute/time.Duration(paces[1]))/int(time.Second), view.Job.ETA.SecondsPerProbe, "the rate is the one server's own")

	// Both blocked: no server can go on, the job says why and promises no time.
	require.NoError(t, b.repo.ForServer(2).SetBlocked(b.ctx, evWS, "an answer came back by a method that was not chosen", b.clock.Now()))
	view, err = b.svc.GetJob(b.ctx, evWS, job.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingValidatorUnreachable, view.Job.WaitingReason, "no server can go on")
	assert.Nil(t, view.Job.ETA.FinishAt, "no finish time is promised then")
}

// statusPaces reads the settings' own pace numbers per server.
func statusPaces(t *testing.T, b *multiBed) []int {
	t.Helper()
	entries := b.mailSettings().AllServers()
	out := make([]int, len(entries))
	for i, e := range entries {
		out[i] = e.ChecksPerMinute
	}
	return out
}

// A start by hand names the server (part 2): it starts that server's lane, and nobody else's.
func TestServers_AStartByHandNamesTheServer(t *testing.T) {
	b := newMailBed(t, 2)
	stop, err := b.repo.ForServer(2).StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), domain.EmailValidationMailStopRefusalsText(6), domain.EmailValidationLaneRests{})
	require.NoError(t, err)
	require.True(t, stop.Stopped)
	require.True(t, b.gateOf(2).Mail.Stopped)
	require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers again on this server", domain.EmailValidationLaneMicrosoftMail, 2))
	assert.False(t, b.gateOf(2).Mail.Stopped, "the lane of server 2 was started by hand")
	assert.False(t, b.gateOf(1).Mail.Stopped, "server 1's lane is nobody else's to start")
	// A server that is not in the settings is refused, with the words of the list.
	err = b.svc.RestartMicrosoftLane(b.ctx, evWS, "there is no such server", domain.EmailValidationLaneMicrosoftMail, 9)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "there is no server 9")
}
