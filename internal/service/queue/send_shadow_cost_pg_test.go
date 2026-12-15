package queue_test

// What the comparison costs the real worker: the round's time with it off and on, on a real PostgreSQL with 15,000 and 60,000 waiting emails of
// 10 kB. The same worker and the same queue alternate: one round with the rule off, one with it on, five of each, and the minute's step runs beside
// every round that has the rule on (the clock goes two minutes between rounds, so that it is due every time: the worst case). Over 5% fails;
// the gate of the brief is 2%, judged from the numbers in the log.

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service/queue"
)

// waitingEmails fills the queue with n due emails of about 10 kB each, from the three domains to the five providers, in four campaigns (60 groups
// of waiting emails), in one statement.
func (s *shadowPG) waitingEmails(n int) {
	s.t.Helper()
	_, err := s.db.Exec(`
		INSERT INTO email_queue (id, status, priority, source_type, source_id, integration_id, provider_kind, contact_email, message_id, template_id, payload,
			attempts, max_attempts, created_at, updated_at, unchecked_first)
		SELECT 'w-' || lpad(i::text, 6, '0'), 'pending', 5, 'broadcast', 'camp-' || (i % 4), 'intg-1', 'smtp',
			'person' || i || '@' || (ARRAY['gmail.com', 'outlook.com', 'yahoo.com', 'icloud.com', 'example.net'])[1 + (i / 3) % 5],
			'm-' || i, 'tpl',
			jsonb_build_object('from_address', 'news@' || (ARRAY['warm.example.com', 'plain.example.com', 'free.example.com'])[1 + i % 3],
				'subject', 'Hello', 'html_content', repeat('x', 10000)),
			0, 3, $1::timestamptz + i * interval '1 millisecond', NOW(), false
		FROM generate_series(1, $2) AS i`, s.clock(), n)
	require.NoError(s.t, err)
}

// noGroups is the comparison's store that reads no groups: what the round alone costs, with the minute's step doing nothing.
type noGroups struct {
	*repository.SendDecisionRepository
}

func (noGroups) WaitingGroups(context.Context, string) ([]domain.WaitingGroup, error) {
	return nil, nil
}

func medianOf(values []time.Duration) time.Duration {
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}

func slowestOf(values []time.Duration) time.Duration {
	var slowest time.Duration
	for _, value := range values {
		slowest = max(slowest, value)
	}
	return slowest
}

func meanOf(values []time.Duration) time.Duration {
	var total time.Duration
	for _, value := range values {
		total += value
	}
	return total / time.Duration(len(values))
}

// roundCost is what one world of the round's cost measured: the times the timing test prints and judges, and the sizes the world was made of.
type roundCost struct {
	waiting, size, sent, cycles int
	off, noStep, withStep       []time.Duration // rounds with the rule off; with it on and the minute's step not due beside them; with the step beside them
	spent                       []time.Duration // the comparison's own time inside the rounds with the rule on
	offInside                   []time.Duration // the comparison's time inside every round with the rule off
}

// report is the line the timing test logs for the world, and the comparison's own time in percent of a round, which is what the gate of the brief judges.
func (c roundCost) report() (line string, inside float64) {
	off, noStep, withStep, spent := c.off, c.noStep, c.withStep, c.spent
	pct := func(on []time.Duration) float64 { return float64(meanOf(on)-meanOf(off)) / float64(meanOf(off)) * 100 }
	// In production the step is due once a minute and a round is a second: one round in sixty has the step beside it.
	mixed := (59*float64(meanOf(noStep)) + float64(meanOf(withStep))) / 60
	production := (mixed - float64(meanOf(off))) / float64(meanOf(off)) * 100
	line = fmt.Sprintf("%6d waiting of %d bytes, %d rounds of the rule off and %d of each way on: off %v (median %v); comparison on, the round alone %v (median %v) %+.2f%%; with the minute's step beside it %v (median %v) %+.2f%%; one round in sixty has the step: %+.2f%% of a round; %d emails sent in the rounds",
		c.waiting, c.size, len(off), c.cycles, meanOf(off).Round(time.Millisecond), medianOf(off).Round(time.Millisecond), meanOf(noStep).Round(time.Millisecond), medianOf(noStep).Round(time.Millisecond), pct(noStep),
		meanOf(withStep).Round(time.Millisecond), medianOf(withStep).Round(time.Millisecond), pct(withStep), production, c.sent)
	inside = float64(meanOf(spent)) / float64(meanOf(off)) * 100
	line += fmt.Sprintf("; the comparison's own time inside a round: %v (longest %v), %.2f%% of a round", meanOf(spent).Round(time.Microsecond), slowestOf(spent).Round(time.Microsecond), inside)
	return line, inside
}

