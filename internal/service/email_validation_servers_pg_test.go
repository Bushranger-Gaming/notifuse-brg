package service_test

// Several checker servers (any number): one upload is checked by all of them at once, each with its own pace, controls, stops and block-list look.
// Real PostgreSQL, the real worker with its clock set, and one local fake checker per server over HTTP. Never a real checker, never a provider.

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"net"
	"runtime/pprof"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// multiBed is the bed of the other tests with more than one checker server: server 1 is the bed's own probe, the others are added.
type multiBed struct {
	*evBed
	probes map[int]*evProbe
}

// newMultiBed is a bed with n servers (n of 1 is the bed as it always was).
func newMultiBed(t *testing.T, n int, settings domain.EmailValidationSettings) *multiBed {
	t.Helper()
	mb := &multiBed{evBed: newEvBed(t, "UTC", settings)}
	mb.probes = map[int]*evProbe{1: mb.probe}
	for id := 2; id <= n; id++ {
		mb.addServer(fmt.Sprintf("Checker %d", id))
	}
	return mb
}

// addServer adds a server with a fake checker of its own, as the owner's save would, and answers its id.
func (b *multiBed) addServer(name string) int {
	b.t.Helper()
	settings := b.mailSettings()
	id := max(settings.LastServerID, len(settings.AllServers())) + 1
	probe := newEvProbe(b.t, b.clock.Now)
	probe.tick = b.clock.Advance // a check of this server may take a while (slow), as the first server's may
	on := true
	settings.OtherServers = append(settings.OtherServers, domain.EmailValidationServer{
		ID: id, Name: name, EndpointURL: probe.server.URL, AccessClientID: "qa.access", AccessClientSecret: "qa-secret-value",
		ProbeIP: fmt.Sprintf("203.0.113.%d", id), Enabled: &on, ChecksPerMinute: settings.MailLanePerMinuteOf(),
	})
	settings.LastServerID = id
	b.probes[id] = probe
	return id
}

// setServer changes the entry of a server in the settings the worker reads.
func (b *multiBed) setServer(id int, change func(e *domain.EmailValidationServer)) {
	b.t.Helper()
	settings := b.mailSettings()
	if id == 1 {
		e := settings.AllServers()[0]
		change(&e)
		settings.ServerOff = !e.On()
		settings.MailLanePerMinute = e.ChecksPerMinute
		return
	}
	for i := range settings.OtherServers {
		if settings.OtherServers[i].ID == id {
			change(&settings.OtherServers[i])
			return
		}
	}
	b.t.Fatalf("no server %d", id)
}

func (b *multiBed) switchServer(id int, on bool) {
	b.t.Helper()
	b.setServer(id, func(e *domain.EmailValidationServer) { e.Enabled = &on })
}

func (b *multiBed) removeServer(id int) {
	b.t.Helper()
	settings := b.mailSettings()
	settings.OtherServers = slices.DeleteFunc(settings.OtherServers, func(e domain.EmailValidationServer) bool { return e.ID == id })
}

// gateOf is the gate of one server.
func (b *multiBed) gateOf(id int) domain.EmailValidationGate {
	b.t.Helper()
	gate, err := b.repo.ForServer(id).GateState(b.ctx, evWS, b.clock.Now().Format("2006-01-02"))
	require.NoError(b.t, err)
	return gate
}

// hotmailControlGoodFor makes the made-up control at hotmail.com good and fresh on a server's row, as newEvBed does for the first.
func (b *multiBed) hotmailControlGoodFor(id int) {
	b.t.Helper()
	b.exec(`
		INSERT INTO email_validation_state (id, mail_hotmail_control_at, mail_hotmail_control_state, mail_hotmail_control_check_id)
		VALUES ($2, $1, 'good', COALESCE((SELECT MAX(id) FROM email_validation_lane_checks WHERE lane = 'ms_mail' AND server = $2), 0))
		ON CONFLICT (id) DO UPDATE SET mail_hotmail_control_at = EXCLUDED.mail_hotmail_control_at,
			mail_hotmail_control_state = EXCLUDED.mail_hotmail_control_state, mail_hotmail_control_check_id = EXCLUDED.mail_hotmail_control_check_id,
			mail_hotmail_control_wanted = FALSE, mail_hotmail_control_accepted = 0`, b.clock.Now(), id)
}

// controlsGood: every server's made-up control is good and its control inbox has answered safe.
func (b *multiBed) controlsGood() {
	b.t.Helper()
	for id := range b.probes {
		b.hotmailControlGoodFor(id)
		require.NoError(b.t, b.repo.ForServer(id).EnsureServer(b.ctx, evWS))
		require.NoError(b.t, b.repo.ForServer(id).RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	}
}

// asksOf is what a server's checker was asked about, without the control inbox, the made-up controls and the people asked as proof.
func (b *multiBed) asksOf(id int) []evAsk {
	p := b.probes[id]
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []evAsk
	for _, a := range p.asked {
		if a.email == domain.EmailValidationTestAddress || evMadeUp(a.email) || evMadeUpHotmail(a.email) {
			continue
		}
		out = append(out, a)
	}
	return out
}

// allAsks is every person asked, over every server.
func (b *multiBed) allAsks() []string {
	var out []string
	for id := range b.probes {
		for _, a := range b.asksOf(id) {
			out = append(out, a.email)
		}
	}
	sort.Strings(out)
	return out
}

// runAll is run with the counters checked after every pass.
func (b *multiBed) runAll(jobID string, passes int, step time.Duration, done func() bool) {
	b.t.Helper()
	for i := 0; i < passes; i++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.countersAddUp(jobID)
		if done != nil && done() {
			return
		}
		b.clock.Advance(step)
	}
}

func (b *multiBed) finished(jobID string) func() bool {
	return func() bool { return b.job(jobID).State == domain.EmailValidationJobFinished }
}

// mixedPeople is n people at three providers that are asked by port 25 (Gmail, iCloud and the rest), in the file's order.
func mixedPeople(n int) []string {
	hosts := []string{"gmail.com", "icloud.com", "example.test"}
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("person%d@%s", i+1, hosts[i%3])
	}
	return out
}

// providerOf is the pace key a person is asked under.
func providerOf(email string) string {
	return domain.EmailValidationGroupOf(email, nil)
}

// startsPer counts a server's asks per provider.
func startsPer(asks []evAsk, since, until time.Time) map[string]int {
	out := map[string]int{}
	for _, a := range asks {
		if !a.at.Before(since) && a.at.Before(until) {
			out[providerOf(a.email)]++
		}
	}
	return out
}

// T1: a job of 40 people at mixed providers is checked by every server at once: nobody is asked twice, nobody passes his server's own limit in any 60
// seconds, and the counters add up after every pass. (The number of servers is a parameter: two and three.)
func TestServers_T1_OneJobIsCheckedByAllServersAtOnce(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(fmt.Sprintf("%d servers", n), func(t *testing.T) {
			settings := defaultEvSettings()
			settings.MailLanePerMinute = 3
			b := newMultiBed(t, n, settings)
			b.setServer(2, func(e *domain.EmailValidationServer) { e.ChecksPerMinute = 2 })
			people := mixedPeople(40)
			res := b.upload("mixed", people...)
			b.runAll(res.JobID, 800, 5*time.Second, b.finished(res.JobID))
			require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())

			for id := 1; id <= n; id++ {
				assert.NotEmpty(t, b.asksOf(id), "server %d asked", id)
				t.Logf("server %d asked %d people, rows answered %d", id, len(b.asksOf(id)), b.rowsOfServer(id))
			}
			want := slices.Clone(people)
			sort.Strings(want)
			var got []string
			for _, email := range b.allAsks() {
				got = append(got, email)
			}
			assert.Equal(t, want, got, "everybody asked, and nobody asked twice")
			assert.LessOrEqual(t, mostInAMinute(b.asksOf(1)), 3, "server 1 never passes its own 3 a minute")
			assert.LessOrEqual(t, mostInAMinute(b.asksOf(2)), 2, "server 2 never passes its own 2 a minute")
			for id := 3; id <= n; id++ {
				assert.LessOrEqual(t, mostInAMinute(b.asksOf(id)), 3, "server %d never passes its own number a minute", id)
			}
			job := b.job(res.JobID)
			assert.Equal(t, 40, job.PassedRisky+job.PassedSafe)
			b.countersAddUp(res.JobID)
		})
	}
}

