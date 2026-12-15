package service_test

// D8: a run close to the real thing. 1,000 rows over all five provider groups in a realistic mix
// (safe, risky, invalid, unknown, never answers, 429 with Retry-After, slow, Skipped, people who are
// contacts already, suppressed people, repeats, an address that cannot be parsed), a stand-in checker
// over HTTP that answers in the shapes recorded in pkg/reacher/testdata (the live checker is never
// called, every address is made up on an example domain), and on the way: the checker down for ten
// minutes, the worker killed without a clean shutdown with one check in flight and a new one taking
// over, and the job paused and resumed once. Time is the worker's clock, never the wall's.

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// d8Req is one request the stand-in checker received.
type d8Req struct {
	email string
	group string
	lane  string // port25 or web
	at    time.Time
	kind  string // answer, noanswer, 429, down, hung
}

// d8Checker is the stand-in checker: it answers by the first letters of the address, in the shapes
// of the recorded replies, and records every request with the worker's clock.
type d8Checker struct {
	t      *testing.T
	server *httptest.Server
	clock  func() time.Time
	safe   map[string]any

	mu        sync.Mutex
	log       []d8Req
	live      map[string]int
	maxLive   map[string]int
	seen      map[string]int
	downFrom  time.Time
	downUntil time.Time
	hangArmed bool
	hangHit   chan struct{}
	rateWait  map[string]int // address -> Retry-After seconds, by the seed
	control   string
}

func newD8Checker(t *testing.T, clock func() time.Time, rateWait map[string]int, control string) *d8Checker {
	t.Helper()
	data, err := os.ReadFile("../../pkg/reacher/testdata/safe.json")
	require.NoError(t, err)
	c := &d8Checker{t: t, clock: clock, live: map[string]int{}, maxLive: map[string]int{}, seen: map[string]int{},
		hangHit: make(chan struct{}, 1), rateWait: rateWait, control: control}
	require.NoError(t, json.Unmarshal(data, &c.safe))
	c.server = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.server.Close)
	return c
}

func (c *d8Checker) reply(verdict, hotmailMethod string, mutate func(map[string]any)) []byte {
	// A deep copy of the recorded shape, so no request changes what the next one sees.
	raw, _ := json.Marshal(c.safe)
	var v map[string]any
	_ = json.Unmarshal(raw, &v)
	v["is_reachable"] = verdict
	if hotmailMethod == "Headless" {
		v["debug"].(map[string]any)["smtp"].(map[string]any)["verif_method"].(map[string]any)["type"] = "Headless"
	}
	if mutate != nil {
		mutate(v)
	}
	out, _ := json.Marshal(v)
	return out
}