// measureRound makes one world of the round's cost on the real worker: waiting emails of 10 kB in the queue, and cycles of four rounds (two with the rule off, one
// with it on and the minute's step beside it, one with it on and no step), after four rounds that count for nothing. What is not time is asserted here, every
// time: the rows are there and are the size they should be, the rounds send, the comparison asked its questions (zero differences with zero questions is not a
// pass) and found no unexplained difference and no failure. The times are returned for the caller to judge.
func measureRound(t *testing.T, waiting, cycles int, withoutGroups bool) roundCost {
	t.Helper()
	s := newShadowPG(t, shadowDay, nil)
	s.warm("warm.example.com", time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC), 480, nil)
	require.NoError(t, s.engine.RunWorkspace(s.ctx, "ws-1", s.clock()))
	s.limit("plain.example.com", 100000)
	if withoutGroups {
		s.worker.SetSendDecisionStore(noGroups{s.store})
	}
	// The payloads are not compressed by the table: 10 kB of a row is 10 kB on the disk.
	_, err := s.db.Exec(`ALTER TABLE email_queue ALTER COLUMN payload SET STORAGE EXTERNAL`)
	require.NoError(t, err)
	s.waitingEmails(waiting)
	var count int
	require.NoError(t, s.db.QueryRow(`SELECT COUNT(*), 0 FROM email_queue`).Scan(&count, new(int)))
	require.Equal(t, waiting, count)
	var size int
	require.NoError(t, s.db.QueryRow(`SELECT AVG(pg_column_size(payload))::int FROM email_queue`).Scan(&size))
	assert.Greater(t, size, 9000, "the rows hold about 10 kB")
	cost := roundCost{waiting: waiting, size: size, cycles: cycles}

	setRule := func(on bool) {
		rules := domain.DefaultSendingRules()
		if on {
			rules.DecisionShadow = domain.DecisionShadowOn
		}
		s.workspace.Settings.SendingRules = &rules
	}
	// What the comparison takes inside a round, measured by itself: two rounds differ by more than the whole comparison costs, so the
	// difference of their times cannot judge a gate of 2%. Added up over the round's goroutines, so it is never less than what the
	// round waited for it.
	// round makes one round after the clock has gone on by step: the minute's step of the comparison is due when it is a minute or more.
	round := func(on bool, step time.Duration) time.Duration {
		setRule(on)
		s.worker.ShadowWait()
		s.setClock(s.clock().Add(step))
		began := time.Now()
		s.worker.ShadowSpent()
		s.worker.RunRound(s.workspace)
		took := time.Since(began)
		if inside := s.worker.ShadowSpent(); on {
			cost.spent = append(cost.spent, inside)
		} else {
			cost.offInside = append(cost.offInside, inside)
		}
		return took
	}
	const second, minute = 5 * time.Second, 2 * time.Minute
	// Rounds that count for nothing: the caches, the connections, the first copies, and the comparison's first step.
	round(false, minute)
	round(false, second)
	round(true, minute)
	round(true, second)
	sentBefore := len(s.sent)
	cost.spent = nil
	// Cycles of four rounds, so that what drifts (the database's caches, the queue that gets shorter) is spread over all three kinds: two rounds with
	// the rule off; then the rule goes on and the comparison starts, which has its minute's step due at once, beside that round; and the round after
	// it, five seconds on, which has none (the step is not due) and is the round alone.
	for i := 0; i < cycles; i++ {
		cost.off = append(cost.off, round(false, second), round(false, second))
		cost.withStep = append(cost.withStep, round(true, minute))
		cost.noStep = append(cost.noStep, round(true, second))
	}
	s.worker.ShadowWait()
	cost.sent = len(s.sent) - sentBefore
	require.Positive(t, cost.sent, "the rounds send")

	// The minute's step wrote what it counted: with the rule on the comparison asked, with no unexplained difference.
	s.worker.ShadowFlushNow("ws-1")
	assert.Empty(t, s.differences(domain.SendDiffUnexplained), describe(s.differences(domain.SendDiffUnexplained)))
	assert.Empty(t, s.differences(domain.SendDiffShadowFailed), describe(s.differences(domain.SendDiffShadowFailed)))
	questions, err := s.store.Questions(s.ctx, "ws-1", s.clock().Add(-24*time.Hour))
	require.NoError(t, err)
	var asked int64
	for _, q := range questions {
		asked += q.Asked
	}
	assert.Positive(t, asked, "the comparison asked its questions: zero differences is not a pass without questions")
	return cost
}