// ownRowsOf: the number of rows whose last answer a server gave.
func (b *multiBed) rowsOfServer(id int) int {
	return b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE server = $1 AND stage = 'probe'`, id)
}

var _ = strings.Contains

// mostPerProviderInAMinute is the most starts of one provider by one server within any rolling minute.
func mostPerProviderInAMinute(asks []evAsk) int {
	by := map[string][]evAsk{}
	for _, a := range asks {
		by[providerOf(a.email)] = append(by[providerOf(a.email)], a)
	}
	most := 0
	for _, list := range by {
		most = max(most, mostInAMinute(list))
	}
	return most
}

// levelWithin says every server's share of a provider is within 3 of an equal split.
func levelWithin(t *testing.T, counts map[int]map[string]int, n int, label string) {
	t.Helper()
	for _, provider := range []string{"gmail", "apple", "other"} {
		sum := 0
		for id := 1; id <= n; id++ {
			sum += counts[id][provider]
		}
		for id := 1; id <= n; id++ {
			assert.InDelta(t, float64(sum)/float64(n), float64(counts[id][provider]), 3, "%s: server %d's share of %s is within 3 of an equal split: %v", label, id, provider, counts)
		}
	}
}

// T1 (the split): 300 people at mixed providers (400 would not fit in the hour the starts are counted over, at these paces) are split equally over the
// servers that can ask, provider by provider; while one server is stopped for a while in the middle the others keep their own pace per provider and do
// not double it; afterwards all are level again, without a pause.
func TestServers_T1_EveryProviderIsSplitEquallyAndAStoppedServerLeavesTheOthersTheirOwnPace(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(fmt.Sprintf("%d servers", n), func(t *testing.T) {
			settings := defaultEvSettings()
			settings.MailLanePerMinute = 3
			b := newMultiBed(t, n, settings)
			// The servers are not alike: server 1 is asked 3 a minute, the others 4. Left alone the faster ones would take more of every provider.
			own := map[int]int{1: 3}
			for id := 2; id <= n; id++ {
				b.setServer(id, func(e *domain.EmailValidationServer) { e.ChecksPerMinute = 4 })
				own[id] = 4
			}
			people := mixedPeople(300)
			res := b.upload("split", people...)
			step := 6 * time.Second
			var stoppedFrom, resumedAt time.Time
			const stopPass, resumePass = 100, 200
			for pass := 0; pass < 2000; pass++ {
				switch pass {
				case stopPass:
					b.switchServer(n, false)
					stoppedFrom = b.clock.Now()
				case resumePass:
					b.switchServer(n, true)
					resumedAt = b.clock.Now()
				}
				b.worker.ProcessWorkspace(b.ctx, b.ws)
				if b.job(res.JobID).State == domain.EmailValidationJobFinished {
					break
				}
				b.clock.Advance(step)
			}
			require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
			b.countersAddUp(res.JobID)
			assert.Equal(t, 300, len(b.allAsks()), "everybody was asked, once")

			far := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
			// Before the stop every provider is split equally.
			before := map[int]map[string]int{}
			for id := 1; id <= n; id++ {
				before[id] = startsPer(b.asksOf(id), time.Time{}, stoppedFrom)
				assert.Greater(t, before[id]["gmail"]+before[id]["apple"]+before[id]["other"], 15, "server %d asked", id)
			}
			levelWithin(t, before, n, "before the stop")
			// While one is stopped the others keep their own pace per provider: never more than 2 of a provider a minute (the group's pace), and
			// never more than their own number in all, each: nobody takes over the share of the one that is not asking.
			for id := 1; id < n; id++ {
				during := slices.DeleteFunc(slices.Clone(b.asksOf(id)), func(a evAsk) bool { return a.at.Before(stoppedFrom) || !a.at.Before(resumedAt) })
				assert.NotEmpty(t, during, "server %d goes on while server %d is stopped", id, n)
				assert.LessOrEqual(t, mostPerProviderInAMinute(during), 2, "server %d does not double its pace per provider", id)
				assert.LessOrEqual(t, mostInAMinute(during), own[id], "server %d keeps its own limit in all", id)
			}
			assert.Empty(t, slices.DeleteFunc(slices.Clone(b.asksOf(n)), func(a evAsk) bool { return a.at.Before(stoppedFrom.Add(time.Minute)) || !a.at.Before(resumedAt) }), "the stopped server asks nothing")
			// After it is back: level again (counted from its return), and nobody was held back for minutes to let it catch up.
			after := map[int]map[string]int{}
			for id := 1; id <= n; id++ {
				after[id] = startsPer(b.asksOf(id), resumedAt, far)
			}
			levelWithin(t, after, n, "after it is back")
			for id := 1; id <= n; id++ {
				asks := slices.DeleteFunc(slices.Clone(b.asksOf(id)), func(a evAsk) bool { return a.at.Before(resumedAt) })
				require.NotEmpty(t, asks, "server %d asks after the return", id)
				assert.Less(t, asks[0].at.Sub(resumedAt), 2*time.Minute, "server %d goes on at once, nobody is paused to let another catch up", id)
				for i := 1; i < len(asks); i++ {
					if asks[i-1].at.Before(resumedAt.Add(20 * time.Minute)) {
						assert.LessOrEqual(t, asks[i].at.Sub(asks[i-1].at), 3*time.Minute, "server %d is not held back for minutes", id)
					}
				}
			}
		})
	}
}

// ---- the mail-server lane with several servers ---------------------------------------------------------------------------------------

// rowFacts is what the tests read of a row about its servers.
type rowFacts struct {
	State, Reason, Lane string
	Server              int
	FirstServer         *int
	Attempts            int
	RetryAt             *time.Time
}

func (b *multiBed) facts(jobID, email string) rowFacts {
	b.t.Helper()
	var f rowFacts
	var reason, lane *string
	require.NoError(b.t, b.db.QueryRow(`SELECT state, reason_code, lane, server, first_server, attempts, retry_at FROM email_validation_rows WHERE job_id = $1 AND email = $2`,
		jobID, email).Scan(&f.State, &reason, &lane, &f.Server, &f.FirstServer, &f.Attempts, &f.RetryAt))
	if reason != nil {
		f.Reason = *reason
	}
	if lane != nil {
		f.Lane = *lane
	}
	return f
}

// mailBed is a bed of n servers that ask hotmail.com by the mail server, every server's controls good and its control inbox answered safe.
func newMailBed(t *testing.T, n int) *multiBed {
	t.Helper()
	b := newMultiBed(t, n, evMailSettings(true, true, 4))
	b.controlsGood()
	return b
}

// only leaves exactly these servers on.
func (b *multiBed) only(ids ...int) {
	b.t.Helper()
	for id := range b.probes {
		b.switchServer(id, slices.Contains(ids, id))
	}
}

// runOn makes passes in which only these servers work their lanes until done (or the passes run out). The others stay switched on in the settings:
// they can ask, they just do not in these passes.
func (b *multiBed) runOn(ids []int, passes int, step time.Duration, done func() bool) {
	b.t.Helper()
	for i := 0; i < passes; i++ {
		b.worker.ProcessWorkspaceServers(b.ctx, b.ws, ids...)
		if done != nil && done() {
			return
		}
		b.clock.Advance(step)
	}
}

// refusedBy makes a server's checker answer every address of the lane as refused ("dual" people: the others answer them as they are named).
func (b *multiBed) answers(id int, as func(email string) string) {
	p := b.probes[id]
	p.mu.Lock()
	p.kind = as
	p.mu.Unlock()
}

func dualAnswers(local string) func(string) string {
	return func(email string) string {
		if strings.HasPrefix(email, "dual") {
			return local
		}
		return ""
	}
}

// R4: the second check of a refused person goes to whichever server is free and allowed to ask. A first no of one server (confirmed by a good answer
// of that server) and, at least ask_again_hours later, a second no of another (confirmed by a good answer of that one) is a reject: two addresses were
// refused, each while its server was answered. Both ways round, and with the same server twice it stays what it was.
func TestServers_T3_TheSecondCheckGoesToWhicheverServerIsFree(t *testing.T) {
	for _, order := range [][2]int{{1, 2}, {2, 1}, {1, 1}} {
		t.Run(fmt.Sprintf("first no by %d, second by %d", order[0], order[1]), func(t *testing.T) {
			first, second := order[0], order[1]
			b := newMailBed(t, 2)
			person := "mmrefused1@hotmail.com"
			good := mailFile("mmsafe", "hotmail.com", 1, 6)
			res := b.upload("one", append([]string{person}, good[:3]...)...)
			b.runOn([]int{first}, 300, 20*time.Second, func() bool { return b.facts(res.JobID, person).Reason == domain.EmailValidationReasonMSInvalidOnce })
			f := b.facts(res.JobID, person)
			require.Equal(t, domain.EmailValidationReasonMSInvalidOnce, f.Reason, "the first no is confirmed by a good answer of the same server: a note\n%s", b.log.text())
			assert.Equal(t, first, f.Server)
			require.NotNil(t, f.FirstServer)
			assert.Equal(t, first, *f.FirstServer, "the note says whose refusal it was")
			assert.Equal(t, 1, b.probes[first].askedFor(person))

			// ask_again_hours later the second check is asked by the other server, which says no too; a good answer of that server confirms it.
			b.clock.Advance(13 * time.Hour)
			res2 := b.upload("two", good[3:]...)
			b.runOn([]int{second}, 600, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
			f = b.facts(res.JobID, person)
			assert.Equal(t, domain.EmailValidationRowRejected, f.State, "two refusals, each while its server was answered: rejected\n%s", b.log.text())
			assert.Equal(t, second, f.Server)
			for _, a := range append(b.asksOf(1), b.asksOf(2)...) {
				if a.email == person {
					t.Logf("asked at %s", a.at.Format("15:04:05"))
				}
			}
			assert.Equal(t, 2, b.probes[1].askedFor(person)+b.probes[2].askedFor(person), "asked twice in all")
			if first != second {
				assert.Equal(t, 1, b.probes[first].askedFor(person), "once by each")
				assert.Equal(t, 1, b.probes[second].askedFor(person), "once by each")
			}
			_ = res2
			assert.Equal(t, 1, b.count(`SELECT COUNT(*) FROM email_suppressions`), "only the one who was rejected is on the list")
		})
	}
}

// ---- the rules on rows, one by one -----------------------------------------------------------------------------------------------------

// seedRow makes the row of a person look as it does at a point of the story: the state, the marker, the server whose last answer it is, the server whose
// refusal the note is (nil: none), the tries and the time. The people are in the job already (upload).
func (b *multiBed) seedRow(jobID, email, state, reason string, server int, first *int, attempts int, retryAt time.Time) {
	b.t.Helper()
	var reasonArg any
	if reason != "" {
		reasonArg = reason
	}
	b.exec(`UPDATE email_validation_rows SET state = $3, reason_code = $4, server = $5, first_server = $6, attempts = $7, retry_at = $8, lane = 'ms_mail', provider_group = 'microsoft'
		WHERE job_id = $1 AND email = $2`, jobID, email, state, reasonArg, server, first, attempts, retryAt)
	b.fixCounters(jobID)
}

// fixCounters makes the job's counters what its rows say (the rows were set by hand).
func (b *multiBed) fixCounters(jobID string) {
	b.t.Helper()
	b.exec(`UPDATE email_validation_jobs j SET
		n_staged = (SELECT COUNT(*) FROM email_validation_rows WHERE job_id = j.id AND state = 'staged'),
		n_waiting = (SELECT COUNT(*) FROM email_validation_rows WHERE job_id = j.id AND state = 'waiting'),
		n_retry = (SELECT COUNT(*) FROM email_validation_rows WHERE job_id = j.id AND state = 'retry'),
		pending_groups = jsonb_build_object('microsoft', (SELECT COUNT(*) FROM email_validation_rows WHERE job_id = j.id AND state IN ('waiting', 'retry')))
		WHERE id = $1`, jobID)
}

func intRef(n int) *int { return &n }

// T4 (R2): a good answer of one server confirms no refusal of another; the confirmed ones are decided by the server that refused, through its guard.
func TestServers_T4_AGoodAnswerOfOneServerConfirmsNoRefusalOfAnother(t *testing.T) {
	b := newMailBed(t, 2)
	rules := b.mailSettings().MicrosoftMailServer
	rules.RefusalsInARow = 20
	refused2 := "mmrefused1@hotmail.com"
	res := b.upload("r2", append([]string{refused2}, mailFile("mmsafe", "hotmail.com", 1, 8)...)...)
	b.exec(`UPDATE email_validation_rows SET state = 'approved' WHERE job_id = $1 AND email <> $2`, res.JobID, refused2) // out of the way: nobody else is asked
	b.fixCounters(res.JobID)
	// Server 2 is refused: the person waits for a good answer of server 2.
	b.runOn([]int{2}, 30, 10*time.Second, func() bool {
		return b.facts(res.JobID, refused2).Reason == domain.EmailValidationReasonMSInvalidWaiting
	})
	f := b.facts(res.JobID, refused2)
	require.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, f.Reason, "%s", b.log.text())
	require.Equal(t, 2, f.Server)

	// Good answers of server 1: they confirm nobody of server 2.
	other := b.upload("good1", mailFile("mmsafe", "hotmail.com", 20, 6)...)
	b.runOn([]int{1}, 60, 10*time.Second, func() bool { return b.job(other.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(other.JobID).State, "%s", b.log.text())
	assert.NotEmpty(t, b.asksOf(1))
	f = b.facts(res.JobID, refused2)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, f.Reason, "a good answer of server 1 confirms no refusal of server 2")
	assert.Equal(t, domain.EmailValidationRowWaiting, f.State)

	// The refusal that server 2 got is confirmed by a good answer of server 2, and by that alone.
	n, err := b.repo.ForServer(1).ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	assert.Zero(t, n, "ConfirmMailInvalid of server 1 takes no row of server 2")
	n, err = b.repo.ForServer(2).ConfirmMailInvalid(b.ctx, evWS, b.clock.Now())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, domain.EmailValidationReasonMSInvalidConfirmed, b.facts(res.JobID, refused2).Reason)

	// The newest "invalid" that waits, and whether one waits at all, are each server's own.
	b.seedRow(res.JobID, refused2, "waiting", domain.EmailValidationReasonMSInvalidWaiting, 2, nil, 0, b.clock.Now().Add(20*time.Hour))
	has1, err := b.repo.ForServer(1).HasMailInvalidWaiting(b.ctx, evWS)
	require.NoError(t, err)
	has2, err := b.repo.ForServer(2).HasMailInvalidWaiting(b.ctx, evWS)
	require.NoError(t, err)
	assert.False(t, has1)
	assert.True(t, has2)
	at1, err := b.repo.ForServer(1).NewestMailInvalidAt(b.ctx, evWS)
	require.NoError(t, err)
	assert.Nil(t, at1)

	// A confirmed second refusal of server 2 is decided by server 2 only: server 1's housekeeping leaves it alone.
	b.seedRow(res.JobID, refused2, "waiting", domain.EmailValidationReasonMSInvalidConfirmedAgain, 2, intRef(1), 1, b.clock.Now().Add(-time.Minute))
	b.runOn([]int{1}, 6, 10*time.Second, nil)
	assert.Equal(t, domain.EmailValidationRowWaiting, b.facts(res.JobID, refused2).State, "server 1 does not decide what server 2's refusal was")
	b.runOn([]int{2}, 6, 10*time.Second, func() bool { return b.facts(res.JobID, refused2).State == domain.EmailValidationRowRejected })
	assert.Equal(t, domain.EmailValidationRowRejected, b.facts(res.JobID, refused2).State, "%s", b.log.text())
}

// T3 (R3): a proven spell on a server takes back what that server noted and nothing else, crossing cases one by one.
func TestServers_T3_ASpellTakesBackWhatItsServerNotedAndNothingElse(t *testing.T) {
	spell := domain.EmailValidationMailStopRefusalsText(6)
	setup := func(t *testing.T) (*multiBed, string, time.Time) {
		b := newMailBed(t, 2)
		res := b.upload("spell", mailFile("mmsafe", "hotmail.com", 1, 8)...)
		return b, res.JobID, b.clock.Now()
	}
	stopOn := func(b *multiBed, server int) {
		b.t.Helper()
		stop, err := b.repo.ForServer(server).WithPeers(true).StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), spell, b.mailSettings().MailRestsOf())
		require.NoError(b.t, err)
		require.True(b.t, stop.Stopped)
	}
	young := func(now time.Time) time.Time { return now.Add(9 * time.Hour) }

	t.Run("young note by 1 + spell on 1: gone", func(t *testing.T) {
		b, job, now := setup(t)
		p := "mmsafe1@hotmail.com"
		b.seedRow(job, p, "retry", domain.EmailValidationReasonMSInvalidOnce, 1, intRef(1), 1, young(now))
		stopOn(b, 1)
		f := b.facts(job, p)
		assert.Empty(t, f.Reason, "the note of server 1 is taken back by a spell on server 1")
		assert.Nil(t, f.FirstServer, "and with it the server of the note")
		assert.Equal(t, 1, f.Attempts, "the tries stay")
	})
	t.Run("young note by 1 + spell on 2: stays", func(t *testing.T) {
		b, job, now := setup(t)
		p := "mmsafe1@hotmail.com"
		b.seedRow(job, p, "retry", domain.EmailValidationReasonMSInvalidOnce, 1, intRef(1), 1, young(now))
		stopOn(b, 2)
		f := b.facts(job, p)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, f.Reason, "server 2's spell takes back nothing server 1 noted")
		require.NotNil(t, f.FirstServer)
		assert.Equal(t, 1, *f.FirstServer)
		assert.Equal(t, young(now).Unix(), f.RetryAt.Unix(), "and moves nobody's time: another server may go on asking")
	})
	t.Run("note by 1 + second no by 2 + spell on 1: the note was due already and stays", func(t *testing.T) {
		b, job, now := setup(t)
		p := "mmsafe1@hotmail.com"
		// The second check was asked by server 2, which said no too and was confirmed; server 1's note was due before that.
		b.seedRow(job, p, "waiting", domain.EmailValidationReasonMSInvalidConfirmedAgain, 2, intRef(1), 1, now.Add(-time.Hour))
		stopOn(b, 1)
		f := b.facts(job, p)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidConfirmedAgain, f.Reason, "a spell on server 1 takes nothing of what server 2 refused")
		assert.Equal(t, domain.EmailValidationRowWaiting, f.State)
	})
	t.Run("note by 1 + second no by 2 + spell on 2: the note stays, the second refusal goes", func(t *testing.T) {
		b, job, now := setup(t)
		p, p2 := "mmsafe1@hotmail.com", "mmsafe2@hotmail.com"
		b.seedRow(job, p, "waiting", domain.EmailValidationReasonMSInvalidConfirmedAgain, 2, intRef(1), 1, now.Add(-time.Hour))
		b.seedRow(job, p2, "waiting", domain.EmailValidationReasonMSInvalidWaitingAgain, 2, intRef(1), 1, now.Add(20*time.Hour))
		stopOn(b, 2)
		f := b.facts(job, p)
		assert.Equal(t, domain.EmailValidationRowRetry, f.State, "the confirmed second refusal of server 2 is a second check again")
		assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, f.Reason, "the note (server 1's refusal) stays")
		require.NotNil(t, f.FirstServer)
		assert.Equal(t, 1, *f.FirstServer, "and it is still server 1's")
		assert.Equal(t, 1, f.Attempts, "the tries stay")
		assert.WithinDuration(t, now.Add(2*time.Hour), *f.RetryAt, time.Second, "another server can ask: due 2 hours after the stop")
		// The one that still waits for its confirmation ends its wait with the rest, as it always did (the answers that made a stop of refusals in a
		// row are never confirmed); the note it remembers is still server 1's.
		f2 := b.facts(job, p2)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidWaitingAgain, f2.Reason)
		require.NotNil(t, f2.FirstServer)
		assert.Equal(t, 1, *f2.FirstServer)
	})
	t.Run("a first confirmation of the spell's server is an ordinary waiting row again, another server's is not", func(t *testing.T) {
		b, job, now := setup(t)
		mine, theirs := "mmsafe1@hotmail.com", "mmsafe2@hotmail.com"
		b.seedRow(job, mine, "waiting", domain.EmailValidationReasonMSInvalidConfirmed, 2, nil, 0, now)
		b.seedRow(job, theirs, "waiting", domain.EmailValidationReasonMSInvalidConfirmed, 1, nil, 0, now)
		stopOn(b, 2)
		assert.Empty(t, b.facts(job, mine).Reason)
		assert.Equal(t, domain.EmailValidationReasonMSInvalidConfirmed, b.facts(job, theirs).Reason)
	})
	t.Run("alone, the stop moves the second checks as it always did", func(t *testing.T) {
		b, job, now := setup(t)
		p := "mmsafe1@hotmail.com"
		b.seedRow(job, p, "retry", "", 1, nil, 1, now.Add(time.Hour))
		stop, err := b.repo.ForServer(1).StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, now, spell, b.mailSettings().MailRestsOf())
		require.NoError(t, err)
		assert.False(t, b.facts(job, p).RetryAt.Before(stop.RestUntil.Add(domain.EmailValidationLaneRetryAfterRest)), "with one server able to ask every second check is behind the rest")
		// With another server able to ask they are not moved.
		b2, job2, now2 := setup(t)
		b2.seedRow(job2, p, "retry", "", 1, nil, 1, now2.Add(time.Hour))
		stopOn(b2, 1)
		assert.WithinDuration(t, now2.Add(time.Hour), *b2.facts(job2, p).RetryAt, time.Second, "another server may go on asking them")
	})
}

// T5 (R5, R6): a note is never moved earlier, whichever server stops, resumes or is started by hand; with another server able to ask nothing is moved, and
// the server that rested does not ask second checks before RetryAfterRest after it went on.
func TestServers_T5_ANoteIsNeverMovedEarlierAndAServerThatRestedWaitsBeforeSecondChecks(t *testing.T) {
	rests := func(b *multiBed) domain.EmailValidationLaneRests { return b.mailSettings().MailRestsOf() }
	for _, peers := range []bool{false, true} {
		t.Run(fmt.Sprintf("another server can ask: %v", peers), func(t *testing.T) {
			b := newMailBed(t, 2)
			res := b.upload("notes", mailFile("mmsafe", "hotmail.com", 1, 6)...)
			now := b.clock.Now()
			note, plain := "mmsafe1@hotmail.com", "mmsafe2@hotmail.com"
			b.seedRow(res.JobID, note, "retry", domain.EmailValidationReasonMSInvalidOnce, 1, intRef(1), 1, now.Add(30*time.Hour))
			b.seedRow(res.JobID, plain, "retry", "", 1, nil, 1, now.Add(time.Minute))
			repo := b.repo.ForServer(2).WithPeers(peers)
			_, err := repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, now, domain.EmailValidationMailStopRefusalsText(6), rests(b))
			require.NoError(t, err)
			// A start by hand.
			require.NoError(t, repo.RestartLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, "owner", "tested", now.Add(time.Hour), rests(b)))
			assert.False(t, b.facts(res.JobID, note).RetryAt.Before(now.Add(30*time.Hour)), "a start by hand moves no note earlier")
			// A stop and a resume by itself.
			_, err = repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, now.Add(2*time.Hour), domain.EmailValidationMailStopRefusalsText(6), rests(b))
			require.NoError(t, err)
			resumed, err := repo.ResumeLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, now.Add(100*time.Hour), rests(b))
			require.NoError(t, err)
			require.True(t, resumed)
			assert.False(t, b.facts(res.JobID, note).RetryAt.Before(now.Add(30*time.Hour)), "a resume moves no note earlier")
			if peers {
				assert.WithinDuration(t, now.Add(time.Minute), *b.facts(res.JobID, plain).RetryAt, time.Second, "with another server able to ask the second checks are not moved")
				// The server that rested asks no second check for 2 hours after it went on; the other server does.
				has2, err := repo.HasProbeWork(b.ctx, evWS, now.Add(100*time.Hour+time.Hour), domain.EmailValidationLaneMicrosoftMail, nil)
				require.NoError(t, err)
				assert.False(t, has2, "server 2 went on an hour ago: no second check yet")
				has2, err = repo.HasProbeWork(b.ctx, evWS, now.Add(100*time.Hour+3*time.Hour), domain.EmailValidationLaneMicrosoftMail, nil)
				require.NoError(t, err)
				assert.True(t, has2, "two hours after it went on it asks them")
				has1, err := b.repo.ForServer(1).WithPeers(true).HasProbeWork(b.ctx, evWS, now.Add(100*time.Hour+time.Hour), domain.EmailValidationLaneMicrosoftMail, nil)
				require.NoError(t, err)
				assert.True(t, has1, "server 1 did not rest: it asks the second checks that are due")
			} else {
				assert.False(t, b.facts(res.JobID, plain).RetryAt.Before(now.Add(100*time.Hour).Add(domain.EmailValidationLaneRetryAfterRest)), "alone, the second checks come two hours after the resume, as always")
			}
		})
	}
}

// T6 (R7, R8): the daily cap and the people passed because Microsoft accepts everything are ONE number over all servers, checked and counted atomically:
// servers asking at the same moment, many rounds, never go over it by one.
func TestServers_T6_TheDailyCapAndTheAcceptsAllLimitAreOneNumberOverAllServers(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(fmt.Sprintf("%d servers, the daily cap", n), func(t *testing.T) {
			b := newMultiBed(t, n, defaultEvSettings())
			for id := 1; id <= n; id++ {
				require.NoError(t, b.repo.ForServer(id).EnsureServer(b.ctx, evWS))
			}
			const capacity, rounds = 7, 40
			for round := 0; round < rounds; round++ {
				day := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, round)
				now := day.Add(12 * time.Hour)
				var acquired int32
				var wg sync.WaitGroup
				start := make(chan struct{})
				for id := 1; id <= n; id++ {
					wg.Add(1)
					go func(id int) {
						defer wg.Done()
						<-start
						repo := b.repo.ForServer(id)
						for try := 0; try < 12; try++ {
							// A distinct minute for every try, so that only the cap is what stops a server (a server's own number a minute is its own).
							at := now.Add(time.Duration(try) * time.Minute * 2)
							slot, err := repo.AcquireProbeSlot(b.ctx, evWS, domain.EmailValidationSlotRequest{
								Now: at, Lane: domain.EmailValidationLanePort25, LanePace: 4, Group: "gmail", GroupPace: 100, GroupWindow: time.Minute,
								Lease: time.Second, Day: day.Format("2006-01-02"), DailyCap: capacity, Token: fmt.Sprintf("t-%d-%d-%d", round, id, try),
							})
							if err != nil {
								t.Errorf("acquire: %v", err)
								return
							}
							if slot.Acquired {
								atomic.AddInt32(&acquired, 1)
								_ = repo.ReleaseProbeSlot(b.ctx, evWS, fmt.Sprintf("t-%d-%d-%d", round, id, try), false)
							}
						}
					}(id)
				}
				close(start)
				wg.Wait()
				require.EqualValues(t, capacity, acquired, "round %d: the cap is one number over all servers: exactly %d, never one more", round, capacity)
				sum := b.count(`SELECT COALESCE(SUM(probes_today), 0) FROM email_validation_state WHERE day = $1::date`, day.Format("2006-01-02"))
				assert.Equal(t, capacity, sum, "each row keeps its own count, which add up")
			}
		})
		t.Run(fmt.Sprintf("%d servers, Microsoft accepts everything", n), func(t *testing.T) {
			b := newMultiBed(t, n, evMailSettings(true, true, 4))
			const limit, rounds = 5, 25
			for id := 1; id <= n; id++ {
				require.NoError(t, b.repo.ForServer(id).EnsureServer(b.ctx, evWS))
			}
			for round := 0; round < rounds; round++ {
				day := time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, round)
				var allowed int32
				var wg sync.WaitGroup
				start := make(chan struct{})
				for id := 1; id <= n; id++ {
					wg.Add(1)
					go func(id int) {
						defer wg.Done()
						<-start
						for try := 0; try < 10; try++ {
							// The server that would go over rests, as it does today; the others go on.
							pass, err := b.repo.ForServer(id).WithPeers(true).PassAcceptsAll(b.ctx, evWS, day.Add(time.Hour), day.Format("2006-01-02"), limit, b.mailSettings().MailRestsOf())
							if err != nil {
								t.Errorf("pass: %v", err)
								return
							}
							if pass.Allowed {
								atomic.AddInt32(&allowed, 1)
							}
						}
					}(id)
				}
				close(start)
				wg.Wait()
				require.EqualValues(t, limit, allowed, "round %d: at most %d people a day over all servers together", round, limit)
				b.exec(`UPDATE email_validation_state SET mail_stopped = FALSE, mail_rest_hours = 0`)
			}
		})
	}
}

// ---- a server that can not ask strands nobody ---------------------------------------------------------------------------------------

// evListedFor answers the block lists as a resolver that lists one IP only (and answers the canary, as a working list does).
type evListedFor struct{ ip string }

func (d *evListedFor) LookupHost(_ context.Context, host string) ([]string, error) {
	for _, zone := range []string{"zen.spamhaus.org", "b.barracudacentral.org"} {
		if !strings.HasSuffix(host, "."+zone) {
			continue
		}
		name := strings.TrimSuffix(host, "."+zone)
		if name == "2.0.0.127" {
			return []string{"127.0.0.2"}, nil
		}
		parts := strings.Split(d.ip, ".")
		if len(parts) == 4 && name == parts[3]+"."+parts[2]+"."+parts[1]+"."+parts[0] {
			return []string{"127.0.0.2"}, nil
		}
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// duals are people that server 2 refuses and the others answer safe.
func duals(n int) []string { return mailFile("dual", "hotmail.com", 1, n) }

// noOneIsAskedByTwoServersAtOnce: no person is asked by two servers at the very same moment (a row in work is invisible to the other server).
func (b *multiBed) noOneIsAskedByTwoServersAtOnce() {
	b.t.Helper()
	seen := map[string]int{}
	for id := range b.probes {
		for _, a := range b.asksOf(id) {
			key := a.email + "@" + a.at.Format(time.RFC3339Nano)
			if other, dup := seen[key]; dup && other != id {
				b.t.Errorf("%s was asked by server %d and server %d at the same moment", a.email, other, id)
			}
			seen[key] = id
		}
	}
}

// T7 (R10): a server that can not ask strands nobody. Server 2 refuses the people of a job (they wait for a good answer of server 2) and then can not ask:
// it is switched off with a check in flight, taken out of the settings, blocked by a fault, hangs (the connection is cut each time), or fails with a 5xx each
// time for an hour. Every person ends decided by the others, the tries are right (none was used by the refusals, one by the answer), nobody is rejected,
// and nobody is asked by two servers at once.
func TestServers_T7_AServerThatCanNotAskStrandsNobody(t *testing.T) {
	people := append(duals(4), mailFile("mmsafe", "hotmail.com", 1, 6)...)
	kills := map[string]func(b *multiBed){
		"switched off with a check in flight": nil, // below: needs a check that is in flight
		"taken out of the settings":           func(b *multiBed) { b.removeServer(2) },
		"blocked by a fault": func(b *multiBed) {
			b.exec(`UPDATE email_validation_state SET blocked_reason = 'a fault', blocked_at = $1 WHERE id = 2`, b.clock.Now())
		},
		"its address is on the block list for an hour": func(b *multiBed) {
			b.svc.SetDNSBLResolver(&evListedFor{ip: "203.0.113.2"})
			b.clock.Advance(6 * time.Minute)          // the last look at the block list is older than the five minutes it is kept
			b.runOn([]int{2}, 2, 20*time.Second, nil) // it sees the listing and asks nothing new
			require.NotNil(b.t, b.gateOf(2).IPListedAt, "server 2 saw its address listed")
			b.clock.Advance(61 * time.Minute)
		},
		"the connection hangs for an hour": func(b *multiBed) {
			b.clock.Advance(time.Minute)
			b.probes[2].delay = 600 * time.Millisecond
			b.worker.SetProbeTimeout(150 * time.Millisecond)
			b.runOn([]int{2}, 3, 20*time.Second, nil) // it tries, and the control inbox hangs too
			b.worker.SetProbeTimeout(5 * time.Second)
			b.clock.Advance(61 * time.Minute)
		},
		"a 5xx every time for an hour": func(b *multiBed) {
			b.clock.Advance(time.Minute)
			b.probes[2].mu.Lock()
			b.probes[2].allFault = true
			b.probes[2].mu.Unlock()
			b.runOn([]int{2}, 3, 20*time.Second, nil)
			b.clock.Advance(61 * time.Minute)
		},
	}
	for name, kill := range kills {
		t.Run(name, func(t *testing.T) {
			b := newMailBed(t, 2)
			b.answers(2, dualAnswers("mmrefused"))
			res := b.upload("strand", people...)
			// Server 2 asks the first four, who are refused: they wait for a good answer of server 2.
			b.runOn([]int{2}, 12, 40*time.Second, func() bool {
				for _, p := range duals(4) {
					if b.facts(res.JobID, p).Reason != domain.EmailValidationReasonMSInvalidWaiting {
						return false
					}
				}
				return true
			})
			for _, p := range duals(4) {
				f := b.facts(res.JobID, p)
				require.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, f.Reason, "%s: waits on server 2\n%s", p, b.log.text())
				require.Equal(t, 2, f.Server)
			}
			if kill == nil {
				// A check of server 2 is in flight when it is switched off: it is asked about the next person, whose answer takes a moment.
				b.probes[2].delay = 500 * time.Millisecond
				b.exec(`UPDATE email_validation_rows SET email = email WHERE job_id = $1`, res.JobID)
				done := make(chan struct{})
				go func() {
					defer close(done)
					b.worker.ProcessWorkspaceServers(b.ctx, b.ws, 2)
				}()
				time.Sleep(150 * time.Millisecond)
				b.switchServer(2, false)
				<-done
				b.probes[2].delay = 0
			} else {
				kill(b)
			}
			b.runOn([]int{1}, 400, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
			require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "everybody ends decided: %+v\n%s", b.job(res.JobID).Counts(), b.log.text())
			job := b.job(res.JobID)
			assert.Equal(t, len(people), job.PassedSafe, "%+v", job.Counts())
			assert.Zero(t, job.Rejected, "nobody is rejected on a server that could not ask")
			assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`), "nobody is blocked")
			for _, p := range duals(4) {
				d := b.detail(res.JobID, p)
				assert.Equal(t, domain.EmailValidationRowPassed, d.State, p)
				assert.Equal(t, 1, d.Attempts, "the refusals used no try, the answer that decided it used one: %s", p)
				assert.Equal(t, 1, b.facts(res.JobID, p).Server, "decided by server 1: %s", p)
			}
			b.noOneIsAskedByTwoServersAtOnce()
			b.countersAddUp(res.JobID)
			assert.Contains(t, b.log.text(), "gave back the people", "said in the log")
		})
	}
}

