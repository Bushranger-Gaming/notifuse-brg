package queue_test

// The three honesty points of the brief that need the weeks: the 14 simulated days of B1a (the real worker on a real PostgreSQL, five minutes
// a step) run twice side by side, once with the comparison of the send decision off and once with it on, step by step on a clock that stands still
// inside a step. After every round the live state of the two workers (the throttle's buckets and what is started, the breakers, the
// snapshots of the reads, the log marks, the base of the unchecked share) is the same field by field; at the end the two sent the same emails
// in the same steps; and the comparison, which was asked every question of every round, counted no difference it cannot name.

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
)

// askPools has the comparison asked what a flow's pool and a broadcast's pool would find for every sender of the workspace, as the pools
// ask it: the integration's switch, the sender domain's state and its day, read as the pools read them (the records from the repository,
// the day from the worker's own count). A read that fails is the pool going on.
func (w *weeks) askPools() {
	w.t.Helper()
	records, err := w.domains.List(context.Background(), "ws-1")
	byDomain := map[string]domain.SenderDomain{}
	for _, record := range records {
		byDomain[domain.NormalizeSenderDomain(record.Domain)] = record
	}
	pools := w.worker.SendDecisionPools()
	if !pools.Enabled("ws-1") {
		return
	}
	for _, integration := range w.workspace.Integrations {
		for _, sender := range integration.EmailProvider.Senders {
			name := domain.SenderDomainOfEmail(sender.Email)
			for _, pool := range []string{domain.SendPoolFlow, domain.SendPoolBroadcast} {
				checks := []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld}
				if pool == domain.SendPoolFlow {
					checks = append(checks, domain.SendCodeDomainDaySpent)
				}
				ask := domain.PoolSenderAsk{Pool: pool, IntegrationID: integration.ID, SenderDomain: name, Free: true, Checked: checks, RecordsRead: err == nil, CountsRead: true}
				record, hasRecord := byDomain[name]
				switch {
				case !integration.SendingEnabled():
					ask.Free, ask.OldCode = false, domain.SendCodeIntegrationOff
				case err != nil || !hasRecord:
				case record.SenderDomainHeld():
					ask.Free, ask.OldCode = false, domain.SendCodeDomainHeld
				case pool == domain.SendPoolFlow:
					if answer := domain.CheckSenderEligibility(&record, w.worker.DomainSentToday("ws-1", name), domain.SenderSendContext{}); !answer.Eligible {
						ask.Free, ask.OldCode = false, domain.SendCodeDomainDaySpent
					}
				}
				pools.PoolSenderAsked("ws-1", ask)
			}
		}
	}
}

// firstDifference is the first line two texts differ at.
func firstDifference(a, b string) string {
	left, right := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(left) || i < len(right); i++ {
		var l, r string
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		if l != r {
			return fmt.Sprintf("line %d:\n  off: %s\n  on:  %s", i+1, l, r)
		}
	}
	return ""
}

// weeksOutcome is what two simulated worlds, the comparison off and on, did side by side, and what the comparison on counted.
type weeksOutcome struct {
	days        int
	off, on     *weeks
	totals      map[string]int64
	notCompared map[string]int64
	examples    map[string]string
	asked       map[int]int64
	sentCounted int64
}