// TestShadowPG_Counts_TheRoundWithTheComparisonOnAndOff is the cost test below without its clock: the same world of the real worker on a real PostgreSQL, the
// same rounds with the rule off and on, and what is not time: the rows, that the rounds send, that the comparison asked its questions and wrote no
// unexplained difference and no failure. It makes a small world (1,000 waiting emails, two cycles), since it measures nothing, and runs every time.
func TestShadowPG_Counts_TheRoundWithTheComparisonOnAndOff(t *testing.T) {
	defer queue.ShadowMaxDayForTests(1 << 30)() // the world's limit is 100,000, over what the comparison runs for
	measureRound(t, 1000, 2, false)
}

// TestShadowPG_Cost_TheRoundWithTheComparisonOnAndOff is the cost of the round: its time with the comparison off and on, and the comparison's own time as a
// share of a round. It asserts on the clock, so it runs only when asked (the cost-tests switch), alone; it prints its numbers before it asserts.
func TestShadowPG_Cost_TheRoundWithTheComparisonOnAndOff(t *testing.T) {
	requireCostTests(t)
	defer queue.ShadowMaxDayForTests(1 << 30)() // the world's limit is 100,000, over what the comparison runs for: this measures it all the same
	sizes := []int{15000, 60000}
	if os.Getenv("SEND_DECISION_COST_SHORT") != "" {
		sizes = sizes[:1]
	}
	var report []string
	for _, waiting := range sizes {
		t.Run(fmt.Sprintf("%d waiting", waiting), func(t *testing.T) {
			cost := measureRound(t, waiting, 25, os.Getenv("SEND_DECISION_COST_NOGROUPS") != "")
			line, inside := cost.report()
			t.Log(line)
			t.Logf("off rounds %v", cost.off)
			t.Logf("on, round alone %v", cost.noStep)
			t.Logf("on, with the step %v", cost.withStep)
			t.Logf("the comparison's time inside each round with the rule off: %v", cost.offInside)
			report = append(report, line)

			for _, spent := range cost.offInside {
				assert.Less(t, spent, time.Millisecond, "with the rule off the comparison reads the rule and no more")
			}
			if !raceDetector { // it makes the calculation several times slower, and the database not
				assert.Less(t, inside, 2.0, "the gate of the brief: %s", line)
			}
		})
	}
	t.Logf("cost:\n%s", strings.Join(report, "\n"))
}

// What the copies of the throttle's buckets cost when a day's sends are in them. The facts of a lane are made from a copy of the workspace's buckets, which
// is made under the live throttle's own mutex: once for each lane of a round, and up to three more times (the round's own facts, the pools', the fifth
// number's). A sender domain's day holds one place for each send of the last 24 hours, in its own bucket and in the bucket of the class the send went to.
// Here every sender domain of the workspace has that many sends in the last 24 hours, the sender domains are spread over three integrations, and the real
// worker makes its rounds with the comparison off and on: the comparison's own time as a share of a round, and the longest time one copy held the
// throttle's mutex.

// costNames are the sender domains of a workspace of n.
func costNames(n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("d%02d.example.com", i)
	}
	return names
}

// wide gives the workspace its integrations and its sender domains: the domain i sends from integration i mod the number of integrations, and has a
// daily limit no day of the world reaches.
func (s *shadowPG) wide(integrations int, names []string) {
	s.t.Helper()
	s.workspace.Integrations = nil
	for k := 0; k < integrations; k++ {
		provider := domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 60000}
		for i, name := range names {
			if i%integrations == k {
				provider.Senders = append(provider.Senders, domain.EmailSender{ID: fmt.Sprintf("s%d", i), Email: "news@" + name, Name: "News", IsDefault: len(provider.Senders) == 0})
			}
		}
		require.NotEmpty(s.t, provider.Senders, "every integration has a sender domain")
		s.workspace.Integrations = append(s.workspace.Integrations,
			domain.Integration{ID: fmt.Sprintf("intg-%d", k+1), Name: fmt.Sprintf("Mail %d", k+1), Type: domain.IntegrationTypeEmail, EmailProvider: provider})
	}
	for _, name := range names {
		s.limit(name, 1000000)
	}
}