// T8 (R13, R2): the control inbox fails on server 2 only: its refusals reject nobody, server 1's count. The block list names server 2's IP only: the same.
func TestServers_T8_TheTrustGuardOfARejectIsTheGuardOfTheServerThatRefused(t *testing.T) {
	for name, fail := range map[string]func(b *multiBed){
		"the control inbox fails on server 2": func(b *multiBed) {
			b.answers(2, func(email string) string {
				if email == domain.EmailValidationTestAddress {
					return "invalid1"
				}
				return ""
			})
			b.exec(`UPDATE email_validation_state SET canary_at = $1 WHERE id = 2`, b.clock.Now().Add(-time.Hour))
		},
		"the block list names server 2's IP only": func(b *multiBed) {
			b.svc.SetDNSBLResolver(&evListedFor{ip: "203.0.113.2"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newMailBed(t, 2)
			mine, theirs := "dual1@hotmail.com", "dual2@hotmail.com"
			res := b.upload("guard", mine, theirs)
			// Both were refused twice, each by its own server, and are confirmed: housekeeping decides them through the guard of the server that refused.
			b.seedRow(res.JobID, mine, "waiting", domain.EmailValidationReasonMSInvalidConfirmedAgain, 1, intRef(1), 1, b.clock.Now().Add(-time.Minute))
			b.seedRow(res.JobID, theirs, "waiting", domain.EmailValidationReasonMSInvalidConfirmedAgain, 2, intRef(2), 1, b.clock.Now().Add(-time.Minute))
			fail(b)
			b.runAll(res.JobID, 12, 20*time.Second, func() bool { return b.facts(res.JobID, mine).State == domain.EmailValidationRowRejected })
			assert.Equal(t, domain.EmailValidationRowRejected, b.facts(res.JobID, mine).State, "server 1's guard holds: its refusal counts\n%s", b.log.text())
			f := b.facts(res.JobID, theirs)
			assert.Equal(t, domain.EmailValidationRowWaiting, f.State, "server 2's guard does not hold: its refusal rejects nobody")
			assert.Equal(t, domain.EmailValidationReasonMSInvalidConfirmedAgain, f.Reason)
			assert.Equal(t, 1, b.count(`SELECT COUNT(*) FROM email_suppressions`), "only the one who was rejected is blocked")
		})
	}
}

// R13: a 5xx for one address while the same server answers its control inbox safe is that person's own try, as always: the first time the person is
// asked again later, the second time the group's unknown policy ends it. After two such tries (here by the servers' 500 for the address alone) the person
// is REJECTED with the reason no_answer (never invalid), has no result, and is NOT on the block list (email_suppressions).
func TestServers_R13_TwoTriesThatEndInNoAnswerRejectNobodyForInvalidAndBlockNobody(t *testing.T) {
	b := newMultiBed(t, 2, defaultEvSettings())
	person := "fault1@example.test"
	res := b.upload("fault", append([]string{person}, mixedPeople(6)...)...)
	b.runAll(res.JobID, 400, 5*time.Minute, b.finished(res.JobID))
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v\n%s", b.job(res.JobID).Counts(), b.log.text())
	d := b.detail(res.JobID, person)
	assert.Equal(t, domain.EmailValidationRowRejected, d.State)
	assert.Equal(t, domain.EmailValidationReasonNoAnswer, d.Reason, "no answer, never invalid")
	assert.Equal(t, 2, d.Attempts, "two tries")
	assert.Empty(t, d.Result)
	assert.Equal(t, 2, b.probes[1].askedFor(person)+b.probes[2].askedFor(person), "asked twice in all")
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`), "not on the block list")
	assert.Equal(t, map[string]int{domain.EmailValidationReasonNoAnswer: 1}, b.job(res.JobID).RejectReasons)
}

// T2: one server stops for refusals in a row, the others go on; its young notes are gone, theirs stand; after its rest it goes on.
func TestServers_T2_AServerThatStopsForRefusalsLeavesTheOthersGoingAndTakesBackOnlyItsOwnNotes(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(fmt.Sprintf("%d servers", n), func(t *testing.T) {
			b := newMailBed(t, n)
			b.mailSettings().MicrosoftMailServer.RefusalsInARow = 3
			stopping := n
			// Each of the others made a note: a refusal, then a good answer of the same server.
			var noteOf = map[int]string{}
			for id := 1; id <= n; id++ {
				refused := fmt.Sprintf("mmrefused%d@hotmail.com", id)
				noteOf[id] = refused
				job := b.upload(fmt.Sprintf("note %d", id), append([]string{refused}, mailFile("mmsafe", "hotmail.com", id*10, 3)...)...)
				b.runOn([]int{id}, 200, 20*time.Second, func() bool { return b.facts(job.JobID, refused).Reason == domain.EmailValidationReasonMSInvalidOnce })
				f := b.facts(job.JobID, refused)
				require.Equal(t, domain.EmailValidationReasonMSInvalidOnce, f.Reason, "server %d made its note\n%s", id, b.log.text())
				require.NotNil(t, f.FirstServer)
				require.Equal(t, id, *f.FirstServer)
			}
			jobOf := func(email string) string {
				var id string
				require.NoError(t, b.db.QueryRow(`SELECT job_id FROM email_validation_rows WHERE email = $1`, email).Scan(&id))
				return id
			}
			// Server n is refused again and again: three in a row, and the mailbox that proves the lane is refused too. It stops.
			b.answers(stopping, func(email string) string {
				if email == domain.EmailValidationTestAddress {
					return ""
				}
				return "mmrefused"
			})
			spell := b.upload("spell", refusedFile(100, 8)...)
			b.runOn([]int{stopping}, 400, 20*time.Second, func() bool { return b.gateOf(stopping).Mail.Stopped })
			require.True(t, b.gateOf(stopping).Mail.Stopped, "server %d stopped\n%s", stopping, b.log.text())
			assert.Equal(t, domain.EmailValidationMailStopRefusalsText(3), b.gateOf(stopping).Mail.StopReason)
			for id := 1; id < n; id++ {
				assert.False(t, b.gateOf(id).Mail.Stopped, "a stop of server %d touches nobody else's row", stopping)
				assert.Zero(t, b.gateOf(id).MailInvalidStreak)
			}
			// Its young note is gone; the others' notes stand.
			assert.Empty(t, b.facts(jobOf(noteOf[stopping]), noteOf[stopping]).Reason, "server %d's young note is taken back by its own spell", stopping)
			for id := 1; id < n; id++ {
				f := b.facts(jobOf(noteOf[id]), noteOf[id])
				assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, f.Reason, "the note of server %d stands", id)
				assert.Equal(t, domain.EmailValidationRowRetry, f.State)
			}
			// The others go on: they ask the people of a new job while server n rests.
			others := make([]int, 0, n-1)
			for id := 1; id < n; id++ {
				others = append(others, id)
			}
			more := b.upload("more", mailFile("mmsafe", "hotmail.com", 300, 6)...)
			askedByStopped := len(b.asksOf(stopping))
			b.runOn(others, 200, 20*time.Second, func() bool { return b.job(more.JobID).State == domain.EmailValidationJobFinished })
			assert.Equal(t, domain.EmailValidationJobFinished, b.job(more.JobID).State, "the others went on\n%s", b.log.text())
			b.runOn([]int{stopping}, 5, 20*time.Second, nil)
			assert.Equal(t, askedByStopped, len(b.asksOf(stopping)), "the one that stopped asks nobody while it rests")
			// After its rest it goes on by itself.
			b.answers(stopping, nil)
			b.cancelJob(spell.JobID)
			rest := *b.gateOf(stopping).Mail.RestUntil
			b.clock.t = rest.Add(time.Minute)
			last := b.upload("last", mailFile("mmsafe", "hotmail.com", 400, 4)...)
			b.runOn([]int{stopping}, 200, 20*time.Second, func() bool { return b.job(last.JobID).State == domain.EmailValidationJobFinished })
			assert.False(t, b.gateOf(stopping).Mail.Stopped, "its rest is over: it went on by itself")
			assert.Equal(t, domain.EmailValidationJobFinished, b.job(last.JobID).State, "and asked again\n%s", b.log.text())
			assert.Contains(t, b.log.text(), "the rest of the Microsoft lane is over")
			// The log lines of its stop and its resume name the server (its id and its name), never an address or a token.
			assert.Contains(t, b.log.text(), fmt.Sprintf("server=server %d (Checker %d)", stopping, stopping))
			assert.NotContains(t, b.log.text(), "http://127.0.0.1")
			assert.NotContains(t, b.log.text(), "qa-secret-value")
		})
	}
}

func (b *multiBed) cancelJob(id string) {
	b.t.Helper()
	require.NoError(b.t, b.repo.CancelJob(b.ctx, evWS, id, b.clock.Now()))
}

// ---- T9: over random sequences, nobody is rejected or blocked on one answer ---------------------------------------------------------------

// scripted answers: every address has, per server, the answer its checker gives now; the answers are changed by the sequence, and every answer given is
// recorded, so that the model can be checked against what the checkers really said.
type scriptedAnswers struct {
	mu     sync.Mutex
	answer map[int]map[string]string // server -> address -> "mmrefused", "mmsafe", "mmrisky" or "mmerr"
	given  []givenAnswer
}

type givenAnswer struct {
	server int
	email  string
	as     string
	at     time.Time
	// real is when the checker began to answer, in real time; every checker takes scriptedDelay to answer, so two answers whose real times are
	// closer than that were given at once.
	real time.Time
}

// scriptedDelay is how long a fake checker takes to answer, so that a check is in flight for a moment, in real time.
const scriptedDelay = 25 * time.Millisecond

func (s *scriptedAnswers) forServer(b *multiBed, id int) func(string) string {
	return func(email string) string {
		if !strings.HasPrefix(email, "rnd") {
			return ""
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		as := s.answer[id][email]
		s.given = append(s.given, givenAnswer{server: id, email: email, as: as, at: b.clock.Now(), real: time.Now()})
		return as
	}
}

// atOnce is the people two servers were asked about at the same moment (in real time: a row in work is invisible to the other server).
func (s *scriptedAnswers) atOnce() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for i, a := range s.given {
		for _, c := range s.given[i+1:] {
			if a.email == c.email && a.server != c.server && c.real.Sub(a.real) < scriptedDelay && a.real.Sub(c.real) < scriptedDelay {
				out = append(out, a.email)
			}
		}
	}
	return out
}

func (s *scriptedAnswers) refusals(email string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, g := range s.given {
		if g.email == email && g.as == "mmrefused" {
			n++
		}
	}
	return n
}

// checkRules is the model of the rules, checked after every step.
func (b *multiBed) checkRules(t *testing.T, script *scriptedAnswers, jobs []string, seed int64, step int, what string) {
	t.Helper()
	where := fmt.Sprintf("seed %d, step %d (%s)", seed, step, what)
	rows, err := b.db.Query(`SELECT email, state, reason_code, server, first_server FROM email_validation_rows`)
	require.NoError(t, err)
	type rowKey struct{ email, state, reason string }
	var all []rowKey
	for rows.Next() {
		var email, state string
		var reason *string
		var server int
		var first *int
		require.NoError(t, rows.Scan(&email, &state, &reason, &server, &first))
		r := ""
		if reason != nil {
			r = *reason
		}
		all = append(all, rowKey{email, state, r})
		// Nobody is rejected on one answer: a rejection as invalid needs two refusals.
		if state == domain.EmailValidationRowRejected && r == domain.EmailValidationReasonInvalid {
			assert.GreaterOrEqual(t, script.refusals(email), 2, "%s: %s was rejected as invalid on fewer than two refusals", where, email)
		}
		// The server of a note is there while the memory of a first refusal is.
		inFamily := r == domain.EmailValidationReasonMSInvalidOnce || r == domain.EmailValidationReasonMSInvalidWaitingAgain || r == domain.EmailValidationReasonMSInvalidConfirmedAgain
		if first != nil {
			assert.True(t, inFamily, "%s: %s has the server of a note (%d) and reason %q", where, email, *first, r)
		}
		if r == domain.EmailValidationReasonMSInvalidOnce {
			assert.NotNil(t, first, "%s: %s has a note and no server of it", where, email)
		}
	}
	require.NoError(t, rows.Close())
	// Nobody is blocked on one answer: whoever is on the list was rejected as invalid, on two refusals.
	sup, err := b.db.Query(`SELECT s.email FROM email_suppressions s`)
	require.NoError(t, err)
	for sup.Next() {
		var email string
		require.NoError(t, sup.Scan(&email))
		if !strings.HasPrefix(email, "rnd") {
			continue
		}
		assert.GreaterOrEqual(t, script.refusals(email), 2, "%s: %s was blocked on fewer than two refusals", where, email)
		assert.Equal(t, 1, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE email = $1 AND state = 'rejected' AND reason_code = 'invalid'`, email), "%s: %s is blocked and was not rejected as invalid", where, email)
	}
	require.NoError(t, sup.Close())
	// Whoever passed as safe may be asked as proof of the lane by two servers at once (a proof is no row's check: nothing is decided on it for the
	// person); everybody else is asked by one server at a time.
	for _, email := range script.atOnce() {
		passed := b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE email = $1 AND state IN ('passed', 'approved') AND result = 'safe'`, email)
		assert.NotZero(t, passed, "%s: %s was asked by two servers at once", where, email)
	}
	for _, job := range jobs {
		b.countersAddUp(job)
	}
}

func TestServers_T9_NobodyIsRejectedOrBlockedOnOneAnswer(t *testing.T) {
	sequences := 150
	if testing.Short() {
		sequences = 12
	}
	for seed := int64(1); seed <= int64(sequences); seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			b := newMailBed(t, 2)
			rules := b.mailSettings().MicrosoftMailServer
			rules.RefusalsInARow = 3 + rng.Intn(3)
			script := &scriptedAnswers{answer: map[int]map[string]string{1: {}, 2: {}}}
			for id := 1; id <= 2; id++ {
				b.answers(id, script.forServer(b.multi(), id))
				b.probes[id].delay = scriptedDelay
			}
			var jobs []string
			answers := []string{"mmsafe", "mmsafe", "mmrefused", "mmrefused", "mmrisky", "mmerr"}
			for step := 0; step < 14; step++ {
				what := ""
				switch rng.Intn(7) {
				case 0, 1: // an upload of a few people, each with its own answers at each server
					var people []string
					for k := 0; k < 1+rng.Intn(4); k++ {
						email := fmt.Sprintf("rnd%d_%d_%d@hotmail.com", seed, step, k)
						people = append(people, email)
						script.mu.Lock()
						for id := 1; id <= 2; id++ {
							script.answer[id][email] = answers[rng.Intn(len(answers))]
						}
						script.mu.Unlock()
					}
					jobs = append(jobs, b.upload(fmt.Sprintf("seq %d", step), people...).JobID)
					what = "upload"
				case 2, 3: // passes, by one server or both
					which := [][]int{{1}, {2}, {1, 2}}[rng.Intn(3)]
					for k := 0; k < 1+rng.Intn(6); k++ {
						b.worker.ProcessWorkspaceServers(b.ctx, b.ws, which...)
						b.clock.Advance(time.Duration(10+rng.Intn(300)) * time.Second)
					}
					what = fmt.Sprintf("passes of %v", which)
				case 4: // time passes
					b.clock.Advance(time.Duration(1+rng.Intn(30)) * time.Hour)
					what = "time"
				case 5: // a server is switched off or on (one stays on), or the worker restarts
					if rng.Intn(2) == 0 {
						id := 1 + rng.Intn(2)
						on := rng.Intn(2) == 0
						if on || b.mailSettings().ServerOn(3-id) {
							b.switchServer(id, on)
						}
						what = "switch"
					} else {
						b.restart()
						what = "restart"
					}
				case 6: // a server changes its mind about an address (a second answer is another answer)
					script.mu.Lock()
					for email := range script.answer[1] {
						if rng.Intn(3) == 0 {
							script.answer[1+rng.Intn(2)][email] = answers[rng.Intn(len(answers))]
						}
					}
					script.mu.Unlock()
					what = "answers change"
				}
				b.checkRules(t, script, jobs, seed, step, what)
			}
			// And on: everything is asked again for a long time, with both servers on; the rules still hold.
			b.switchServer(1, true)
			b.switchServer(2, true)
			for k := 0; k < 30; k++ {
				b.clock.Advance(7 * time.Hour)
				b.worker.ProcessWorkspace(b.ctx, b.ws)
				b.worker.ProcessWorkspace(b.ctx, b.ws)
			}
			b.checkRules(t, script, jobs, seed, 99, "the long run")
		})
	}
}

// multi is the bed itself (for the closures above).
func (b *multiBed) multi() *multiBed { return b }

// ---- T13: servers come and go while a job runs, and nothing is left behind -------------------------------------------------------------------------

// swapSettings changes the settings the way a save does: a new copy replaces the old, so that a loop that is reading them is never half-way through a change.
func (b *multiBed) swapSettings(change func(s *domain.EmailValidationSettings)) {
	b.t.Helper()
	old := b.ws.Integrations[0].EmailValidationSettings
	c := *old
	c.OtherServers = slices.Clone(old.OtherServers)
	change(&c)
	b.ws.Integrations[0].EmailValidationSettings = &c
}

// addServerLive adds a server as a save does: the next id, a fake checker of its own, and nothing else.
func (b *multiBed) addServerLive(name string) int {
	b.t.Helper()
	probe := newEvProbe(b.t, b.clock.Now)
	var id int
	b.swapSettings(func(s *domain.EmailValidationSettings) {
		id = max(s.LastServerID, len(s.AllServers())) + 1
		on := true
		s.OtherServers = append(s.OtherServers, domain.EmailValidationServer{
			ID: id, Name: name, EndpointURL: probe.server.URL, AccessClientID: "qa.access", AccessClientSecret: "qa-secret-value",
			ProbeIP: fmt.Sprintf("203.0.113.%d", id), Enabled: &on, ChecksPerMinute: s.MailLanePerMinuteOf(),
		})
		s.LastServerID = id
	})
	b.probes[id] = probe
	return id
}

func (b *multiBed) removeServerLive(id int) {
	b.t.Helper()
	b.swapSettings(func(s *domain.EmailValidationSettings) {
		s.OtherServers = slices.DeleteFunc(s.OtherServers, func(e domain.EmailValidationServer) bool { return e.ID == id })
	})
}

func waitFor(t *testing.T, within time.Duration, what string, ok func() bool) time.Duration {
	t.Helper()
	started := time.Now()
	for time.Since(started) < within {
		if ok() {
			return time.Since(started)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("not within %s: %s", within, what)
	return 0
}

// T13: a third server is added to the settings while a job runs: it starts asking, with no restart (how soon is ..._Timing's: the cost-tests switch);
// then the second is taken out: its people are given back, everybody ends decided, nobody is asked twice at the same time; a server added afterwards gets a new
// id and a fresh state. At the end the loops end with the context and no goroutine is left behind.
func TestServers_T13_ServersComeAndGoWhileAJobRuns(t *testing.T) {
	serversComeAndGoWhileAJobRuns(t)
}

// T13's time: the third server starts asking within the 10 seconds the list of workspaces is kept (and one pass), 12 seconds at the most. It measures wall-clock
// time, so it runs only with the cost-tests switch; that the server asks at all, with no restart (the test above waits up to 25 seconds for it), is asserted
// without the bound there.
func TestServers_T13_ServersComeAndGoWhileAJobRuns_Timing(t *testing.T) {
	requireCostTests(t)
	took := serversComeAndGoWhileAJobRuns(t)
	t.Logf("the third server asked %s after it was added (bound: within 12s)", took)
	assert.LessOrEqual(t, took, 12*time.Second, "within the 10 seconds of the workspace list (and one pass)")
}

// serversComeAndGoWhileAJobRuns is T13's whole run; it answers how long the third server took to ask once it was added.
func serversComeAndGoWhileAJobRuns(t *testing.T) time.Duration {
	t.Helper()
	b := newMailBed(t, 2)
	// Server 2 is refused whatever it asks: it stops after a few refusals in a row and the people it refused wait on it.
	b.answers(2, func(email string) string {
		if email == domain.EmailValidationTestAddress {
			return ""
		}
		return "mmrefused"
	})
	for id := range b.probes {
		b.probes[id].delay = 5 * time.Millisecond
	}
	b.worker.SetInterval(20 * time.Millisecond)
	people := mailFile("mmsafe", "hotmail.com", 1, 700)
	res := b.upload("live", people...)

	// The fake clock runs fast beside the real one, so that the paces (a minute) pass while the test waits.
	stopClock := make(chan struct{})
	var clockDone sync.WaitGroup
	clockDone.Add(1)
	go func() {
		defer clockDone.Done()
		for {
			select {
			case <-stopClock:
				return
			case <-time.After(10 * time.Millisecond):
				b.clock.Advance(time.Second)
			}
		}
	}()
	defer func() { close(stopClock); clockDone.Wait() }()

	ctx, cancel := context.WithCancel(b.ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		b.worker.Start(ctx)
	}()

	waitFor(t, 40*time.Second, "both servers ask", func() bool { return len(b.asksOf(1)) > 3 && len(b.asksOf(2)) > 3 })
	waitFor(t, 40*time.Second, "server 2 has people who wait on it", func() bool {
		return b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE server = 2 AND state = 'waiting' AND reason_code IS NOT NULL`) > 0
	})

	// A third server is added: it asks within the 10 seconds of the list, nobody restarts anything.
	id3 := b.addServerLive("Checker 3")
	require.Equal(t, 3, id3)
	took := waitFor(t, 25*time.Second, "server 3 asks", func() bool { return len(b.asksOf(id3)) > 0 })

	// The second is taken out. Its people (the refused ones that waited on its good answer) are given back, and everybody ends decided.
	b.removeServerLive(2)
	waitFor(t, 120*time.Second, "the job finishes", func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	job := b.job(res.JobID)
	assert.Equal(t, len(people), job.PassedSafe, "%+v", job.Counts())
	assert.Zero(t, job.Rejected, "nobody was rejected on a server that was taken out")
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_suppressions`), "nobody was blocked")
	assert.Zero(t, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE server = 2 AND state <> 'passed'`), "everybody server 2 refused was decided by the others")
	after2 := len(b.asksOf(2))
	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, after2, len(b.asksOf(2)), "the server that was taken out asks nothing")
	assert.NotEmpty(t, b.asksOf(id3))

	// A server added afterwards gets a new id (2 and 3 were used) and a fresh state.
	id4 := b.addServerLive("Checker 4")
	assert.Equal(t, 4, id4, "an id is never used again for another server")
	other := b.upload("more", mailFile("mmsafe", "hotmail.com", 1000, 500)...)
	waitFor(t, 40*time.Second, "server 4 asks", func() bool { return len(b.asksOf(id4)) > 0 })
	state4 := b.gateOf(id4)
	assert.Nil(t, state4.BlockedAt, "a fresh state")
	waitFor(t, 120*time.Second, "the second job finishes", func() bool { return b.job(other.JobID).State == domain.EmailValidationJobFinished })
	b.noOneIsAskedByTwoServersAtOnce()

	cancel()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return when its context ended")
	}
	waitFor(t, 5*time.Second, "no goroutine of the worker is left behind", func() bool { return workerGoroutines() == 0 })
	return took
}

