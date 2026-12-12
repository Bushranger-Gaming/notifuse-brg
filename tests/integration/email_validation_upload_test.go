//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/pkg/reacher"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The verified (cold) upload, end to end on the real server and Postgres: contacts.import in
// "verified" mode stages the rows, the worker checks them (the rules, then the probe) and inserts the
// ones that pass through the normal import path, the report says what became of each.
//
// The probe here is the STOCK Reacher image of the test bed, asked only about reserved domains
// (.test, .invalid, example.com's null MX): it answers from DNS and opens no connection to a mail
// server, which the first test asserts from its own reply. The positive probe path (a mailbox that
// exists) cannot be run from the test bed without port-25 traffic, so the second test serves the
// recorded replies of the live probe from a fixture server; the real endpoint is checked by the
// live runner (pkg/reacher/live_test.go).

func (e *addressCheckEnv) evApp() testutil.AppInterface { return e.suite.ServerManager.GetApp() }

func (e *addressCheckEnv) createValidationIntegration(endpoint string, enabled bool, extra map[string]interface{}) string {
	e.t.Helper()
	settings := map[string]interface{}{"endpoint_url": endpoint, "enabled": enabled, "pace_per_minute": 60}
	for k, v := range extra {
		settings[k] = v
	}
	status, body := e.call("/api/workspaces.createIntegration", map[string]interface{}{
		"name": "Email validation", "type": "email_validation", "email_validation_settings": settings,
	})
	require.Equal(e.t, http.StatusCreated, status, "%v", body)
	return body["integration_id"].(string)
}

func (e *addressCheckEnv) setValidationEnabled(integrationID, endpoint string, enabled bool) {
	e.t.Helper()
	status, body := e.call("/api/workspaces.updateIntegration", map[string]interface{}{
		"integration_id": integrationID, "name": "Email validation",
		"email_validation_settings": map[string]interface{}{"endpoint_url": endpoint, "enabled": enabled, "pace_per_minute": 60},
	})
	require.Equal(e.t, http.StatusOK, status, "%v", body)
}