// runShadowWeeks runs the two worlds side by side, step by step, for the days given, and checks what has to hold whatever the comparison counts: the live
// state is the same field by field after every round, and the two sent the same emails in the same minutes. before is called with each step's moment, on
// the world with the comparison on, before its round.
func runShadowWeeks(t *testing.T, days int, before func(now time.Time, on *weeks)) *weeksOutcome {
	t.Helper()
	// The circuit stays open for the hour the test says, not for the minute of the real clock.
	t.Setenv("CIRCUIT_BREAKER_COOLDOWN", "1h")
	started := time.Now()
	off, on := newWeeksWith(t, false, true), newWeeksWith(t, os.Getenv("SEND_DECISION_BASELINE") == "", true)
	require.False(t, off.workspace.Settings.EffectiveSendingRules().DecisionShadowOn())
	require.True(t, on.workspace.Settings.EffectiveSendingRules().DecisionShadowOn() || os.Getenv("SEND_DECISION_BASELINE") != "")

	var diverged string
	for step := 0; step < days*288 && diverged == ""; step++ {
		if before != nil {
			before(weeksStart.Add(time.Duration(step)*5*time.Minute), on)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			off.step(step, days, func() { off.worker.RunRound(off.workspace) })
		}()
		go func() {
			defer wg.Done()
			on.step(step, days, func() {
				on.worker.RunRound(on.workspace)
				on.worker.ShadowWait()
				// The minute's step, after the round, on the round's own lanes: the rounds of the weeks are five minutes apart, not a second.
				on.worker.ShadowStepNow("ws-1")
				on.askPools()
			})
		}()
		wg.Wait()
		if a, b := off.worker.LiveState(), on.worker.LiveState(); a != b {
			diverged = fmt.Sprintf("after the round of step %d (day %d, %s; sent %d and %d): %s", step, step/288, weeksStart.Add(time.Duration(step)*5*time.Minute).Format("01-02 15:04"), len(off.sent), len(on.sent), firstDifference(a, b))
			if os.Getenv("SEND_DECISION_DEBUG") != "" {
				t.Logf("OFF\n%s\nON\n%s", a, b)
			}
		}
	}
	require.Empty(t, diverged, "the live state is the same field by field after every round")

	on.worker.ShadowFlushNow("ws-1")
	assert.Equal(t, len(off.sent), len(on.sent))
	assert.Equal(t, off.sent, on.sent, "the same emails in the same minutes")
	assert.NotEmpty(t, on.sent)

	out := &weeksOutcome{days: days, off: off, on: on, totals: map[string]int64{}, notCompared: map[string]int64{}, examples: map[string]string{}, asked: map[int]int64{}}
	all, err := on.workspaceStore().Differences(context.Background(), "ws-1", weeksStart.Add(-time.Hour))
	require.NoError(t, err)
	for _, d := range all {
		out.totals[d.Name] += d.Count
		if d.Name == domain.SendDiffNotCompared {
			out.notCompared[fmt.Sprintf("m%d %s", d.Moment, d.OldCode)] += d.Count
		}
		if d.Name == domain.SendDiffUnexplained && out.examples[fmt.Sprint(d.Moment, d.OldCode, d.NewCode)] == "" {
			out.examples[fmt.Sprint(d.Moment, d.OldCode, d.NewCode)] = fmt.Sprintf("m%d %s -> %s x%d e.g. %s %s", d.Moment, d.OldCode, d.NewCode, d.Count, d.ExampleEntryID, d.ExampleFacts)
		}
	}
	questions, err := on.workspaceStore().Questions(context.Background(), "ws-1", weeksStart.Add(-time.Hour))
	require.NoError(t, err)
	for _, q := range questions {
		out.asked[q.Moment] += q.Asked
		out.sentCounted += q.EmailsSent
	}
	byKind := make([]string, 0)
	for kind, count := range out.totals {
		byKind = append(byKind, fmt.Sprintf("%s=%d", kind, count))
	}
	sort.Strings(byKind)
	t.Logf("%d days side by side in %s: %d emails sent by each; questions asked by moment %v; emails counted %d", days, time.Since(started).Round(time.Second), len(on.sent), out.asked, out.sentCounted)
	t.Logf("differences by name: %v", byKind)
	t.Logf("groups and emails not compared, by why: %v", out.notCompared)
	t.Logf("where the real time went, comparison off: %v", off.spent)
	t.Logf("where the real time went, comparison on: %v", on.spent)
	for _, line := range out.examples {
		t.Logf("unexplained: %s", line)
	}
	return out
}