// workerGoroutines is how many goroutines are running the worker's code (a loop, a pass of a server): none is left after Start returns.
func workerGoroutines() int {
	var buf bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&buf, 2)
	n := 0
	for _, stack := range strings.Split(buf.String(), "\n\n") {
		if strings.Contains(stack, "service.(*EmailValidationWorker).") && !strings.Contains(stack, "testing.tRunner") {
			n++
		}
	}
	return n
}

// ---- another address is another sender ----------------------------------------------------------------------------------------------------

// Another address is another sender: when the address a server is asked through changes (another scheme, host or port), what the server's row learned is from
// the old address and is forgotten, once, before its next question: the control inbox, the streak, the listing, the blocked reason, the made-up controls and
// the refusals in a row, the silent windows; the answers that wait for a good one are ordinary again, a second confirmation that is not decided yet is a
// second check again with its note. The notes and the tries stay, no note is moved earlier, a stop and its rest stay, and a row a worker holds in flight is
// skipped, never waited for. It holds with one server configured, and a change of one server touches no other's row.
func TestServers_AnotherAddressIsAnotherSender(t *testing.T) {
	for _, n := range []int{1, 2} {
		t.Run(fmt.Sprintf("the address of server %d changes", n), func(t *testing.T) {
			b := newMailBed(t, 2)
			if n == 1 {
				// One server configured: the exception to "one server is as before".
				b.removeServer(2)
			}
			changed := n
			mkRow := func(name string) string { return name + "@hotmail.com" }
			res := b.upload("states", mkRow("waiting1"), mkRow("confirmed1"), mkRow("note1"), mkRow("again1"), mkRow("confirmedagain1"), mkRow("inflight1"))
			// The server asks once (its address is kept) and what it learns afterwards is from that address.
			b.runOn([]int{changed}, 1, time.Second, nil)
			require.Equal(t, 1, b.count(`SELECT COUNT(*) FROM email_validation_state WHERE id = $1 AND asked_host IS NOT NULL`, changed))
			now := b.clock.Now()
			far := now.Add(30 * time.Hour)
			b.seedRow(res.JobID, mkRow("waiting1"), "waiting", domain.EmailValidationReasonMSInvalidWaiting, changed, nil, 0, far)
			b.seedRow(res.JobID, mkRow("confirmed1"), "waiting", domain.EmailValidationReasonMSInvalidConfirmed, changed, nil, 0, now)
			b.seedRow(res.JobID, mkRow("note1"), "retry", domain.EmailValidationReasonMSInvalidOnce, changed, intRef(changed), 1, far)
			b.seedRow(res.JobID, mkRow("again1"), "waiting", domain.EmailValidationReasonMSInvalidWaitingAgain, changed, intRef(changed), 1, far)
			b.seedRow(res.JobID, mkRow("confirmedagain1"), "waiting", domain.EmailValidationReasonMSInvalidConfirmedAgain, changed, intRef(changed), 1, now)
			b.seedRow(res.JobID, mkRow("inflight1"), "waiting", domain.EmailValidationReasonMSInvalidWaiting, changed, nil, 0, far)
			// What the row learned, and a stop with its rest.
			rest := now.Add(20 * time.Hour)
			for _, id := range []int{1, 2} {
				b.exec(`UPDATE email_validation_state SET canary_at = $2, canary_ok = FALSE, no_answer_streak = 4, ip_listed_at = $2, blocked_reason = 'a fault', blocked_at = $2,
					mail_invalid_streak = 3, mail_control_state = 'good', mail_control_at = $2, mail_hotmail_control_accepted = 2, mail_a_silent = 3, mail_a_of = 9,
					mail_stopped = TRUE, mail_stopped_at = $2, mail_rest_until = $3, mail_rest_hours = 24 WHERE id = $1`, id, now, rest)
			}
			b.exec(`UPDATE email_validation_rows SET attempts = 1 WHERE email = $1`, mkRow("note1"))
			require.NoError(t, b.repo.PauseJob(b.ctx, evWS, res.JobID)) // nothing is claimed in the pass: only what is forgotten is seen

			// A check is in flight: a worker holds this row.
			holder, err := b.db.Begin()
			require.NoError(t, err)
			_, err = holder.Exec(`SELECT id FROM email_validation_rows WHERE email = $1 FOR UPDATE`, mkRow("inflight1"))
			require.NoError(t, err)

			// A path alone is not another address.
			b.setServer(changed, func(e *domain.EmailValidationServer) {})
			settings := b.mailSettings()
			if changed == 1 {
				settings.EndpointURL += "/other/path"
			} else {
				settings.OtherServers[0].EndpointURL += "/other/path"
			}
			b.runOn([]int{changed}, 1, time.Second, nil)
			assert.Equal(t, 3, b.gateOf(changed).MailInvalidStreak, "a path alone is the same sender: nothing is forgotten")

			// Another host: a new fake checker.
			other := newEvProbe(t, b.clock.Now)
			b.probes[changed] = other
			if changed == 1 {
				settings.EndpointURL = other.server.URL
			} else {
				settings.OtherServers[0].EndpointURL = other.server.URL
			}
			b.runOn([]int{changed}, 1, time.Second, nil)
			require.NoError(t, holder.Rollback())

			// The state row forgot what it learned from the old address...
			gate := b.gateOf(changed)
			assert.Nil(t, gate.CanaryAt)
			assert.Nil(t, gate.CanaryOK)
			assert.Zero(t, gate.NoAnswerStreak)
			assert.Nil(t, gate.IPListedAt)
			assert.Empty(t, gate.BlockedReason)
			assert.Zero(t, gate.MailInvalidStreak)
			assert.Empty(t, gate.MailControl.State)
			assert.Zero(t, gate.HotmailControl.Accepted)
			assert.Zero(t, gate.Mail.ASilent, "the silent windows start anew")
			// ... and a stop and its rest stay.
			assert.True(t, gate.Mail.Stopped)
			require.NotNil(t, gate.Mail.RestUntil)
			assert.WithinDuration(t, rest, *gate.Mail.RestUntil, time.Second)
			// The rows: the answers that waited for a good one are ordinary again, the second ones are second checks again with their note,
			// a note stays as it was (never moved earlier), the tries stay, and the row in flight was skipped.
			f := b.facts(res.JobID, mkRow("waiting1"))
			assert.Equal(t, domain.EmailValidationRowWaiting, f.State)
			assert.Empty(t, f.Reason, "an answer of the old address that waited for a good one is ordinary again")
			f = b.facts(res.JobID, mkRow("confirmed1"))
			assert.Empty(t, f.Reason, "a first confirmation that was not decided is ordinary again")
			f = b.facts(res.JobID, mkRow("note1"))
			assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, f.Reason, "a note stays")
			assert.Equal(t, domain.EmailValidationRowRetry, f.State)
			require.NotNil(t, f.FirstServer)
			assert.Equal(t, changed, *f.FirstServer)
			assert.Equal(t, 1, f.Attempts, "the tries stay")
			assert.False(t, f.RetryAt.Before(far.Add(-time.Second)), "no note is moved earlier")
			for _, name := range []string{"again1", "confirmedagain1"} {
				f = b.facts(res.JobID, mkRow(name))
				assert.Equal(t, domain.EmailValidationRowRetry, f.State, "%s: a second check again", name)
				assert.Equal(t, domain.EmailValidationReasonMSInvalidOnce, f.Reason, "%s: with its note", name)
				assert.Equal(t, 1, f.Attempts, name)
				require.NotNil(t, f.FirstServer, name)
				assert.Equal(t, changed, *f.FirstServer, name)
				assert.False(t, f.RetryAt.After(b.clock.Now()), "%s: due now", name)
			}
			f = b.facts(res.JobID, mkRow("inflight1"))
			assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, f.Reason, "the row a worker holds is skipped, never waited for")
			// Once: the same address again forgets nothing.
			b.exec(`UPDATE email_validation_state SET mail_invalid_streak = 2 WHERE id = $1`, changed)
			b.runOn([]int{changed}, 1, time.Second, nil)
			assert.Equal(t, 2, b.gateOf(changed).MailInvalidStreak, "forgotten once")
			assert.Equal(t, 1, strings.Count(b.log.text(), "the address of this checker server changed"))
			if n == 1 {
				assert.NotContains(t, b.log.text(), "server=server", "with one server configured the log lines name none")
			}
			// Nobody else's row was touched.
			if n == 2 {
				assert.Equal(t, 3, b.gateOf(1).MailInvalidStreak, "a change of server 2's address touches server 1's row in no way")
				assert.NotNil(t, b.gateOf(1).CanaryAt)
			}
		})
	}
}

