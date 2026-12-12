package service_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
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
	asked := b.probe.count()
	start := b.clock.Now()

	var firstAsk time.Time
	for i := 0; i < 6 && firstAsk.IsZero(); i++ {
		b.clock.Advance(20 * time.Second)
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		if b.probe.count() > asked {
			firstAsk = b.clock.Now()
		}
	}
	require.False(t, firstAsk.IsZero(), "the worker asked again within two minutes")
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