func (c *d8Checker) serve(w http.ResponseWriter, r *http.Request) {
	now := c.clock()
	if r.URL.Path == "/version" {
		_, _ = w.Write([]byte(`{"version":"0.11.11"}`))
		return
	}
	var body struct {
		To      string `json:"to_email"`
		Hotmail string `json:"hotmailb2c_verif_method"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	lane := "port25"
	if r.Header.Get("X-Probe-Lane") == "web" {
		lane = "web"
	}
	group := domain.EmailValidationGroupOf(body.To, nil)
	local := strings.SplitN(body.To, "@", 2)[0]

	c.mu.Lock()
	c.live[lane]++
	if c.live[lane] > c.maxLive[lane] {
		c.maxLive[lane] = c.live[lane]
	}
	c.seen[body.To]++
	nth := c.seen[body.To]
	down := !c.downUntil.IsZero() && !now.Before(c.downFrom) && now.Before(c.downUntil)
	hang := c.hangArmed && !down
	if hang {
		c.hangArmed = false
	}
	idx := len(c.log)
	c.log = append(c.log, d8Req{email: body.To, group: group, lane: lane, at: now, kind: "answer"})
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.live[lane]--
		c.mu.Unlock()
	}()
	mark := func(kind string) {
		c.mu.Lock()
		c.log[idx].kind = kind
		c.mu.Unlock()
	}

	switch {
	case down:
		mark("down")
		w.WriteHeader(http.StatusBadGateway)
		return
	case hang:
		mark("hung")
		c.hangHit <- struct{}{}
		<-r.Context().Done() // the worker died: the request is over
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.HasPrefix(local, "noanswer"):
		mark("noanswer")
		w.WriteHeader(524)
	case strings.HasPrefix(local, "page"):
		// The provider showed the probe's browser a page it has no rule for (D18): its headless
		// trouble, the recorded shape of a HeadlessError. Only Microsoft's addresses are asked by the browser.
		mark("page")
		_, _ = w.Write(c.reply("unknown", "Headless", func(v map[string]any) {
			v["debug"].(map[string]any)["smtp"].(map[string]any)["error"] = map[string]any{"type": "HeadlessError"}
			v["smtp"].(map[string]any)["can_connect_smtp"] = false
		}))
	case strings.HasPrefix(local, "fault"):
		// The checker fails on this one address every time and answers every other (D11).
		mark("fault")
		w.WriteHeader(http.StatusInternalServerError)
	case strings.HasPrefix(local, "rate") && nth <= 2:
		mark("429")
		w.Header().Set("Retry-After", strconv.Itoa(c.rateWait[body.To]))
		w.WriteHeader(http.StatusTooManyRequests)
	case strings.HasPrefix(local, "risky"):
		_, _ = w.Write(c.reply("risky", body.Hotmail, func(v map[string]any) { v["smtp"].(map[string]any)["is_catch_all"] = true }))
	case strings.HasPrefix(local, "invalid"):
		_, _ = w.Write(c.reply("invalid", body.Hotmail, func(v map[string]any) {
			v["mx"].(map[string]any)["accepts_mail"] = true
			v["smtp"].(map[string]any)["can_connect_smtp"] = true
		}))
	case strings.HasPrefix(local, "unknown"):
		_, _ = w.Write(c.reply("unknown", body.Hotmail, func(v map[string]any) { v["smtp"].(map[string]any)["can_connect_smtp"] = true }))
	case strings.HasPrefix(local, "skipped"):
		data, err := os.ReadFile("../../pkg/reacher/testdata/invalid-skipped.json")
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write(data)
	case strings.HasPrefix(local, "slow"):
		time.Sleep(100 * time.Millisecond)
		_, _ = w.Write(c.reply("safe", body.Hotmail, nil))
	default:
		_, _ = w.Write(c.reply("safe", body.Hotmail, nil))
	}
}

// peopleTotal is the requests that were about a person: the control inbox (what a server that rested is asked once after its rest, R14) is not one.
func (c *d8Checker) peopleTotal() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, r := range c.log {
		if r.email != c.control {
			n++
		}
	}
	return n
}

func (c *d8Checker) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.log)
}

func (c *d8Checker) requests() []d8Req {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]d8Req(nil), c.log...)
}

// d8Row is what the run expects of one address of the file.
type d8Row struct {
	email string
	kind  string
	group string
}

var d8Domains = map[string]string{
	domain.EmailValidationGroupGmail:     "gmail.com",
	domain.EmailValidationGroupApple:     "icloud.com",
	domain.EmailValidationGroupMicrosoft: "hotmail.com",
	domain.EmailValidationGroupYahoo:     "yahoo.com",
	domain.EmailValidationGroupOther:     "example.test",
}

// d8Pick draws from weighted choices.
func d8Pick(rng *rand.Rand, weights []struct {
	name string
	w    int
}) string {
	total := 0
	for _, w := range weights {
		total += w.w
	}
	n := rng.Intn(total)
	for _, w := range weights {
		if n < w.w {
			return w.name
		}
		n -= w.w
	}
	return weights[0].name
}

func TestEmailValidationD8_ARunCloseToTheRealThing(t *testing.T) {
	seeds := []int64{20261212, 7, 424242}
	if raw := os.Getenv("NOTIFUSE_D8_SEED"); raw != "" {
		seed, err := strconv.ParseInt(raw, 10, 64)
		require.NoError(t, err)
		seeds = []int64{seed}
	}
	for _, seed := range seeds {
		seed := seed
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			fmt.Printf("D8 seed %d\n", seed)
			t.Logf("seed %d", seed)
			runD8(t, seed)
		})
	}
}

func runD8(t *testing.T, seed int64) {
	rng := rand.New(rand.NewSource(seed))
	groups := []struct {
		name string
		w    int
	}{{domain.EmailValidationGroupGmail, 34}, {domain.EmailValidationGroupApple, 10}, {domain.EmailValidationGroupMicrosoft, 20}, {domain.EmailValidationGroupYahoo, 6}, {domain.EmailValidationGroupOther, 30}}
	kinds := []struct {
		name string
		w    int
	}{{"safe", 52}, {"risky", 12}, {"invalid", 8}, {"unknown", 4}, {"noanswer", 2}, {"fault", 2}, {"page", 2}, {"rate", 3}, {"slow", 2}, {"skipped", 2}, {"known", 5}, {"supp", 4}, {"dup", 4}, {"bad", 2}}

	// The file: 1,000 rows. A repeat is a copy of an earlier address of the file.
	const fileRows = 1000
	var rows []d8Row
	var file []string
	rateWait := map[string]int{}
	counts := map[string]int{}
	// A wave at the head of the file: nine addresses of one group (Apple) whose mailboxes do not
	// exist, then twelve of people who are fine. Five invalid answers fill the group's window, so the
	// brake holds for the next four (their answers are doubted, they wait); the fine people are asked
	// meanwhile and pass, which dilutes the window until the brake lets go and the four are asked
	// again and ended as invalid. Only the worker writes any of it.
	for i := 0; i < 9; i++ {
		email := fmt.Sprintf("invalidwave%02d@%s", i, d8Domains[domain.EmailValidationGroupApple])
		rows = append(rows, d8Row{email: email, kind: "invalid", group: domain.EmailValidationGroupApple})
		file = append(file, email)
		counts["invalid"]++
	}
	for i := 0; i < 12; i++ {
		email := fmt.Sprintf("safewave%02d@%s", i, d8Domains[domain.EmailValidationGroupApple])
		rows = append(rows, d8Row{email: email, kind: "safe", group: domain.EmailValidationGroupApple})
		file = append(file, email)
		counts["safe"]++
	}
	const tailRows = 60
	for i := 0; len(file) < fileRows-tailRows; i++ {
		kind := d8Pick(rng, kinds)
		group := d8Pick(rng, groups)
		if kind == "page" {
			group = domain.EmailValidationGroupMicrosoft // only the browser lane meets a page it does not know
		}
		if kind == "dup" {
			if len(rows) == 0 {
				continue
			}
			file = append(file, rows[rng.Intn(len(rows))].email)
			counts["dup"]++
			continue
		}
		if kind == "bad" {
			file = append(file, fmt.Sprintf("not an address %d", i))
			counts["bad"]++
			continue
		}
		email := fmt.Sprintf("%s%04d@%s", kind, i, d8Domains[group])
		rows = append(rows, d8Row{email: email, kind: kind, group: group})
		file = append(file, email)
		counts[kind]++
		if kind == "rate" {
			rateWait[email] = 1 + rng.Intn(5)
		}
	}
	// The tail of the file: sixty people of one group (Gmail) whose mailboxes do not exist, the last
	// ones asked. The first of them fill the group's window, then the brake holds and, the window
	// never moving again, the rest are asked and doubted until six doubts end each as in_doubt.
	for i := 0; i < tailRows; i++ {
		email := fmt.Sprintf("invalidtail%03d@%s", i, d8Domains[domain.EmailValidationGroupGmail])
		rows = append(rows, d8Row{email: email, kind: "tail", group: domain.EmailValidationGroupGmail})
		file = append(file, email)
		counts["tail"]++
	}
	t.Logf("the mix: %v", counts)

	settings := evAllGroupsSettings()
	b := newEvBed(t, "UTC", settings)
	hook := b.realContacts()
	control := domain.EmailValidationTestAddress
	si := newD8Checker(t, b.clock.Now, rateWait, control)
	b.ws.Integrations[0].EmailValidationSettings.EndpointURL = si.server.URL

	// People the workspace already knows: contacts, and suppressed people (never both).
	for _, r := range rows {
		switch r.kind {
		case "known":
			b.seedContact(r.email, "Original", "oldlist")
		case "supp":
			b.exec(`INSERT INTO email_suppressions (email, cause, source) VALUES ($1, 'bounced', 'test')`, r.email)
		}
	}

	contacts := make([]*domain.Contact, len(file))
	for i, email := range file {
		contacts[i] = &domain.Contact{Email: email, FirstName: &domain.NullableString{String: "Fine"}}
	}
	lists := []string{"newsletter", "crosssell"}
	res := b.stage(service.VerifiedStageInput{Name: "d8", ListIDs: lists, Contacts: contacts})
	t.Logf("the staging answer: new %d, already in job %d, already in crm %d, suppressed %d, repeats %d, unusable %d",
		res.NewRows, res.AlreadyInJob, res.AlreadyInCRM, res.Suppressed, res.DuplicatesInFile, res.Unusable)
	require.Equal(t, counts["dup"], res.DuplicatesInFile, "the repeats the stage drops are the ones the file holds")
	require.Equal(t, counts["known"], res.AlreadyInCRM)
	require.Equal(t, counts["supp"], res.Suppressed)
	require.Equal(t, counts["bad"], res.Unusable)
	jobID := res.JobID

	// ---- the run ----------------------------------------------------------------------------
	const step = 15 * time.Second
	workerA := b.worker
	worker := workerA
	ctxA, killA := context.WithCancel(context.Background())
	defer killA()
	finished := func() bool { return b.job(jobID).State == domain.EmailValidationJobFinished }
	var downFrom, downUntil, killedAt time.Time
	var killedLane string
	paused, resumed := false, false
	passes := 0

	restarts := 0
	// The cap is 30000 passes (15 seconds each, 125 hours), not 12000 any more: the second checks of the
	// Microsoft people who never answer count for the stop too (13 Dec 2026), so every six of them stop
	// the lane, and each start by hand puts the second checks that are left 12 hours on.
	for ; passes < 30000 && !finished(); passes++ {
		total := si.total()
		if gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12"); err == nil && gate.WebStopped {
			// More than five checks without an answer among the last 30, first or second ones, stopped the
			// Microsoft lane (the file has addresses that never answer): a workspace owner starts it again,
			// as the lane asks.
			require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "the checker answers again", "", 0))
			restarts++
		}
		switch {
		case downFrom.IsZero() && total >= 120:
			// The checker is down for ten minutes by the worker's clock.
			downFrom, downUntil = b.clock.Now(), b.clock.Now().Add(10*time.Minute)
			si.mu.Lock()
			si.downFrom, si.downUntil = downFrom, downUntil
			si.mu.Unlock()
		case killedAt.IsZero() && total >= 380 && !b.clock.Now().Before(downUntil) && !downUntil.IsZero():
			// The worker is stopped without a clean shutdown with one check in flight: its context
			// dies and its database session is cut, so nothing is released and nothing committed.
			si.mu.Lock()
			si.hangArmed = true
			si.mu.Unlock()
			for try := 0; try < 400 && killedAt.IsZero(); try++ {
				done := make(chan struct{})
				go func() {
					defer close(done)
					workerA.ProcessWorkspace(ctxA, b.ws)
				}()
				select {
				case <-si.hangHit:
					killedAt = b.clock.Now()
					killA()
					b.exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND state = 'idle in transaction' AND pid <> pg_backend_pid()`)
					<-done
					for _, r := range si.requests() {
						if r.kind == "hung" {
							killedLane = r.lane
						}
					}
				case <-done:
					b.clock.Advance(step)
				}
			}
			require.False(t, killedAt.IsZero(), "a check was in flight when the worker was killed")
			worker = service.NewEmailValidationWorker(b.svc, b.checker, hook, b.log)
			worker.SetClock(b.clock.Now)
		case !paused && total >= 650:
			paused = true
			require.NoError(t, b.svc.PauseJob(b.ctx, evWS, jobID))
			before := si.peopleTotal()
			for i := 0; i < 20; i++ {
				worker.ProcessWorkspace(b.ctx, b.ws)
				b.clock.Advance(step)
			}
			assert.Equal(t, before, si.peopleTotal(), "a paused job asks nothing about a person")
			require.NoError(t, b.svc.ResumeJob(b.ctx, evWS, jobID))
			resumed = true
		}
		worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(step)
	}
	job := b.job(jobID)
	require.True(t, finished(), "the job ended after %d passes: %+v", passes, job.Counts())
	require.False(t, downFrom.IsZero())
	require.False(t, killedAt.IsZero())
	require.True(t, paused && resumed)
	t.Logf("the Microsoft lane was started again %d times", restarts)
	t.Logf("%d passes, %d requests, checker down %s to %s, worker killed at %s in the %s lane",
		passes, si.total(), downFrom.Format("15:04:05"), downUntil.Format("15:04:05"), killedAt.Format("15:04:05"), killedLane)

	// ---- every row in exactly one end state ------------------------------------------------------
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state NOT IN ('passed', 'rejected', 'skipped', 'cancelled')`, jobID), "no row is left undecided")
	assert.Equal(t, len(rows)+counts["bad"],
		b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1`, jobID), "one row for each distinct address of the file")
	assertJobIdentity(t, b, jobID)

	// ---- the sum --------------------------------------------------------------------------------
	c := job.Counts()
	assert.Equal(t, c.Total, c.Inserted+c.Rejected+c.AlreadyInCRM+c.Suppressed+c.Cancelled, "total = inserted + rejected + already_in_crm + suppressed + cancelled")
	assert.Equal(t, fileRows-res.DuplicatesInFile-res.AlreadyInJob, c.Total, "and the total is the file less what the staging answer itself dropped")
	assert.Equal(t, counts["known"], c.AlreadyInCRM)
	assert.Equal(t, counts["supp"], c.Suppressed)
	assert.Zero(t, c.Cancelled)

	// ---- what each kind of address came to ---------------------------------------------------------
	rejectGroups := map[string]bool{domain.EmailValidationGroupGmail: true, domain.EmailValidationGroupApple: true, domain.EmailValidationGroupOther: true}
	for _, r := range rows {
		state, attempts, doubts, _, code := b.rowRaw(jobID, r.email)
		if r.group == domain.EmailValidationGroupYahoo && r.kind != "known" && r.kind != "supp" {
			// Yahoo cannot be checked: its people are added as not checked, whatever the file
			// meant (the people the workspace already knows, or refuses, are still their own case).
			assert.Equal(t, domain.EmailValidationRowPassed, state, "yahoo %s", r.kind)
			assert.Equal(t, domain.EmailValidationReasonNotChecked, code, "yahoo %s", r.kind)
			continue
		}
		switch r.kind {
		case "safe", "risky", "slow", "rate":
			assert.Equal(t, domain.EmailValidationRowPassed, state, "%s", r.kind)
		case "invalid":
			assert.Equal(t, domain.EmailValidationRowRejected, state, "invalid")
			assert.Equal(t, domain.EmailValidationReasonInvalid, code)
		case "unknown", "noanswer", "skipped", "fault", "page":
			assert.Equal(t, 2, attempts, "%s: the try and the one retry, no more", r.kind)
			if rejectGroups[r.group] {
				assert.Equal(t, domain.EmailValidationRowRejected, state, "%s in %s", r.kind, r.group)
				want := domain.EmailValidationReasonNoAnswer
				if r.kind == "unknown" {
					want = domain.EmailValidationReasonUnknown
				}
				assert.Equal(t, want, code, "%s in %s", r.kind, r.group)
			} else {
				assert.Equal(t, domain.EmailValidationRowPassed, state, "%s in %s is added as not checked", r.kind, r.group)
			}
		case "tail":
			// Rejected, as invalid while the group's window allowed it, as in_doubt after six doubts.
			assert.Equal(t, domain.EmailValidationRowRejected, state, "tail")
			assert.Contains(t, []string{domain.EmailValidationReasonInvalid, domain.EmailValidationReasonInDoubt}, code)
		case "known":
			assert.Equal(t, domain.EmailValidationRowSkipped, state)
			assert.Equal(t, domain.EmailValidationReasonAlreadyContact, code)
		case "supp":
			assert.Equal(t, domain.EmailValidationRowSkipped, state)
			assert.Equal(t, domain.EmailValidationReasonSuppressed, code)
		}
		_ = doubts
	}

	// ---- the brake of the wave ---------------------------------------------------------------------
	// The group's answers turned mostly invalid and the brake held: some of the wave's invalid answers
	// were doubted (the row's doubts count), none of them rejected while it held, and every fine
	// person of the group, asked meanwhile, was let through (passed, checked above).
	doubted := 0
	for i := 0; i < 9; i++ {
		email := fmt.Sprintf("invalidwave%02d@%s", i, d8Domains[domain.EmailValidationGroupApple])
		if _, _, doubts, _, _ := b.rowRaw(jobID, email); doubts > 0 {
			doubted++
		}
	}
	assert.Greater(t, doubted, 0, "the brake fired: answers of the group that turned mostly invalid were doubted")
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND email LIKE 'safewave%' AND state <> 'passed'`, jobID),
		"the people of that group who are really fine were not rejected meanwhile")
	assert.Equal(t, 12, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND email LIKE 'safewave%' AND state = 'passed' AND result = 'safe'`, jobID))

	// The tail: some answers were acted on, the brake then held, and the rest ended as in_doubt,
	// never as invalid and never added as not checked; they are in the job's reject reasons.
	tailInDoubt := b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND email LIKE 'invalidtail%' AND reason_code = 'in_doubt'`, jobID)
	assert.Greater(t, tailInDoubt, 0, "the tail of a group that is all invalid ended as in_doubt")
	assert.Greater(t, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND email LIKE 'invalidtail%' AND reason_code = 'invalid'`, jobID), 0)
	assert.Equal(t, tailInDoubt, job.RejectReasons[domain.EmailValidationReasonInDoubt])
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contacts WHERE email LIKE 'invalidtail%'`))

	// ---- contacts and lists ------------------------------------------------------------------------
	inserted := b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state = 'passed'`, jobID)
	assert.Equal(t, c.Inserted, inserted)
	assert.Equal(t, counts["known"]+inserted, b.count(`SELECT COUNT(*) FROM contacts`), "the contacts that were there and every inserted row, nobody else")
	assert.Equal(t, inserted, b.count(`SELECT COUNT(*) FROM contacts c WHERE EXISTS (SELECT 1 FROM email_validation_rows r WHERE r.job_id = $1 AND r.email = c.email AND r.state = 'passed')`, jobID))
	for _, list := range lists {
		assert.Equal(t, inserted, b.count(`SELECT COUNT(*) FROM contact_lists WHERE list_id = $1`, list), "every inserted row is on %s", list)
		assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contact_lists cl WHERE cl.list_id = $1 AND NOT EXISTS (SELECT 1 FROM email_validation_rows r WHERE r.job_id = $2 AND r.email = cl.email AND r.state = 'passed')`, list, jobID), "and nobody else is on %s", list)
	}
	assert.Equal(t, counts["known"], b.count(`SELECT COUNT(*) FROM contact_lists WHERE list_id = 'oldlist'`), "the people already known kept their list and got no other")

	// ---- the checker's side: what it was asked, and when --------------------------------------------
	reqs := si.requests()
	var downAsks, rejectedWhileDown int
	for _, r := range reqs {
		if r.kind == "down" {
			downAsks++
			assert.True(t, !r.at.Before(downFrom) && r.at.Before(downUntil), "a refusal outside the ten minutes")
		}
	}
	assert.Greater(t, downAsks, 0, "the checker really was asked while it was down")
	rejectedWhileDown = b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state = 'rejected' AND checked_at >= $2 AND checked_at < $3`, jobID, downFrom, downUntil)
	assert.Zero(t, rejectedWhileDown, "nobody was rejected while the checker was down")

	// No address asked more than its tries allow. A 429, a refusal of the down checker and the check
	// the killed worker never finished are apart, and so is a check whose answer could not be used
	// because the control inbox could not be asked for just now (no slot): the control check owed
	// is asked first and the address again after it, so such a re-ask always has a control check
	// between it and the ask before. The control inbox is no row's.
	type ask struct {
		email string
		index int
	}
	var asks []ask
	controlAt := []int{}
	for i, r := range reqs {
		switch {
		case r.email == control && r.kind == "answer":
			controlAt = append(controlAt, i)
		case r.email == control || r.kind == "429" || r.kind == "down" || r.kind == "hung":
		default:
			asks = append(asks, ask{r.email, i})
		}
	}
	byAddress := map[string][]int{}
	for _, a := range asks {
		byAddress[a.email] = append(byAddress[a.email], a.index)
	}
	controlBetween := func(from, to int) bool {
		for _, c := range controlAt {
			if c > from && c < to {
				return true
			}
		}
		return false
	}
	for _, r := range rows {
		_, _, doubts, _, _ := b.rowRaw(jobID, r.email)
		if r.group == domain.EmailValidationGroupYahoo {
			continue // never asked: Yahoo cannot be checked
		}
		want := 0
		switch r.kind {
		case "safe", "risky", "slow", "rate":
			want = 1
		case "invalid", "tail":
			want = 1 + doubts
		case "unknown", "noanswer", "skipped", "fault", "page":
			want = 2
		}
		at := byAddress[r.email]
		excused := 0
		for i := 1; i < len(at); i++ {
			if controlBetween(at[i-1], at[i]) {
				excused++
			}
		}
		// An address whose check never answers (524) is a stall every time it is asked, and a stall costs no try (F4): the person charged is the one whose
		// check began a rest, so such an address is asked as often as the stalls of the others let it be that one, and ends all the same (asserted above:
		// no answer, after its two tries). Only its lower bound holds.
		if len(at) < want || (r.kind != "noanswer" && len(at) > want+excused) {
			t.Errorf("%s asked %d times, its tries allow %d (and %d re-asks after a control check)", r.kind, len(at), want, excused)
		}
	}

	// Never two checks in flight in one lane.
	assert.LessOrEqual(t, si.maxLive["port25"], 1, "two checks in flight in the port-25 lane")
	assert.LessOrEqual(t, si.maxLive["web"], 1, "two checks in flight in the web lane")

	// The paces hold: a group's own pace and the port-25 lane's four a minute, over every start.
	paces := map[string]int{domain.EmailValidationGroupGmail: 2, domain.EmailValidationGroupApple: 2, domain.EmailValidationGroupMicrosoft: 2, domain.EmailValidationGroupYahoo: 2, domain.EmailValidationGroupOther: 2}
	for i, r := range reqs {
		inGroup, inLane := 0, 0
		for j := 0; j <= i; j++ {
			o := reqs[j]
			if !o.at.After(r.at.Add(-time.Minute)) {
				continue
			}
			if o.group == r.group {
				inGroup++
			}
			if r.lane == "port25" && o.lane == "port25" {
				inLane++
			}
		}
		if inGroup > paces[r.group] {
			t.Fatalf("%d starts of the %s group within a minute at %s (pace %d)", inGroup, r.group, r.at.Format("15:04:05"), paces[r.group])
		}
		if inLane > domain.EmailValidationPort25LanePerMinute {
			t.Fatalf("%d port-25 starts within a minute at %s", inLane, r.at.Format("15:04:05"))
		}
	}

	// The killed worker left its lane's lease: the new worker asked nothing in that lane until it ran out.
	lease := 90*time.Second + 15*time.Second
	if killedLane == "web" {
		lease = 60*time.Second + 15*time.Second
	}
	for _, r := range reqs {
		if r.lane == killedLane && r.at.After(killedAt) && r.kind != "hung" {
			assert.False(t, r.at.Before(killedAt.Add(lease)), "the lane was asked at %s, inside the killed worker's lease", r.at.Format("15:04:05"))
		}
	}
}
