package service_test

// Several checker servers (any number): one upload is checked by all of them at once, each with its own pace, controls, stops and block-list look.
// Real PostgreSQL, the real worker with its clock set, and one local fake checker per server over HTTP. Never a real checker, never a provider.

import (
	"fmt"
	"slices"
	"sort"
	"strings"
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