// Test connection of a server of the list goes through that server's endpoint and token, in its own slot, and a good test clears the fault that blocked that
// server and no other.
func TestServers_TestConnectionOfOneServer(t *testing.T) {
	b := newMultiBed(t, 3, defaultEvSettings())
	for _, id := range []int{1, 2, 3} {
		require.NoError(t, b.repo.ForServer(id).EnsureServer(b.ctx, evWS))
	}
	b.exec(`UPDATE email_validation_state SET blocked_reason = 'a fault', blocked_at = $1`, b.clock.Now())
	result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1", ServerID: 2})
	require.NoError(t, err)
	require.True(t, result.Reachable, "%+v", result)
	assert.Equal(t, 1, b.probes[2].count(), "asked through the endpoint of server 2")
	assert.Zero(t, b.probes[1].count()+b.probes[3].count(), "and through no other")
	assert.Empty(t, b.gateOf(2).BlockedReason, "the fault that blocked server 2 is cleared by its own good test")
	assert.Equal(t, "a fault", b.gateOf(1).BlockedReason, "server 1's is not")
	assert.Equal(t, "a fault", b.gateOf(3).BlockedReason, "nor server 3's")
	assert.NotNil(t, b.gateOf(2).LastTest)
	assert.Nil(t, b.gateOf(1).LastTest)
	_, err = b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1", ServerID: 9})
	require.ErrorContains(t, err, "there is no server 9")
	// The first server, by default, as it always was.
	result, err = b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1"})
	require.NoError(t, err)
	require.True(t, result.Reachable)
	assert.Equal(t, 1, b.probes[1].count())
	assert.Empty(t, b.gateOf(1).BlockedReason)
}