// sendsOfTheDay puts n sends of the last 24 hours in the live throttle for the sender domain, spread over the day to the five destination groups.
func (s *shadowPG) sendsOfTheDay(name string, n int) {
	at := make([]time.Time, n)
	for i := range at {
		at[i] = s.clock().Add(-23*time.Hour - 30*time.Minute + time.Duration(i)*(23*time.Hour)/time.Duration(n))
	}
	s.worker.SeedDayForTests("ws-1", name, at, func(i int) domain.DestinationGroup { return domain.DestinationGroups[i%len(domain.DestinationGroups)] })
}

// waitingOf queues n due emails of about 10 kB of the sender domains, one after the other, each on the integration its domain sends from.
func (s *shadowPG) waitingOf(n, integrations int, names []string) {
	s.t.Helper()
	_, err := s.db.Exec(`
		INSERT INTO email_queue (id, status, priority, source_type, source_id, integration_id, provider_kind, contact_email, message_id, template_id, payload,
			attempts, max_attempts, created_at, updated_at, unchecked_first)
		SELECT 'w-' || lpad(i::text, 6, '0'), 'pending', 5, 'broadcast', 'camp-' || (i % 4), 'intg-' || (1 + (i % $3) % $4), 'smtp',
			'person' || i || '@' || (ARRAY['gmail.com', 'outlook.com', 'yahoo.com', 'icloud.com', 'example.net'])[1 + (i / 3) % 5],
			'm-' || i, 'tpl',
			jsonb_build_object('from_address', 'news@d' || lpad((i % $3)::text, 2, '0') || '.example.com', 'subject', 'Hello', 'html_content', repeat('x', 10000)),
			0, 3, $1::timestamptz + i * interval '1 millisecond', NOW(), false
		FROM generate_series(1, $2) AS i`, s.clock(), n, len(names), integrations)
	require.NoError(s.t, err)
}

// copiesCost is one world of the cost of the copies: its numbers.
type copiesCost struct {
	domains, sends, rounds, sent            int
	roundMean, roundOffMean                 time.Duration // a round with the comparison on, and off
	insideMean, insideSlowest               time.Duration // the comparison's own time inside a round
	shareMean, shareSlowest                 float64       // the same, in percent of the round
	heldLongest                             time.Duration // the longest one copy held the live throttle's mutex
	differencesUnexplained, differencesFail int
}

func (c copiesCost) String() string {
	gate := "gate of 2% met"
	if c.shareMean >= 2 {
		gate = "gate of 2% NOT met"
	}
	return fmt.Sprintf("%2d sender domains over 3 integrations, %5d sends of the day in each: round with the rule off %v, on %v; the comparison's own time inside a round: mean %v (%.2f%% of the round), slowest %v (%.2f%%), %s; a copy held the live mutex for %v at most; %d emails sent in the %d rounds",
		c.domains, c.sends, c.roundOffMean.Round(time.Millisecond), c.roundMean.Round(time.Millisecond), c.insideMean.Round(time.Microsecond), c.shareMean,
		c.insideSlowest.Round(time.Microsecond), c.shareSlowest, gate, c.heldLongest.Round(time.Microsecond), c.sent, c.rounds)
}