// driveWorker runs the worker until the job is in a final state or the time is up.
func (e *addressCheckEnv) driveWorker(jobID string, timeout time.Duration) map[string]interface{} {
	e.t.Helper()
	worker := e.evApp().NewEmailValidationWorker()
	deadline := time.Now().Add(timeout)
	for {
		worker.RunOnce(context.Background())
		job := e.jobStatus(jobID)["job"].(map[string]interface{})
		if state := job["state"].(string); state == "finished" || state == "cancelled" {
			return job
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("the job did not finish in %v: %v", timeout, job)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func (e *addressCheckEnv) jobStatus(jobID string) map[string]interface{} {
	e.t.Helper()
	code, raw := e.get("/api/emailValidation.job", map[string]string{"workspace_id": e.ws.ID, "job_id": jobID})
	require.Equal(e.t, http.StatusOK, code, string(raw))
	var out map[string]interface{}
	require.NoError(e.t, json.Unmarshal(raw, &out))
	return out
}

func (e *addressCheckEnv) report(jobID string) (header http.Header, body string) {
	e.t.Helper()
	resp, err := e.client.Get("/api/emailValidation.jobReport", map[string]string{"workspace_id": e.ws.ID, "job_id": jobID})
	require.NoError(e.t, err)
	defer func() { _ = resp.Body.Close() }()
	text := readAll(e.t, resp)
	require.Equal(e.t, http.StatusOK, resp.StatusCode, text)
	return resp.Header, text
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	data := new(strings.Builder)
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		data.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return data.String()
}

func contactCount(t *testing.T, e *addressCheckEnv) int {
	t.Helper()
	var n int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM contacts`).Scan(&n))
	return n
}

func TestVerifiedUpload_StockReacher(t *testing.T) {
	reacherURL := stockReacherURL(t)
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	// What the probe says to a reserved address on its own: invalid, from DNS, no SMTP attempt: nothing left the test bed.
	direct, err := (&reacher.Client{BaseURL: reacherURL}).Check(context.Background(), e.addr("probe", "example.test"), reacher.SMTPMethods())
	require.NoError(t, err)
	require.Equal(t, reacher.OutcomeInvalid, direct.Outcome)
	require.False(t, direct.SMTPAttempted, "the probe decided from DNS: no port 25 traffic")

	integrationID := e.createValidationIntegration(reacherURL, true, nil)

	known := e.addr("known", "example.test")
	_, err = e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(known))
	require.NoError(t, err)
	template, err := e.factory.CreateTemplate(e.ws.ID)
	require.NoError(t, err)
	_, err = e.factory.CreateMessageHistory(e.ws.ID, testutil.WithMessageContact(known), testutil.WithMessageTemplate(template.ID), testutil.WithMessageDelivered(true))
	require.NoError(t, err)
	blocked := e.addr("blocked", "example.test")
	status, _ := e.call("/api/contactLists.suppress", map[string]interface{}{"emails": []string{blocked}, "status": "bounced"})
	require.Equal(t, http.StatusOK, status)

	reserved1, reserved2 := e.addr("reserved1", "example.test"), e.addr("reserved2", "nonexistent-qa.invalid")
	disposable := e.addr("temp", "mailinator.com")
	broken := "not an address " + e.tag
	before := contactCount(t, e)

	rows := []map[string]interface{}{
		{"email": known, "first_name": "Known"}, {"email": reserved1}, {"email": reserved2}, {"email": disposable},
		{"email": broken}, {"email": blocked}, {"email": strings.ToUpper(known)},
	}
	// The preview: the split before anything starts.
	status, preview := e.importRows(map[string]interface{}{"email_check": "verified", "dry_run": true, "subscribe_to_lists": []string{e.list.ID}}, rows...)
	require.Equal(t, http.StatusOK, status, "%v", preview)
	pv := preview["verified"].(map[string]interface{})
	assert.Equal(t, true, pv["dry_run"])
	assert.Equal(t, float64(6), pv["new_rows"], "known, the two reserved, the disposable, the broken one and the blocked one; the upper-case repeat of known is a repeat")
	assert.Equal(t, float64(1), pv["duplicates_in_file"])
	assert.Equal(t, float64(0), pv["already_in_job"])
	assert.Empty(t, pv["job_id"], "a dry run stages nothing")

	// The upload returns at once with the job; nothing is inserted yet.
	status, body := e.importRows(map[string]interface{}{"email_check": "verified", "verified_name": "QA cold upload", "subscribe_to_lists": []string{e.list.ID}}, rows...)
	require.Equal(t, http.StatusOK, status, "%v", body)
	assert.Empty(t, body["operations"], "nothing is inserted at upload time")
	staged := body["verified"].(map[string]interface{})
	jobID := staged["job_id"].(string)
	require.NotEmpty(t, jobID)
	assert.Equal(t, float64(6), staged["new_rows"])
	assert.Equal(t, before, contactCount(t, e), "the upload inserted nothing")
	assert.False(t, e.contactExists(reserved1))

	// The same file again, in another order: recognised by its content, and every address skipped.
	reordered := []map[string]interface{}{rows[5], rows[4], rows[3], rows[2], rows[1], rows[0]}
	status, again := e.importRows(map[string]interface{}{"email_check": "verified", "verified_name": "renamed copy", "subscribe_to_lists": []string{e.list.ID}}, reordered...)
	require.Equal(t, http.StatusOK, status, "%v", again)
	av := again["verified"].(map[string]interface{})
	assert.Equal(t, float64(0), av["new_rows"])
	assert.Equal(t, float64(6), av["already_in_job"])
	assert.Equal(t, jobID, av["same_file_job"].(map[string]interface{})["id"])
	assert.Empty(t, av["job_id"])
	// Unless the caller says to import anyway.
	status, dry := e.importRows(map[string]interface{}{"email_check": "verified", "dry_run": true, "import_all_anyway": true}, reordered...)
	require.Equal(t, http.StatusOK, status, "%v", dry)
	assert.Equal(t, float64(6), dry["verified"].(map[string]interface{})["new_rows"])

	// The job's status while it waits: the counters, an ETA, and the validator's state.
	first := e.jobStatus(jobID)
	assert.Equal(t, "running", first["job"].(map[string]interface{})["state"])
	assert.Equal(t, true, first["validator"].(map[string]interface{})["on"])

	job := e.driveWorker(jobID, 90*time.Second)
	assert.Equal(t, "finished", job["state"])
	counts := job["counts"].(map[string]interface{})
	assert.Equal(t, float64(1), counts["passed"], "only the address with a delivery on record passes")
	assert.Equal(t, float64(1), counts["skipped_delivered"])
	assert.Equal(t, float64(5), counts["rejected"])
	assert.Equal(t, float64(1), counts["inserted"])
	rejects := job["rejects"].(map[string]interface{})
	assert.Equal(t, float64(2), rejects["invalid"], "the probe said the two reserved addresses have no mail server")
	assert.Equal(t, float64(1), rejects["disposable"])
	assert.Equal(t, float64(1), rejects["suppressed_bounced"])
	assert.NotEmpty(t, rejects["invalid_contact"])

	// Only the passing row was inserted, subscribed, with its check result; the rejected ones are absent.
	check := e.storedCheck(known)
	assert.Equal(t, "valid", check.Status)
	assert.Equal(t, "delivery_history", check.Source.String)
	listStatus, subscribed := e.listStatus(known)
	assert.True(t, subscribed)
	assert.Equal(t, "active", listStatus)
	for _, absent := range []string{reserved1, reserved2, disposable, blocked} {
		assert.False(t, e.contactExists(absent), "a rejected row is never inserted")
	}
	assert.Equal(t, before+0, contactCount(t, e), "known already existed: it was updated, nothing else was added")

	// The report says what became of each row, with its reason.
	header, csv := e.report(jobID)
	assert.Contains(t, header.Get("Content-Type"), "text/csv")
	assert.Contains(t, header.Get("Content-Disposition"), "qa-cold-upload")
	lines := strings.Split(strings.TrimSpace(csv), "\n")
	assert.Equal(t, "email,outcome,reason,checked_at,reason_code,result,suggestion,stage", lines[0])
	assert.Len(t, lines, 7)
	assert.Contains(t, csv, known+",passed,")
	assert.Contains(t, csv, reserved1+",rejected,The domain has no mail server,")
	assert.Contains(t, csv, disposable+",rejected,The domain mailinator.com is a disposable email service,")
	assert.Contains(t, csv, blocked+",rejected,")
	assert.Contains(t, csv, ",invalid,,probe")

	// Job history, the job's rows, the totals.
	code, raw := e.get("/api/emailValidation.jobs", map[string]string{"workspace_id": e.ws.ID})
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, string(raw), jobID)
	code, raw = e.get("/api/emailValidation.totals", map[string]string{"workspace_id": e.ws.ID, "days": "30"})
	require.Equal(t, http.StatusOK, code)
	var totals map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &totals))
	assert.Equal(t, float64(1), totals["skipped_delivered"])
	assert.Equal(t, float64(5), totals["rejected"])

	// A finished job has no live feed.
	code, raw = e.get("/api/emailValidation.feed", map[string]string{"workspace_id": e.ws.ID, "job_id": jobID})
	require.Equal(t, http.StatusOK, code)
	assert.JSONEq(t, `{"feed":[]}`, string(raw))

	// The validator's status block through the integration.
	code, raw = e.get("/api/emailValidation.status", map[string]string{"workspace_id": e.ws.ID})
	require.Equal(t, http.StatusOK, code, string(raw))
	var st map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &st))
	assert.Equal(t, true, st["configured"])
	assert.Equal(t, true, st["reachable"], "the reachability call through the integration")
	assert.Equal(t, "0.11.11", st["reacher_version"])
	assert.Equal(t, float64(5760-5760+60*1440), st["daily_capacity"])
	assert.Equal(t, float64(2), st["probes_today"])
	_ = integrationID
}

// "Check a list": the same pipeline and the same gate, no insert, live results, a CSV to download.
func TestCheckAList_StockReacherInsertsNothing(t *testing.T) {
	reacherURL := stockReacherURL(t)
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	e.createValidationIntegration(reacherURL, true, nil)

	known := e.addr("known", "example.test")
	_, err := e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(known))
	require.NoError(t, err)
	template, err := e.factory.CreateTemplate(e.ws.ID)
	require.NoError(t, err)
	_, err = e.factory.CreateMessageHistory(e.ws.ID, testutil.WithMessageContact(known), testutil.WithMessageTemplate(template.ID), testutil.WithMessageDelivered(true))
	require.NoError(t, err)
	before := contactCount(t, e)

	pasted := e.addr("pasted", "example.test")
	fromCSV := e.addr("csv", "nonexistent-qa.invalid")
	status, body := e.call("/api/emailValidation.check", map[string]interface{}{
		"name": "QA check", "emails": []string{pasted},
		"csv": "email,name\n" + fromCSV + ",Someone\n" + known + ",Known\n",
	})
	require.Equal(t, http.StatusOK, status, "%v", body)
	jobID := body["job_id"].(string)
	assert.Equal(t, float64(3), body["new_rows"])

	job := e.driveWorker(jobID, 60*time.Second)
	assert.Equal(t, "finished", job["state"])
	assert.Equal(t, "check", job["kind"])
	counts := job["counts"].(map[string]interface{})
	assert.Equal(t, float64(1), counts["skipped_delivered"])
	assert.Equal(t, float64(2), counts["rejected"])

	assert.Equal(t, before, contactCount(t, e), "a check inserts nothing")
	assert.False(t, e.contactExists(pasted))
	_, subscribed := e.listStatus(known)
	assert.False(t, subscribed, "and subscribes nothing")

	code, raw := e.get("/api/emailValidation.jobRows", map[string]string{"workspace_id": e.ws.ID, "job_id": jobID})
	require.Equal(t, http.StatusOK, code)
	var rows struct {
		Rows []map[string]interface{} `json:"rows"`
		Next float64                  `json:"next_after_id"`
	}
	require.NoError(t, json.Unmarshal(raw, &rows))
	require.Len(t, rows.Rows, 3)
	outcomes := map[string]string{}
	for _, row := range rows.Rows {
		outcomes[row["email"].(string)] = row["outcome"].(string)
	}
	assert.Equal(t, map[string]string{pasted: "rejected", fromCSV: "rejected", known: "passed"}, outcomes)
	assert.Greater(t, rows.Next, float64(0))

	_, csv := e.report(jobID)
	assert.Contains(t, csv, pasted+",rejected,The domain has no mail server,")

	// Checking the same list again is allowed: a check does not hold an address.
	status, again := e.call("/api/emailValidation.check", map[string]interface{}{"emails": []string{pasted}})
	require.Equal(t, http.StatusOK, status, "%v", again)
	assert.Equal(t, float64(1), again["new_rows"])
}

// Integration off: the rows stay staged, nothing is inserted unchecked (not even a row with a
// delivery on record), the job says it is waiting for the validator; switched on, it goes.
func TestVerifiedUpload_WaitsWhileTheIntegrationIsOff(t *testing.T) {
	reacherURL := stockReacherURL(t)
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	integrationID := e.createValidationIntegration(reacherURL, false, nil)

	known := e.addr("known", "example.test")
	_, err := e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(known))
	require.NoError(t, err)
	template, err := e.factory.CreateTemplate(e.ws.ID)
	require.NoError(t, err)
	_, err = e.factory.CreateMessageHistory(e.ws.ID, testutil.WithMessageContact(known), testutil.WithMessageTemplate(template.ID), testutil.WithMessageDelivered(true))
	require.NoError(t, err)
	fresh := e.addr("fresh", "example.test")

	status, body := e.importRows(map[string]interface{}{"email_check": "verified", "subscribe_to_lists": []string{e.list.ID}},
		map[string]interface{}{"email": known}, map[string]interface{}{"email": fresh})
	require.Equal(t, http.StatusOK, status, "%v", body)
	jobID := body["verified"].(map[string]interface{})["job_id"].(string)

	worker := e.evApp().NewEmailValidationWorker()
	for i := 0; i < 4; i++ {
		worker.RunOnce(context.Background())
		time.Sleep(100 * time.Millisecond)
	}
	st := e.jobStatus(jobID)
	job := st["job"].(map[string]interface{})
	assert.Equal(t, "running", job["state"])
	assert.Equal(t, "validator_off", job["waiting_reason"], "waiting for email validation")
	assert.Equal(t, float64(2), job["counts"].(map[string]interface{})["staged"])
	_, subscribed := e.listStatus(known)
	assert.False(t, subscribed, "nothing was inserted or subscribed")
	assert.False(t, e.contactExists(fresh))

	e.setValidationEnabled(integrationID, reacherURL, true)
	done := e.driveWorker(jobID, 60*time.Second)
	assert.Equal(t, "finished", done["state"])
	_, subscribed = e.listStatus(known)
	assert.True(t, subscribed)
	assert.False(t, e.contactExists(fresh))
}

// An unreachable endpoint: the rows stay, the failure is shown, and nothing is inserted.
func TestVerifiedUpload_WaitsWhileTheValidatorIsUnreachable(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	dead := httptest.NewServer(http.NotFoundHandler())
	endpoint := dead.URL
	dead.Close()
	e.createValidationIntegration(endpoint, true, nil)

	fresh := e.addr("fresh", "example.test")
	status, body := e.importRows(map[string]interface{}{"email_check": "verified", "subscribe_to_lists": []string{e.list.ID}}, map[string]interface{}{"email": fresh})
	require.Equal(t, http.StatusOK, status, "%v", body)
	jobID := body["verified"].(map[string]interface{})["job_id"].(string)

	worker := e.evApp().NewEmailValidationWorker()
	for i := 0; i < 3; i++ {
		worker.RunOnce(context.Background())
		time.Sleep(1200 * time.Millisecond)
	}
	job := e.jobStatus(jobID)["job"].(map[string]interface{})
	assert.Equal(t, "running", job["state"])
	assert.Equal(t, "validator_unreachable", job["waiting_reason"])
	assert.Equal(t, float64(1), job["counts"].(map[string]interface{})["staged"])
	assert.False(t, e.contactExists(fresh), "never inserted unchecked")
	code, raw := e.get("/api/emailValidation.jobRows", map[string]string{"workspace_id": e.ws.ID, "job_id": jobID})
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, string(raw), "last_error")
}

// The positive path: a probe that says safe or risky has its address inserted, subscribed, with the
// check result the probe gave (source smtp_probe). The probe's replies are the recorded ones of the
// live probe, served by a fixture: no real mailbox may be asked from the test bed.
func TestVerifiedUpload_ProbePassesAreInsertedWithTheProbeResult(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	safeReply, err := os.ReadFile("../../pkg/reacher/testdata/safe.json")
	require.NoError(t, err)
	var riskyShape map[string]interface{}
	require.NoError(t, json.Unmarshal(safeReply, &riskyShape))
	riskyShape["is_reachable"] = "risky"
	riskyShape["smtp"].(map[string]interface{})["is_catch_all"] = true
	riskyReply, _ := json.Marshal(riskyShape)
	invalidReply, err := os.ReadFile("../../pkg/reacher/testdata/invalid-skipped.json")
	require.NoError(t, err)

	var asked []string
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			To string `json:"to_email"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		asked = append(asked, req.To)
		switch {
		case strings.HasPrefix(req.To, "qa+safe"):
			_, _ = w.Write(safeReply)
		case strings.HasPrefix(req.To, "qa+risky"):
			_, _ = w.Write(riskyReply)
		default:
			_, _ = w.Write(invalidReply)
		}
	}))
	defer probe.Close()
	e.createValidationIntegration(probe.URL, true, nil)

	safe, risky, invalid := "qa+safe-"+e.tag+"@example.test", "qa+risky-"+e.tag+"@example.test", "qa+invalid-"+e.tag+"@example.test"
	status, body := e.importRows(map[string]interface{}{"email_check": "verified", "subscribe_to_lists": []string{e.list.ID}},
		map[string]interface{}{"email": safe, "first_name": "Safe"}, map[string]interface{}{"email": risky}, map[string]interface{}{"email": invalid})
	require.Equal(t, http.StatusOK, status, "%v", body)
	jobID := body["verified"].(map[string]interface{})["job_id"].(string)

	job := e.driveWorker(jobID, 60*time.Second)
	counts := job["counts"].(map[string]interface{})
	assert.Equal(t, float64(1), counts["passed_safe"])
	assert.Equal(t, float64(1), counts["passed_risky"])
	assert.Equal(t, float64(1), counts["rejected"])
	assert.Len(t, asked, 3)

	s := e.storedCheck(safe)
	assert.Equal(t, "valid", s.Status)
	assert.Equal(t, "smtp_probe", s.Source.String)
	assert.False(t, s.Reason.Valid)
	r := e.storedCheck(risky)
	assert.Equal(t, "risky", r.Status)
	assert.Equal(t, "smtp_probe", r.Source.String)
	assert.Equal(t, "catch_all", r.Reason.String)
	for _, email := range []string{safe, risky} {
		status, ok := e.listStatus(email)
		assert.True(t, ok, email)
		assert.Equal(t, "active", status, email)
	}
	assert.False(t, e.contactExists(invalid))

	var firstName string
	require.NoError(t, e.db.QueryRow(`SELECT COALESCE(first_name, '') FROM contacts WHERE email = $1`, safe).Scan(&firstName))
	assert.Equal(t, "Safe", firstName, "the staged row's own fields were inserted")

	// The route that is not contacts.import keeps refusing the mode.
	status2, body2 := e.call("/api/contacts.upsert", map[string]interface{}{"email_check": "verified", "contact": map[string]interface{}{"email": safe}})
	assert.Equal(t, http.StatusBadRequest, status2, "%v", body2)
	status2, body2 = e.importRows(map[string]interface{}{"dry_run": true}, map[string]interface{}{"email": safe})
	assert.Equal(t, http.StatusBadRequest, status2, "the verified options are refused without the mode: %v", body2)
}