func TestShadowPG_TwoSimulatedWeeks_TheSameEmailsTheSameMinutesTheSameLiveState(t *testing.T) {
	days := 14
	if short := os.Getenv("SEND_DECISION_DAYS"); short != "" {
		_, _ = fmt.Sscan(short, &days)
	}
	out := runShadowWeeks(t, days, nil)
	for _, moment := range []int{domain.SendMomentLeaves, domain.SendMomentGroups, domain.SendMomentPool} {
		assert.Positive(t, out.asked[moment], "moment %d was asked", moment)
	}
	assert.Equal(t, int64(len(out.on.sent)), out.sentCounted, "every email that left was counted as sent in its hour")
	assert.Zero(t, out.totals[domain.SendDiffUnexplained], "zero unexplained differences: %v", out.examples)
	assert.Zero(t, out.totals[domain.SendDiffShadowFailed], "the comparison itself never failed")
	if days == 14 {
		// The hour in which the sender domains' table is away (day 1, 12:00): every sender of both pools is asked at every step of it, and the round's own
		// reads of the records and of the daily limits failed with the pool's own: the answers are `unknown` and nothing else.
		assert.Equal(t, int64(154), out.totals[domain.SendDiffRoundReadFailed], "what the hour with the table gone is named")
	}
}

// round_read_failed is narrow: in the hour in which the table is away, one answer of the pool that holds a real difference besides the unknowns, put in
// by the test's hook, is still unexplained, and the others are named.
func TestShadowPG_TwoSimulatedWeeks_TheNameOfTheHourWithTheTableGoneIsNotWider(t *testing.T) {
	hooked := false
	out := runShadowWeeks(t, 2, func(now time.Time, on *weeks) {
		if !hooked && !now.Before(weeksAt(1, 12, 30)) {
			hooked = true
			on.worker.SetShadowAddOnce(domain.SendCodeDomainHeld)
		}
	})
	require.True(t, hooked)
	assert.Equal(t, int64(1), out.totals[domain.SendDiffUnexplained], "the one real difference: %v", out.examples)
	assert.Equal(t, int64(153), out.totals[domain.SendDiffRoundReadFailed], "the others of the hour are still named")
	for _, example := range out.examples {
		assert.Contains(t, example, "unknown+domain_held")
	}
}

// deleteCounter is the comparison's store that counts the deletes of old hours, and does them.
type deleteCounter struct {
	*repository.SendDecisionRepository
	deletes atomic.Int64
}

func (d *deleteCounter) DeleteBeforeIfIdle(ctx context.Context, workspaceID string, before time.Time) (bool, error) {
	done, err := d.SendDecisionRepository.DeleteBeforeIfIdle(ctx, workspaceID, before)
	if done {
		d.deletes.Add(1)
	}
	return done, err
}

// With the rule off no copy of the buckets is made at all: through rounds of several lanes, a pool pick and the daily delete of the old hours, the counter
// of copies stays at 0, and the delete is there to be counted.
func TestShadowPG_WithTheRuleOffNoCopyIsMade(t *testing.T) {
	w := newWeeksWith(t, false, true)
	require.False(t, w.workspace.Settings.EffectiveSendingRules().DecisionShadowOn())
	require.Greater(t, len(w.workspace.Integrations), 2, "several lanes")
	store := &deleteCounter{SendDecisionRepository: w.workspaceStore()}
	w.worker.SetSendDecisionStore(store)
	require.Zero(t, w.worker.ShadowCopyCount()) // sets the count up

	w.runWith(2, func() {
		w.worker.RunRound(w.workspace)
		w.worker.ShadowWait()
		// The pool pick of a flow and of a broadcast, as they ask: whether the comparison is on first, and nothing else while it says no. Asked all the same,
		// the comparison itself answers that it is off and makes no copy.
		pools := w.worker.SendDecisionPools()
		for _, integration := range w.workspace.Integrations {
			for _, sender := range integration.EmailProvider.Senders {
				ask := domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: integration.ID, SenderDomain: domain.SenderDomainOfEmail(sender.Email), Free: true,
					Checked: []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld, domain.SendCodeDomainDaySpent}, RecordsRead: true, CountsRead: true}
				assert.False(t, pools.Enabled("ws-1"))
				pools.PoolSenderAsked("ws-1", ask)
			}
		}
	})
	w.worker.ShadowWait()

	assert.NotEmpty(t, w.sent, "the lanes sent")
	assert.Zero(t, w.worker.ShadowCopyCount(), "no copy of the buckets with the rule off")
	assert.Equal(t, int64(2), store.deletes.Load(), "and the old hours were deleted once for each of the two days")
}
