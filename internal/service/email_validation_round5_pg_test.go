package service_test

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// evFlaky is a validator endpoint that can be taken down and brought back at the SAME address
// (the cache of the reachability answer is keyed by the address, so a moved endpoint hides the
// fault this is meant to show).
type evFlaky struct {
	server *httptest.Server
	down   int32
}

func newEvFlaky(t *testing.T, target string) *evFlaky {
	t.Helper()
	to, err := url.Parse(target)
	require.NoError(t, err)
	proxy := httputil.NewSingleHostReverseProxy(to)
	f := &evFlaky{down: 1}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.LoadInt32(&f.down) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *evFlaky) setUp(up bool) {
	if up {
		atomic.StoreInt32(&f.down, 0)
	} else {
		atomic.StoreInt32(&f.down, 1)
	}
}

// evFlakyBed is a bed whose validator is down, with an upload whose rows passed the rules and
// wait for a probe, and one failed status check cached.
func evFlakyBed(t *testing.T) (*evBed, *evFlaky, string) {
	t.Helper()
	// The flaky endpoint needs the probe's address, which the bed makes: build the bed on a
	// placeholder, then point the integration at the flaky endpoint before anything is asked.
	b := newEvBed(t, "UTC", defaultEvSettings())
	flaky := newEvFlaky(t, b.probe.server.URL)
	b.ws.Integrations[0].EmailValidationSettings.EndpointURL = flaky.server.URL
	b.svc.SetClock(b.clock.Now)
	b.svc.SetTestAddress("safe1@example.test")
	res := b.upload("flaky", "safe1@example.test", "safe2@example.test", "safe3@example.test", "safe4@example.test")
	b.run(8, 20*time.Second, nil)
	require.Equal(t, 4, b.job(res.JobID).Waiting, "the rows passed the rules and wait for a probe")
	_, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	require.Equal(t, domain.EmailValidationWaitingValidatorUnreachable, status.Job.WaitingReason)
	return b, flaky, res.JobID
}

// C1: a successful Test connection clears "not reachable" at once, in the job page and in the
// status, not when the cached failure is fifteen minutes old.
func TestEmailValidation_ATestConnectionThatWorksClearsUnreachableAtOnce(t *testing.T) {
	b, flaky, jobID := evFlakyBed(t)
	flaky.setUp(true)
	b.clock.Advance(time.Minute)

	result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1"})
	require.NoError(t, err)
	require.True(t, result.Reachable)

	status, err := b.svc.GetJob(b.ctx, evWS, jobID)
	require.NoError(t, err)
	assert.Empty(t, status.Job.WaitingReason, "the job no longer waits for an unreachable validator")
	require.NotNil(t, status.Validator.Reachable)
	assert.True(t, *status.Validator.Reachable)
	assert.Empty(t, status.Validator.LastError)

	full, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.NotNil(t, full.Reachable)
	assert.True(t, *full.Reachable, "the status block drops its cached failure too")
	assert.Empty(t, full.ReachableError)
}

// C1: the worker is not held by the cached failure: once the validator answers again it asks the
// next pass, at the pace the integration sets (a minute or less), and its first success clears the
// label at once. Only the label ever waited on the 15 minutes.
func TestEmailValidation_TheWorkerAsksAgainAtTheIntegrationsPaceAndItsSuccessClearsTheLabel(t *testing.T) {
	b, flaky, jobID := evFlakyBed(t)
	flaky.setUp(true)
	// A person can no longer use the gate's burst: the first thing the probe sees once the validator is back is the control inbox (wanted since the down
	// phase), which is no answer about a row and leaves the label as it was; the person follows one pass later and his success clears it. So the test
	// waits for the first person asked, not for the first request.
	people := func() int { return len(b.asked(func(a evAsk) bool { return a.kind == "" })) }
	asked := people()
	start := b.clock.Now()

	var firstAsk time.Time
	for i := 0; i < 6 && firstAsk.IsZero(); i++ {
		b.clock.Advance(20 * time.Second)
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		if people() > asked {
			firstAsk = b.clock.Now()
		}
	}
	require.False(t, firstAsk.IsZero(), "the worker asked a person again within two minutes")
	assert.Less(t, firstAsk.Sub(start), 5*time.Minute, "far inside the 15 minutes of the cache")

	status, err := b.svc.GetJob(b.ctx, evWS, jobID)
	require.NoError(t, err)
	assert.Empty(t, status.Job.WaitingReason, "a success of the worker clears the label at once")
	require.NotNil(t, status.Validator.Reachable)
	assert.True(t, *status.Validator.Reachable)
}