// Pause, resume and cancel through the API; cancel keeps what was inserted.
func TestVerifiedUpload_PauseResumeCancel(t *testing.T) {
	reacherURL := stockReacherURL(t)
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	e.createValidationIntegration(reacherURL, true, nil)

	status, body := e.importRows(map[string]interface{}{"email_check": "verified"},
		map[string]interface{}{"email": e.addr("p1", "example.test")}, map[string]interface{}{"email": e.addr("p2", "example.test")})
	require.Equal(t, http.StatusOK, status, "%v", body)
	jobID := body["verified"].(map[string]interface{})["job_id"].(string)

	status, out := e.call("/api/emailValidation.pauseJob", map[string]interface{}{"job_id": jobID})
	require.Equal(t, http.StatusOK, status, "%v", out)
	worker := e.evApp().NewEmailValidationWorker()
	for i := 0; i < 3; i++ {
		worker.RunOnce(context.Background())
	}
	job := e.jobStatus(jobID)["job"].(map[string]interface{})
	assert.Equal(t, "paused", job["state"])
	assert.Equal(t, "paused", job["waiting_reason"])
	assert.Equal(t, float64(2), job["counts"].(map[string]interface{})["staged"], "a paused job is not worked on")
	status, _ = e.call("/api/emailValidation.pauseJob", map[string]interface{}{"job_id": jobID})
	assert.Equal(t, http.StatusConflict, status, "pausing a paused job")

	status, out = e.call("/api/emailValidation.cancelJob", map[string]interface{}{"job_id": jobID})
	require.Equal(t, http.StatusOK, status, "%v", out)
	job = e.jobStatus(jobID)["job"].(map[string]interface{})
	assert.Equal(t, "cancelled", job["state"])
	assert.Equal(t, float64(2), job["counts"].(map[string]interface{})["cancelled"])
	status, _ = e.call("/api/emailValidation.resumeJob", map[string]interface{}{"job_id": jobID})
	assert.Equal(t, http.StatusConflict, status)
	status, _ = e.call("/api/emailValidation.cancelJob", map[string]interface{}{"job_id": "00000000-0000-0000-0000-000000000000"})
	assert.Equal(t, http.StatusNotFound, status)
}