// measureCopies makes one world of the cost of the copies: domains sender domains with sends of the day in each, waiting emails in the queue and cycles of a round
// with the rule off and one with it on. What is not time is asserted here, every time: the rounds send, the comparison asked its questions (zero differences with
// zero questions is not a pass); the unexplained and failed differences are returned for the caller to count. The times are returned for the caller to judge.
func (s *shadowPG) measureCopies(domains, sends, waiting, cycles int) copiesCost {
	t := s.t
	defer queue.ShadowMaxDayForTests(1 << 30)() // the days here are over what the comparison runs for: this measures what it would cost
	const integrations = 3
	names := costNames(domains)
	s.wide(integrations, names)
	s.worker.ShadowCopyHeld() // sets the measure up
	for _, name := range names {
		s.sendsOfTheDay(name, sends)
	}
	s.waitingOf(waiting, integrations, names)

	setRule := func(on bool) {
		rules := domain.DefaultSendingRules()
		if on {
			rules.DecisionShadow = domain.DecisionShadowOn
		}
		s.workspace.Settings.SendingRules = &rules
	}
	var held []time.Duration
	round := func(on bool) (took, inside time.Duration) {
		setRule(on)
		s.worker.ShadowWait()
		s.setClock(s.clock().Add(2 * time.Minute)) // the minute's step is due beside every round with the rule on
		s.worker.ShadowSpent()
		s.worker.ShadowCopyHeld()
		began := time.Now()
		s.worker.RunRound(s.workspace)
		took = time.Since(began)
		inside = s.worker.ShadowSpent()
		if on {
			s.worker.ShadowWait() // the copy the minute's step makes beside the round is held against the live mutex as well
			held = append(held, s.worker.ShadowCopyHeld())
		}
		return took, inside
	}
	round(false)
	round(true)
	sentBefore := len(s.sent)
	held = nil
	var off, on, inside []time.Duration
	var share []float64
	for i := 0; i < cycles; i++ {
		took, _ := round(false)
		off = append(off, took)
		took, spent := round(true)
		on, inside = append(on, took), append(inside, spent)
		share = append(share, float64(spent)/float64(took)*100)
	}
	s.worker.ShadowWait()
	s.worker.ShadowFlushNow("ws-1")

	cost := copiesCost{domains: domains, sends: sends, rounds: len(off) + len(on), roundMean: meanOf(on), roundOffMean: meanOf(off), insideMean: meanOf(inside),
		insideSlowest: slowestOf(inside), heldLongest: slowestOf(held), sent: len(s.sent) - sentBefore}
	cost.shareMean = float64(meanOf(inside)) / float64(meanOf(on)) * 100
	for _, one := range share {
		cost.shareSlowest = max(cost.shareSlowest, one)
	}
	require.Positive(t, cost.sent, "the rounds send")
	cost.differencesUnexplained = len(s.differences(domain.SendDiffUnexplained))
	cost.differencesFail = len(s.differences(domain.SendDiffShadowFailed))
	questions, err := s.store.Questions(s.ctx, "ws-1", s.clock().Add(-24*time.Hour))
	require.NoError(t, err)
	var asked int64
	for _, q := range questions {
		asked += q.Asked
	}
	assert.Positive(t, asked, "the comparison asked its questions: zero differences is not a pass without questions")
	return cost
}

// TestShadowPG_Counts_TheCopiesWithADaysSendsInTheBuckets is the cost test below without its clock: the smallest world of the copies made small (3 sender domains with
// 200 sends of the day each, 1,000 waiting emails, two cycles), since it measures nothing, and what is not time: the rounds send, the comparison asked its
// questions, and it found no unexplained difference and never failed. It runs every time.
func TestShadowPG_Counts_TheCopiesWithADaysSendsInTheBuckets(t *testing.T) {
	s := newShadowPG(t, shadowDay, nil)
	cost := s.measureCopies(3, 200, 1000, 2)
	assert.Zero(t, cost.differencesUnexplained, "no unexplained difference")
	assert.Zero(t, cost.differencesFail, "the comparison never failed")
}

// The cost of the copies is judged from the numbers in the log, as the cost of the round is: the gate of the brief is 2% of a round, and the normal run, which
// measures the smallest world (3 sender domains with 2,000 sends of the day each, a few seconds), fails over 3%, which is a change that made the comparison cost
// more, whatever the machine. SEND_DECISION_COST_FULL=1 measures 3 and 10 sender domains with 2,000 and 10,000 sends of the day in each and only prints the
// table: it asserts nothing of the share, and says so in its log. It asserts on the clock, so it runs only when asked (the cost-tests switch), alone; it prints its
// numbers before it asserts.
func TestShadowPG_Cost_TheCopiesWithADaysSendsInTheBuckets(t *testing.T) {
	requireCostTests(t)
	worlds := [][2]int{{3, 2000}}
	failOver := 3.0
	if os.Getenv("SEND_DECISION_COST_FULL") != "" {
		worlds = [][2]int{{3, 2000}, {3, 10000}, {10, 2000}, {10, 10000}}
		failOver = 0
		t.Log("the full table only prints: no share is asserted")
	}
	cycles := 6
	if n := os.Getenv("SEND_DECISION_COST_CYCLES"); n != "" {
		_, _ = fmt.Sscan(n, &cycles)
	}
	var lines []string
	for _, w := range worlds {
		t.Run(fmt.Sprintf("%d sender domains with %d sends of the day each", w[0], w[1]), func(t *testing.T) {
			s := newShadowPG(t, shadowDay, nil)
			cost := s.measureCopies(w[0], w[1], 15000, cycles)
			t.Log(cost)
			lines = append(lines, cost.String())
			assert.Zero(t, cost.differencesUnexplained, "no unexplained difference")
			assert.Zero(t, cost.differencesFail, "the comparison never failed")
			if !raceDetector && failOver > 0 { // the detector makes the calculation several times slower, and the database not
				assert.Less(t, cost.shareMean, failOver, "%s", cost)
			}
		})
	}
	t.Logf("copies:\n%s", strings.Join(lines, "\n"))
}