// C2: a row waiting for its retry is in the live feed, in state retry, stamped with the time of
// its first try, and the feed reads newest activity first.
func TestEmailValidation_TheLiveFeedHoldsRowsWaitingForTheirRetry(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.probe.takes = 0 // the row is stamped with the time of its try: the check takes none of the clock here
	res := b.upload("retrying", "safe1@example.test", "unknown1@example.test", "safe2@example.test")
	b.run(20, 20*time.Second, func() bool {
		return b.rowState(res.JobID, "safe2@example.test").State == domain.EmailValidationRowPassed
	})
	require.Equal(t, domain.EmailValidationRowRetry, b.rowState(res.JobID, "unknown1@example.test").State)

	feed, err := b.svc.Feed(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	require.Len(t, feed, 3)
	byEmail := map[string]domain.EmailValidationFeedEntry{}
	for _, e := range feed {
		byEmail[e.Email] = e
	}
	retry := byEmail["unknown1@example.test"]
	assert.Equal(t, domain.EmailValidationRowRetry, retry.State)
	require.NotNil(t, retry.CheckedAt, "the time of the first try")
	firstTry, ok := b.probe.ask("unknown1@example.test")
	require.True(t, ok)
	assert.True(t, retry.CheckedAt.Equal(firstTry.at), "stamped with the first try: %v vs %v", retry.CheckedAt, firstTry.at)
	for i := 1; i < len(feed); i++ {
		assert.False(t, feed[i].CheckedAt.After(*feed[i-1].CheckedAt), "newest activity first")
	}
	assert.True(t, feed[0].CheckedAt.After(*retry.CheckedAt) || feed[0].Email == retry.Email)

	// The retry decides the row: it leaves the state and its time becomes the decision's.
	b.run(200, 30*time.Second, func() bool {
		return b.rowState(res.JobID, "unknown1@example.test").State != domain.EmailValidationRowRetry
	})
	decided := b.rowState(res.JobID, "unknown1@example.test")
	assert.NotEqual(t, domain.EmailValidationRowRetry, decided.State)
	require.NotNil(t, decided.CheckedAt)
	assert.True(t, decided.CheckedAt.After(*retry.CheckedAt))
}

// C3: the job answer carries daily_cap beside probes_today: the integration's cap, null when it
// has none.
func TestEmailValidation_TheJobAnswerCarriesTheDailyCap(t *testing.T) {
	capped := defaultEvSettings()
	capped.DailyCap = 40
	b := newEvBed(t, "UTC", capped)
	res := b.upload("capped", "safe1@example.test")
	b.run(4, 20*time.Second, nil)
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	require.NotNil(t, status.Validator.DailyCap)
	assert.Equal(t, 40, *status.Validator.DailyCap)
	assert.GreaterOrEqual(t, status.Validator.ProbesToday, 1)
	raw, err := json.Marshal(status.Validator)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"daily_cap":40`)

	open := newEvBed(t, "UTC", defaultEvSettings())
	res = open.upload("uncapped", "safe1@example.test")
	status, err = open.svc.GetJob(open.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Nil(t, status.Validator.DailyCap)
	raw, err = json.Marshal(status.Validator)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"daily_cap":null`, "present and null, not left out")
}