// Permissions: reading the pipeline needs read access to contacts, staging and controlling it
// needs write access to contacts (and to lists when the rows are subscribed), like an import.
func TestEmailValidationRoutes_Permissions(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	member, err := e.factory.CreateUser()
	require.NoError(t, err)
	require.NoError(t, e.factory.AddUserToWorkspace(member.ID, e.ws.ID, "member"))
	require.NoError(t, e.client.Login(member.Email, "password"))
	e.client.SetWorkspaceID(e.ws.ID)

	status, _ := e.importRows(map[string]interface{}{"email_check": "verified"}, map[string]interface{}{"email": e.addr("x", "example.test")})
	assert.Equal(t, http.StatusForbidden, status)
	status, _ = e.call("/api/emailValidation.check", map[string]interface{}{"emails": []string{e.addr("x", "example.test")}})
	assert.Equal(t, http.StatusForbidden, status)
	code, _ := e.get("/api/emailValidation.jobs", map[string]string{"workspace_id": e.ws.ID})
	assert.Equal(t, http.StatusForbidden, code)
	code, _ = e.get("/api/emailValidation.status", map[string]string{"workspace_id": e.ws.ID})
	assert.Equal(t, http.StatusForbidden, code)
	status, _ = e.call("/api/emailValidation.testConnection", map[string]interface{}{"endpoint_url": "http://127.0.0.1:1"})
	assert.Equal(t, http.StatusForbidden, status, "only the owner tests a connection")
}
