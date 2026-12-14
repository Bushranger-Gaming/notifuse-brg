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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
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

func TestShadowPG_TwoSimulatedWeeks_TheSameEmailsTheSameMinutesTheSameLiveState(t *testing.T) {
	// The circuit stays open for the hour the test says, not for the minute of the real clock.
	t.Setenv("CIRCUIT_BREAKER_COOLDOWN", "1h")
	days := 14
	if short := os.Getenv("SEND_DECISION_DAYS"); short != "" {
		_, _ = fmt.Sscan(short, &days)
	}
	started := time.Now()
	off, on := newWeeksWith(t, false, true), newWeeksWith(t, os.Getenv("SEND_DECISION_BASELINE") == "", true)
	// A third world with the comparison off keeps a sender domain's day for the 24 hours the limiter kept before it kept a minute more.
	old := newWeeksWith(t, false, true)
	old.worker.SetDayKeepForTests(24 * time.Hour)
	require.False(t, off.workspace.Settings.EffectiveSendingRules().DecisionShadowOn())
	require.True(t, on.workspace.Settings.EffectiveSendingRules().DecisionShadowOn() || os.Getenv("SEND_DECISION_BASELINE") != "")

	var diverged string
	for step := 0; step < days*288 && diverged == ""; step++ {
		var wg sync.WaitGroup
		wg.Add(3)
		go func() {
			defer wg.Done()
			old.step(step, days, func() { old.worker.RunRound(old.workspace) })
		}()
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
	assert.Equal(t, old.sent, on.sent, "and the same with the limiter that keeps the day for the old 24 hours")
	perDomainAndDay := func(w *weeks) map[string]int {
		counts := map[string]int{}
		for to, at := range w.sent {
			counts[fmt.Sprintf("%s day %02d", w.sentFrom[to], int(at.Sub(weeksStart)/(24*time.Hour)))]++
		}
		return counts
	}
	assert.Equal(t, perDomainAndDay(old), perDomainAndDay(on), "the same emails from each sender domain on each day, not only in all")
	assert.Equal(t, perDomainAndDay(off), perDomainAndDay(on))
	assert.NotEmpty(t, on.sent)

	totals := map[string]int64{}
	notCompared := map[string]int64{}
	examples := map[string]string{}
	all, err := on.workspaceStore().Differences(context.Background(), "ws-1", weeksStart.Add(-time.Hour))
	require.NoError(t, err)
	for _, d := range all {
		totals[d.Name] += d.Count
		if d.Name == domain.SendDiffNotCompared {
			notCompared[fmt.Sprintf("m%d %s", d.Moment, d.OldCode)] += d.Count
		}
		if d.Name == domain.SendDiffUnexplained && examples[fmt.Sprint(d.Moment, d.OldCode, d.NewCode)] == "" {
			examples[fmt.Sprint(d.Moment, d.OldCode, d.NewCode)] = fmt.Sprintf("m%d %s -> %s x%d e.g. %s %s", d.Moment, d.OldCode, d.NewCode, d.Count, d.ExampleEntryID, d.ExampleFacts)
		}
	}
	questions, err := on.workspaceStore().Questions(context.Background(), "ws-1", weeksStart.Add(-time.Hour))
	require.NoError(t, err)
	asked := map[int]int64{}
	var sentCounted int64
	for _, q := range questions {
		asked[q.Moment] += q.Asked
		sentCounted += q.EmailsSent
	}
	byKind := make([]string, 0)
	for kind, count := range totals {
		byKind = append(byKind, fmt.Sprintf("%s=%d", kind, count))
	}
	sort.Strings(byKind)
	t.Logf("%d days side by side in %s: %d emails sent by each; questions asked by moment %v; emails counted %d", days, time.Since(started).Round(time.Second), len(on.sent), asked, sentCounted)
	t.Logf("differences by name: %v", byKind)
	t.Logf("groups and emails not compared, by why: %v", notCompared)
	t.Logf("where the real time went, comparison off: %v", off.spent)
	t.Logf("where the real time went, comparison on: %v", on.spent)
	for _, line := range examples {
		t.Logf("unexplained: %s", line)
	}
	for _, moment := range []int{domain.SendMomentLeaves, domain.SendMomentGroups, domain.SendMomentPool} {
		assert.Positive(t, asked[moment], "moment %d was asked", moment)
	}
	assert.Equal(t, int64(len(on.sent)), sentCounted, "every email that left was counted as sent in its hour")
	assert.Zero(t, totals[domain.SendDiffUnexplained], "zero unexplained differences: %v", examples)
	assert.Zero(t, totals[domain.SendDiffShadowFailed], "the comparison itself never failed")
}