// C4: the report takes only=rejected: the same columns, the rejected rows alone.
func TestEmailValidation_TheReportTakesOnlyRejected(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	done := b.upload("mixed", "delivered70@example.test", "bad1@example.test", "invalid1@example.test", "safe3@example.test")
	b.run(20, 20*time.Second, func() bool { return b.job(done.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(done.JobID).State)

	var all strings.Builder
	_, err := b.svc.Report(b.ctx, evWS, done.JobID, &all)
	require.NoError(t, err)
	require.Len(t, strings.Split(strings.TrimSpace(all.String()), "\n"), 5, "the whole report: a header and four rows")

	var only strings.Builder
	name, err := b.svc.ReportOnly(b.ctx, evWS, done.JobID, "rejected", &only)
	require.NoError(t, err)
	assert.Equal(t, "email-validation-mixed-rejected.csv", name)
	lines := strings.Split(strings.TrimSpace(only.String()), "\n")
	assert.Equal(t, "email,outcome,reason,checked_at,reason_code,result,suggestion,stage", lines[0], "the same columns")
	require.Len(t, lines, 3)
	for _, line := range lines[1:] {
		assert.Contains(t, line, ",rejected,")
	}
	assert.NotContains(t, only.String(), "delivered70@example.test")
	assert.NotContains(t, only.String(), "safe3@example.test")

	_, err = b.svc.ReportOnly(b.ctx, evWS, done.JobID, "everything", &strings.Builder{})
	require.Error(t, err, "only the one word is known")
}

// C5: people already in the CRM and people on the suppression list are each counted apart from
// rejected, and for every job, at every stage, total = inserted + rejected + already_in_crm +
// suppressed + cancelled + everything still waiting (not_checked is part of inserted).
func assertTheSum(t *testing.T, b *evBed, jobID, stage string) domain.EmailValidationCounts {
	t.Helper()
	status, err := b.svc.GetJob(b.ctx, evWS, jobID)
	require.NoError(t, err)
	c := status.Job.Counts
	assert.Equal(t, c.Total, c.Sum(), "%s: total %d = inserted %d + rejected %d + already_in_crm %d + suppressed %d + cancelled %d + waiting (staged %d + retrying %d + approved %d)",
		stage, c.Total, c.Inserted, c.Rejected, c.AlreadyInCRM, c.Suppressed, c.Cancelled, c.Staged, c.UnknownRetrying, c.Approved)
	assert.Zero(t, status.Job.Rejects[domain.EmailValidationReasonSuppressed], "%s: suppressed is never a reject reason", stage)
	assert.Zero(t, status.Job.Rejects[domain.EmailValidationReasonAlreadyContact], stage)
	rejectedByReason := 0
	for _, n := range status.Job.Rejects {
		rejectedByReason += n
	}
	assert.Equal(t, c.Rejected, rejectedByReason, "%s: the reasons add up to rejected, nothing else", stage)
	return c
}

func TestEmailValidationCounts_TheSumHoldsAtEveryStageOfAJob(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	hook := b.realContacts()
	b.exec(`INSERT INTO email_suppressions (email, cause, source) VALUES ('delivered-bounced@example.test', 'bounced', 'test')`)
	b.seedContact("delivered-known@example.test", "Known", "oldlist")
	hook.before = func(call int) {
		if call == 1 {
			// While the upload runs: a player signs up, and an address lands on the suppression list.
			b.seedContact("delivered-racer@example.test", "Signed up", "signup")
			b.exec(`INSERT INTO email_suppressions (email, cause, source) VALUES ('delivered-late@example.test', 'bounced', 'test')`)
		}
	}
	emails := []string{
		"delivered-new1@example.test", "delivered-new2@example.test", "safe1@example.test", "risky1@example.test", "safe2@example.test",
		"bad1@example.test", "unknown1@example.test", "onlist1@example.test",
		"delivered-known@example.test", "delivered-bounced@example.test", "delivered-late@example.test", "delivered-racer@example.test",
	}
	res := b.stage(service.VerifiedStageInput{Name: "sum", ListIDs: []string{"newsletter"}, Contacts: evContacts("Uploaded", emails...)})
	jobID := res.JobID

	c := assertTheSum(t, b, jobID, "staged")
	assert.Equal(t, len(emails), c.Total)
	assert.Equal(t, 1, c.AlreadyInCRM, "the known contact, counted the moment it is staged")
	assert.Equal(t, 1, c.Suppressed, "the listed address, counted the moment it is staged")
	assert.Zero(t, c.Rejected, "neither is rejected")

	// Running: after every single pass, with the job paused for a stretch in the middle.
	for pass := 0; pass < 400; pass++ {
		b.run(1, 30*time.Second, nil)
		assertTheSum(t, b, jobID, fmt.Sprintf("running, pass %d", pass))
		if pass == 3 {
			require.NoError(t, b.svc.PauseJob(b.ctx, evWS, jobID))
			for i := 0; i < 3; i++ {
				b.run(1, 30*time.Second, nil)
				assertTheSum(t, b, jobID, "paused")
			}
			require.NoError(t, b.svc.ResumeJob(b.ctx, evWS, jobID))
		}
		if b.job(jobID).State == domain.EmailValidationJobFinished {
			break
		}
	}
	require.Equal(t, domain.EmailValidationJobFinished, b.job(jobID).State)

	c = assertTheSum(t, b, jobID, "done")
	assert.Equal(t, 3, c.Suppressed, "the one at staging, the one the rules stage found, the one at the insert")
	assert.Equal(t, 2, c.AlreadyInCRM, "the known contact, and the one who signed up during the upload")
	assert.Equal(t, 2, c.Rejected, "the disposable address, and the one the mail server never answered")
	assertJobIdentity(t, b, jobID)
	late := b.rowState(jobID, "delivered-late@example.test")
	assert.Equal(t, domain.EmailValidationRowSkipped, late.State)
	assert.Equal(t, "suppressed", late.Outcome)
	racer := b.rowState(jobID, "delivered-racer@example.test")
	assert.Equal(t, domain.EmailValidationRowSkipped, racer.State)
	assert.Equal(t, "already in CRM", racer.Outcome)

	// The report names each kind with its own outcome and keeps them out of rejected.
	var report strings.Builder
	_, err := b.svc.Report(b.ctx, evWS, jobID, &report)
	require.NoError(t, err)
	byOutcome := map[string]int{}
	table, err := csv.NewReader(strings.NewReader(report.String())).ReadAll()
	require.NoError(t, err)
	for _, line := range table[1:] {
		byOutcome[line[1]]++
	}
	assert.Equal(t, 3, byOutcome["suppressed"])
	assert.Equal(t, 2, byOutcome["already in CRM"])
	assert.Equal(t, 2, byOutcome["rejected"])
	var onlyRejected strings.Builder
	_, err = b.svc.ReportOnly(b.ctx, evWS, jobID, "rejected", &onlyRejected)
	require.NoError(t, err)
	assert.Len(t, strings.Split(strings.TrimSpace(onlyRejected.String()), "\n"), 3, "a header and the two rejected rows")

	// Cancelled: part way, and again after the rows already approved were inserted.
	cancelled := b.stage(service.VerifiedStageInput{Name: "cancelled", ListIDs: []string{"newsletter"},
		Contacts: evContacts("Uploaded", "delivered-c1@example.test", "safe5@example.test", "safe6@example.test", "unknown2@example.test", "onlist2@example.test", "delivered-bounced@example.test", "delivered-known@example.test")})
	assertTheSum(t, b, cancelled.JobID, "second job, staged")
	b.run(3, 30*time.Second, nil)
	assertTheSum(t, b, cancelled.JobID, "second job, running")
	require.NoError(t, b.svc.CancelJob(b.ctx, evWS, cancelled.JobID))
	cc := assertTheSum(t, b, cancelled.JobID, "cancelled")
	assert.Positive(t, cc.Cancelled)
	b.run(10, 30*time.Second, nil)
	assertTheSum(t, b, cancelled.JobID, "cancelled, later")
	assertJobIdentity(t, b, cancelled.JobID)

	// A check job never inserts: the same sum, with passed in place of inserted.
	check := b.check("sum check", "delivered-new9@example.test", "bad9@example.test", "onlist9@example.test", "safe9@example.test")
	assertTheSum(t, b, check.JobID, "check, staged")
	b.run(40, 30*time.Second, func() bool { return b.job(check.JobID).State == domain.EmailValidationJobFinished })
	cd := assertTheSum(t, b, check.JobID, "check, done")
	assert.Equal(t, 1, cd.Suppressed)
	assert.Equal(t, 1, cd.Rejected)
	assertJobIdentity(t, b, check.JobID)
}

// C5: an address refused for being on the suppression list still holds its place in the file: the
// same file sent twice is recognised, and leaves no second job.
func TestEmailValidationCounts_ASuppressedAddressStillHoldsItsPlaceInTheFile(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.realContacts()
	b.exec(`INSERT INTO email_suppressions (email, cause, source) VALUES ('delivered-bounced@example.test', 'bounced', 'test')`)
	emails := []string{"delivered-bounced@example.test"}
	first := b.stage(service.VerifiedStageInput{Name: "first", ListIDs: []string{"newsletter"}, Contacts: evContacts("", emails...)})
	require.Equal(t, 1, first.Suppressed)
	again := b.stage(service.VerifiedStageInput{Name: "again", ListIDs: []string{"newsletter"}, Contacts: evContacts("", emails...)})
	assert.Equal(t, 1, again.AlreadyInJob)
	assert.Zero(t, again.Suppressed)
	assert.Empty(t, again.JobID, "no second job")
}
