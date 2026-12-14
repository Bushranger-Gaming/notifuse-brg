package queue

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// A known name is given only when its proof is in the facts and nothing else is in the answer: a name that could cover a difference nobody has
// explained is worth nothing. The tests here each make one answer in which the name's own reason is true and something unrelated stands beside it
// or outside its bound, and ask for unexplained.

// sentAt adds sends of the sender domain at the moments given, to the group the world's others are in.
func (w *tableWorld) sentAt(name string, at ...time.Time) {
	sends := w.sends[name]
	if sends.ByGroup == nil {
		sends.ByGroup = map[domain.DestinationGroup][]time.Time{}
	}
	sends.ByGroup[domain.DestinationGroupOther] = append(sends.ByGroup[domain.DestinationGroupOther], at...)
	w.sends[name] = sends
}

// limitOf is the daily limit of the sender domain's record, which the flow's pool judges the day against.
func (w *tableWorld) limitOf(name string) int {
	record := w.records[name]
	return record.EffectiveDailyCap()
}

// dayOf makes the day of the sender domain 480, with n sends in it from the hours before, and the sends given at the moments given.
func dayOf(t *testing.T, older int, at ...time.Time) *tableWorld {
	t.Helper()
	world := newTableWorld(t)
	world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = 480 })
	if older > 0 {
		world.sent("plain.example.com", domain.DestinationGroupOther, older, false, time.Hour)
	}
	world.sentAt("plain.example.com", at...)
	return world
}

// The flow's pool keeps its count of the day for half a minute. Its count differs from the limit's own by what happened in that time, and
// by no more: lower by the places booked in it, higher by the sends that left the 24 hours in it.
func TestShadowClassify_Pool_CountOlderHasADirectionAndABound(t *testing.T) {
	const limit = 480
	free := func(counted int) func(a *domain.PoolSenderAsk) {
		return func(a *domain.PoolSenderAsk) { a.Counted, a.CountKnown = counted, true }
	}
	spent := func(counted int) func(a *domain.PoolSenderAsk) {
		return func(a *domain.PoolSenderAsk) {
			a.Free, a.OldCode, a.Counted, a.CountKnown = false, domain.SendCodeDomainDaySpent, counted, true
		}
	}
	now := tableDay
	recent := func(seconds ...int) []time.Time {
		var at []time.Time
		for _, s := range seconds {
			at = append(at, now.Add(-time.Duration(s)*time.Second))
		}
		return at
	}
	gone := func(seconds ...int) []time.Time { // sends that left the 24 hours that many seconds ago
		var at []time.Time
		for _, s := range seconds {
			at = append(at, now.Add(-domain.SenderDomainCapWindow-time.Duration(s)*time.Second))
		}
		return at
	}

	t.Run("lower: the pool counts 400 where the limit counts 480 of 480 and nothing was booked in the last half minute", func(t *testing.T) {
		name, words := poolAsked(t, dayOf(t, limit), free(400))
		assert.Equal(t, domain.SendDiffUnexplained, name)
		assert.Equal(t, "flow:free -> domain_day_spent", words)
	})
	t.Run("lower: 478 against 480 with two sends in the last 20 seconds", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, recent(5, 20)...), free(478))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name)
	})
	t.Run("lower: the same with one send in the last 20 seconds", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-1, recent(20)...), free(478))
		assert.Equal(t, domain.SendDiffUnexplained, name, "two short, and one place booked: the count's age explains one")
	})
	t.Run("lower: sends of the half minute before that are not the half minute", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, recent(45, 50)...), free(478))
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
	t.Run("lower: sends that left the 24 hours do not explain a count that is too low", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-1, append(gone(5, 20), recent(25)...)...), free(478))
		assert.Equal(t, domain.SendDiffUnexplained, name, "one booked place in the half minute, two short")
	})

	t.Run("higher: the pool counts 480 where the limit counts 400 and nothing left the 24 hours in the last half minute", func(t *testing.T) {
		name, words := poolAsked(t, dayOf(t, 400), spent(limit))
		assert.Equal(t, domain.SendDiffUnexplained, name)
		assert.Equal(t, "flow:domain_day_spent -> may_go", words)
	})
	t.Run("higher: 480 against 478 with two sends that left the 24 hours in the last 20 seconds", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, gone(10, 20)...), spent(limit))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name)
	})
	t.Run("higher: the same with one send that left", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, gone(20)...), spent(limit))
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
	t.Run("higher: sends booked in the last half minute do not explain a count that is too high", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-6, recent(5, 6, 7, 8)...), spent(limit))
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
	t.Run("higher: sends that left the 24 hours longer ago than half a minute are not in the bound", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, gone(40, 50)...), spent(limit))
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})

	t.Run("the two counts on one side of the limit are no difference of the clock", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-10, recent(5, 6)...), free(limit-12))
		assert.Empty(t, name, "both below the limit: the answers agree")
	})

	// The pool says when it read its count: the age is taken from that moment, when the question is asked, and not from a guess of half a minute. A count read
	// 25 seconds before the question lacks the places dated in those 25 seconds and none that are older.
	t.Run("a warm count's own read moment gives the bound its width", func(t *testing.T) {
		readAt := func(secondsBeforeTheQuestion int) func(a *domain.PoolSenderAsk) {
			return func(a *domain.PoolSenderAsk) {
				a.Counted, a.CountKnown = 478, true
				a.CountReadAt = tableDay.Add(-time.Duration(secondsBeforeTheQuestion) * time.Second)
			}
		}
		name, _ := poolAsked(t, dayOf(t, limit-2, recent(20, 21)...), readAt(25))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name, "booked 20 seconds before the question, 5 after the read")
		name, _ = poolAsked(t, dayOf(t, limit-2, recent(28, 29)...), readAt(25))
		assert.Equal(t, domain.SendDiffUnexplained, name, "booked 28 seconds before: before the read, so the count has them, and the old half minute would have named it")
		name, _ = poolAsked(t, dayOf(t, limit-2, recent(28, 29)...), readAt(30))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name, "a count read 30 seconds ago lacks them")
		name, _ = poolAsked(t, dayOf(t, limit-2, gone(5, 6)...), func(a *domain.PoolSenderAsk) {
			a.Free, a.OldCode, a.Counted, a.CountKnown, a.CountReadAt = false, domain.SendCodeDomainDaySpent, limit, true, tableDay.Add(-20*time.Second)
		})
		assert.Equal(t, domain.SendDiffPoolCountOlder, name, "the sends that left the day 5 seconds ago, after a read 20 seconds ago")
		name, _ = poolAsked(t, dayOf(t, limit-2, gone(25, 26)...), func(a *domain.PoolSenderAsk) {
			a.Free, a.OldCode, a.Counted, a.CountKnown, a.CountReadAt = false, domain.SendCodeDomainDaySpent, limit, true, tableDay.Add(-20*time.Second)
		})
		assert.Equal(t, domain.SendDiffUnexplained, name, "they left 25 seconds ago, before a read 20 seconds ago: the count had dropped them")
	})

	// The pool read its count at most half a minute before its question, and the question came twenty seconds after the copy was made: the places that
	// the pool's count can lack are the ones dated after (question - 30 s), whatever the copy's age.
	t.Run("the half minute is counted back from the question, not from the copy", func(t *testing.T) {
		name, _ := poolAskedLater(t, dayOf(t, limit-2, recent(5, 6)...), 20*time.Second, free(478))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name, "booked 25 seconds before the question")
		name, _ = poolAskedLater(t, dayOf(t, limit-2, recent(25, 26)...), 20*time.Second, free(478))
		assert.Equal(t, domain.SendDiffUnexplained, name, "booked 45 seconds before the question: the pool had read them")
		name, _ = poolAskedLater(t, dayOf(t, limit-2, recent(45, 46)...), 20*time.Second, free(478))
		assert.Equal(t, domain.SendDiffUnexplained, name)
		name, _ = poolAskedLater(t, dayOf(t, limit-2, gone(5, 6)...), 20*time.Second, spent(limit))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name, "sends whose 24 hours ended between (question - 30 s) and the copy")
		name, _ = poolAskedLater(t, dayOf(t, limit-2, gone(20, 21)...), 20*time.Second, spent(limit))
		assert.Equal(t, domain.SendDiffUnexplained, name, "ended before (question - 30 s): the pool's count had dropped them")
	})

	// The name needs the same limit on both sides: the pool's count of one limit says nothing of the function's count of another.
	t.Run("the same count, the same gap, another limit: unexplained", func(t *testing.T) {
		name, _ := poolAsked(t, dayOf(t, limit-2, recent(5, 20)...), func(a *domain.PoolSenderAsk) { a.Counted, a.CountKnown, a.Limit = 478, true, limit+1 })
		assert.Equal(t, domain.SendDiffUnexplained, name)
		name, _ = poolAsked(t, dayOf(t, limit-2, recent(5, 20)...), func(a *domain.PoolSenderAsk) { a.Counted, a.CountKnown, a.LimitKnown = 478, true, false })
		assert.Equal(t, domain.SendDiffUnexplained, name, "a pool that did not say its limit")
		name, _ = poolAsked(t, dayOf(t, limit-2, gone(10, 20)...), func(a *domain.PoolSenderAsk) {
			a.Free, a.OldCode, a.Counted, a.CountKnown, a.Limit = false, domain.SendCodeDomainDaySpent, limit, true, limit-1
		})
		assert.Equal(t, domain.SendDiffUnexplained, name, "the other direction")
		name, _ = poolAsked(t, dayOf(t, limit-2, recent(5, 20)...), free(478))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name, "the same limit on both sides")
	})
}

// poolAskedLater is poolAsked with the question put the wait given after the copy of the round's buckets was made.
func poolAskedLater(t *testing.T, world *tableWorld, wait time.Duration, mutate func(a *domain.PoolSenderAsk)) (string, string) {
	t.Helper()
	rows := poolAskedLaterRows(t, world, wait, mutate)
	if len(rows) == 0 {
		return "", ""
	}
	return rows[0].Name, rows[0].OldCode + " -> " + rows[0].NewCode
}

// poolAskedLaterRows is poolAskedLater with the rows the comparison wrote, which hold the details of the example.
func poolAskedLaterRows(t *testing.T, world *tableWorld, wait time.Duration, mutate func(a *domain.PoolSenderAsk)) []domain.SendDecisionDifference {
	t.Helper()
	worker, reads := world.reads()
	store := newMemoryStore()
	worker.SetSendDecisionStore(store)
	world.workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn
	round := worker.shadowBeginRound(world.workspace, reads)
	require.NotNil(t, round)
	round.startFacts()
	world.now = world.now.Add(wait)
	a := domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: tableIntegration, SenderDomain: "plain.example.com", Free: true,
		Checked: []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld, domain.SendCodeDomainDaySpent}, RecordsRead: true, CountsRead: true,
		Limit: world.limitOf("plain.example.com"), LimitKnown: true}
	mutate(&a)
	worker.shadow.PoolSenderAsked(tableWorkspace, a)
	worker.ShadowFlushNow(tableWorkspace)
	rows := store.rows()
	require.LessOrEqual(t, len(rows), 1)
	return rows
}

// unreadWait is the `unknown` of an answer that could not read what it names, as DecideSend writes it.
func unreadWait(names ...string) domain.Wait {
	return domain.Wait{Code: domain.SendCodeUnknown, Detail: "could not be read: " + strings.Join(names, ", ")}
}

// A limit of 0 that is really a failed read of the sends already made is not_read, and only when the function's whole answer is that failed read.
func TestShadowClassify_PutBack_NotReadOnlyWhenNothingElseIsInTheAnswer(t *testing.T) {
	failed := func(change func(w *tableWorld)) *putBackWorld {
		world := newTableWorld(t)
		world.failSeed = map[string]bool{"plain.example.com": true}
		if change != nil {
			change(world)
		}
		return newPutBackWorld(t, world)
	}
	t.Run("the failed read alone", func(t *testing.T) {
		p := failed(nil)
		name, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffNotRead, name)
	})
	t.Run("with the integration switched off beside it", func(t *testing.T) {
		p := failed(func(w *tableWorld) { off := false; w.integration.Enabled = &off })
		waits := p.worker.shadow.decide(p.facts, domain.SendQuestion{Scope: domain.ScopeEmail, Integration: tableIntegration, SenderDomain: "plain.example.com",
			Group: domain.DestinationGroupOther, SourceType: domain.EmailQueueSourceBroadcast, SourceID: shadowCampaign.ID})
		require.True(t, answerHas(waits, domain.SendCodeIntegrationOff) && answerHas(waits, domain.SendCodeUnknown), answerCodes(waits))
		name, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
	t.Run("with the sender domain's records not read beside it", func(t *testing.T) {
		p := failed(nil)
		p.facts.Records = domain.Read[domain.SenderRecordsFacts]{}
		name, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffUnexplained, name, "an unknown of another read is another fact")
	})
	t.Run("with a pause that holds beside it", func(t *testing.T) {
		p := failed(func(w *tableWorld) { w.paused = true })
		name, _ := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
}

// A pause or a new day that began between the round's reads and the last look is began_meanwhile, and only when the round's answer was empty and the
// answer of the last look holds nothing but what the clock brings.
func TestShadowClassify_PutBack_BeganMeanwhileOnlyWhenNothingElseIsInTheAnswer(t *testing.T) {
	before := time.Date(2026, 12, 13, 14, 59, 50, 0, time.UTC) // the pause begins at 01:00 in Brisbane, 15:00 UTC
	after := time.Date(2026, 12, 13, 15, 0, 5, 0, time.UTC)
	classify := func(p *putBackWorld, old domain.SendCode, probe bool) (string, bool) {
		q := domain.SendQuestion{Scope: domain.ScopeEmail, Integration: tableIntegration, SenderDomain: "plain.example.com", Group: domain.DestinationGroupOther,
			SourceType: domain.EmailQueueSourceBroadcast, SourceID: shadowCampaign.ID}
		waits := p.worker.shadow.decide(p.facts, q)
		return p.worker.shadow.classifyPutBack(p.lane, p.facts, q, old, after, waits, probe)
	}
	t.Run("nothing else: the pause began", func(t *testing.T) {
		world := newTableWorld(t)
		world.now = before
		name, differs := classify(newPutBackWorld(t, world), domain.SendCodeNightPause, false)
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffBeganMeanwhile, name)
	})
	t.Run("the sender domain was held at the round as well", func(t *testing.T) {
		world := newTableWorld(t)
		world.now = before
		world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.State = domain.SenderDomainStateHeldManual })
		name, differs := classify(newPutBackWorld(t, world), domain.SendCodeNightPause, false)
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffUnexplained, name, "the round's answer was not empty")
	})
	t.Run("the integration's circuit was open at the round: only the one test email may say so", func(t *testing.T) {
		world := newTableWorld(t)
		world.now = before
		world.breaker = true
		p := newPutBackWorld(t, world)
		name, _ := classify(p, domain.SendCodeNightPause, false)
		assert.Equal(t, domain.SendDiffUnexplained, name)
		name, _ = classify(p, domain.SendCodeNightPause, true)
		assert.Equal(t, domain.SendDiffBeganMeanwhile, name, "the test email after a pause for provider errors")
	})
	t.Run("a pause began and the sender domain's day is spent too, which the round knew", func(t *testing.T) {
		world := newTableWorld(t)
		world.now = before
		world.sent("plain.example.com", domain.DestinationGroupOther, 100, false, time.Hour)
		name, _ := classify(newPutBackWorld(t, world), domain.SendCodeNightPause, false)
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
}

// The pool went on when its own read failed: that explains what the read would have told, and nothing that comes from another fact.
func TestShadowClassify_Pool_ReadFailedExplainsOnlyItsOwnRead(t *testing.T) {
	t.Run("the records not read: the answer is that read, and the day's reason", func(t *testing.T) {
		name, words := poolAsked(t, newTableWorld(t), func(a *domain.PoolSenderAsk) { a.RecordsRead = false })
		assert.Equal(t, domain.SendDiffPoolReadFailed, name)
		assert.Equal(t, "flow:free -> unknown", words)
	})
	t.Run("the records not read, and the daily limits not read either", func(t *testing.T) {
		world := newTableWorld(t)
		world.failCaps = true
		name, words := poolAsked(t, world, func(a *domain.PoolSenderAsk) { a.RecordsRead = false })
		assert.Equal(t, domain.SendDiffUnexplained, name, "the second unknown comes from the round's own read")
		assert.Equal(t, "flow:free -> unknown", words)
	})
	t.Run("the counts not read, and the daily limits not read either: the round's own read failed, which is its name", func(t *testing.T) {
		world := newTableWorld(t)
		world.failCaps = true
		name, _ := poolAsked(t, world, func(a *domain.PoolSenderAsk) { a.CountsRead = false })
		assert.Equal(t, domain.SendDiffRoundReadFailed, name)
	})
	t.Run("the counts not read and nothing else", func(t *testing.T) {
		name, _ := poolAsked(t, newTableWorld(t), func(a *domain.PoolSenderAsk) { a.CountsRead = false })
		assert.Equal(t, domain.SendDiffPoolReadFailed, name)
	})
}

// The pool read for itself and went on while the worker's own round could not read what it reads: the function can only say `unknown`. That is
// round_read_failed, and only when every reason in the answer is such an `unknown` that names a read the round's own facts show as failed.
func TestShadowClassify_Pool_RoundReadFailedIsNarrow(t *testing.T) {
	roundCannotRead := func(world *tableWorld) *tableWorld {
		world.failRecords, world.failCaps = true, true
		return world
	}
	t.Run("the round could not read the records and the daily limits, and the pool went on", func(t *testing.T) {
		name, words := poolAsked(t, roundCannotRead(newTableWorld(t)), func(a *domain.PoolSenderAsk) { a.RecordsRead = false })
		assert.Equal(t, domain.SendDiffRoundReadFailed, name)
		assert.Equal(t, "flow:free -> unknown", words)
	})
	t.Run("the pool's own read failed and nothing else: pool_read_failed is tried first", func(t *testing.T) {
		name, _ := poolAsked(t, newTableWorld(t), func(a *domain.PoolSenderAsk) { a.RecordsRead = false })
		assert.Equal(t, domain.SendDiffPoolReadFailed, name)
	})
	t.Run("a pool that held the sender, and a round that could not read", func(t *testing.T) {
		name, _ := poolAsked(t, roundCannotRead(newTableWorld(t)), func(a *domain.PoolSenderAsk) { a.Free, a.OldCode = false, domain.SendCodeDomainHeld })
		assert.Equal(t, domain.SendDiffRoundReadFailed, name)
	})
	t.Run("the pool failed a read the round made: the round's own facts do not show it failed", func(t *testing.T) {
		world := newTableWorld(t)
		world.failCaps = true // the round could not read the limits; the records it read, and the pool's failed
		name, _ := poolAsked(t, world, func(a *domain.PoolSenderAsk) { a.RecordsRead = false })
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
	t.Run("a real difference beside the unknowns is still unexplained", func(t *testing.T) {
		world := roundCannotRead(newTableWorld(t))
		off := false
		world.integration.Enabled = &off
		name, words := poolAsked(t, world, func(a *domain.PoolSenderAsk) { a.RecordsRead = false })
		assert.Equal(t, domain.SendDiffUnexplained, name)
		assert.Contains(t, words, "integration_off")
	})
	t.Run("the same, put in by the hook for the one question", func(t *testing.T) {
		world := roundCannotRead(newTableWorld(t))
		worker, reads := world.reads()
		store := newMemoryStore()
		worker.SetSendDecisionStore(store)
		world.workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn
		require.NotNil(t, worker.shadowBeginRound(world.workspace, reads))
		ask := func() {
			worker.shadow.PoolSenderAsked(tableWorkspace, domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: tableIntegration, SenderDomain: "plain.example.com",
				Free: true, Checked: []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld, domain.SendCodeDomainDaySpent}, RecordsRead: false, CountsRead: true})
		}
		ask()
		worker.SetShadowAddOnce(domain.SendCodeDomainHeld)
		ask()
		ask()
		worker.ShadowFlushNow(tableWorkspace)
		assert.Equal(t, []string{"4 flow:free -> unknown+domain_held x1"}, store.named(domain.SendDiffUnexplained)[0:1])
		assert.Equal(t, []string{"4 flow:free -> unknown x2"}, store.named(domain.SendDiffRoundReadFailed))
	})
}

// round_read_failed is proven reason by reason: every `unknown` of the answer must name a read that the round's own facts show failed, and one that says
// nothing, or names a read that did not fail, makes the whole answer something else.
func TestShadowClassify_Pool_RoundReadFailedIsProvenReasonByReason(t *testing.T) {
	failedRound := domain.SendFacts{} // the zero facts: nothing could be read
	q := domain.SendQuestion{Scope: domain.ScopeSender, Integration: tableIntegration, SenderDomain: "plain.example.com"}

	t.Run("two unknowns, one of them with no detail", func(t *testing.T) {
		withDetail := unreadWait(domain.UnreadRecords, domain.UnreadDomainLimits)
		assert.True(t, roundReadFailed([]domain.Wait{withDetail}, failedRound, q))
		assert.False(t, roundReadFailed([]domain.Wait{withDetail, {Code: domain.SendCodeUnknown}}, failedRound, q), "the second says nothing of where it comes from")
		assert.False(t, roundReadFailed([]domain.Wait{{Code: domain.SendCodeUnknown}, withDetail}, failedRound, q))
		assert.False(t, roundReadFailed([]domain.Wait{{Code: domain.SendCodeUnknown, Detail: "could not be read: "}}, failedRound, q), "an empty list of reads")
		assert.False(t, roundReadFailed(nil, failedRound, q), "no reason at all")
	})

	t.Run("the same through the comparison, with the second unknown put in by the hook", func(t *testing.T) {
		world := newTableWorld(t)
		world.failRecords, world.failCaps = true, true
		worker, reads := world.reads()
		store := newMemoryStore()
		worker.SetSendDecisionStore(store)
		world.workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn
		require.NotNil(t, worker.shadowBeginRound(world.workspace, reads))
		ask := func() {
			worker.shadow.PoolSenderAsked(tableWorkspace, domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: tableIntegration, SenderDomain: "plain.example.com",
				Free: true, Checked: []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld, domain.SendCodeDomainDaySpent}, RecordsRead: false, CountsRead: true})
		}
		ask()
		worker.SetShadowAddOnce(domain.SendCodeUnknown) // an unknown that says nothing of what it could not read
		ask()
		worker.ShadowFlushNow(tableWorkspace)
		assert.Equal(t, []string{"4 flow:free -> unknown x1"}, store.named(domain.SendDiffRoundReadFailed))
		assert.Equal(t, []string{"4 flow:free -> unknown+unknown x1"}, store.named(domain.SendDiffUnexplained))
	})

	t.Run("an integration added after the round's snapshot is its own name, and no failed read", func(t *testing.T) {
		name, words := poolAsked(t, newTableWorld(t), func(a *domain.PoolSenderAsk) { a.IntegrationID = "intg-added-later" })
		assert.Equal(t, domain.SendDiffIntegrationNotInRound, name)
		assert.Equal(t, "flow:free -> unknown", words)
	})

	t.Run("an integration that the round's snapshot has is no such thing", func(t *testing.T) {
		assert.False(t, integrationNotInRound([]domain.Wait{unreadWait(domain.UnreadIntegration)}, domain.SendFacts{}, q, true))
		facts := domain.SendFacts{Integrations: map[string]domain.IntegrationFacts{tableIntegration: {Enabled: true}}}
		assert.False(t, integrationNotInRound([]domain.Wait{unreadWait(domain.UnreadIntegration)}, facts, q, false), "the facts have it")
		assert.True(t, integrationNotInRound([]domain.Wait{unreadWait(domain.UnreadIntegration)}, domain.SendFacts{}, q, false))
	})

	t.Run("an integration that is missing and a read that failed beside it: unexplained", func(t *testing.T) {
		world := newTableWorld(t)
		world.failCaps = true
		name, _ := poolAsked(t, world, func(a *domain.PoolSenderAsk) { a.IntegrationID = "intg-added-later" })
		assert.Equal(t, domain.SendDiffUnexplained, name, "two different reasons for one answer: neither name is proven for both")
	})

	t.Run("an integration that is missing and a real reason beside it: unexplained", func(t *testing.T) {
		world := newTableWorld(t)
		world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.State = domain.SenderDomainStateHeldManual })
		name, words := poolAsked(t, world, func(a *domain.PoolSenderAsk) { a.IntegrationID = "intg-added-later" })
		assert.Equal(t, domain.SendDiffUnexplained, name)
		assert.Contains(t, words, "domain_held")
	})
}

// not_read of a group: the answer's `unknown` is about the sends of the sender domain and about nothing else, and no reason stands beside it that
// the lane's own rules do not name.
func TestShadowClassify_Groups_NotReadOnlyWhenNothingElseIsInTheAnswer(t *testing.T) {
	day := unreadWait(domain.UnreadDay, domain.UnreadQuarterHour, domain.UnreadProviderShare)
	cases := []struct {
		name    string
		hits    []string
		waits   []domain.Wait
		partial bool
		want    string
	}{
		{"the failed read alone", []string{ruleDomainSpent}, []domain.Wait{day}, false, domain.SendDiffNotRead},
		{"beside a reason that another of the lane's rules names", []string{ruleDomainSpent, ruleGroupFull},
			[]domain.Wait{{Code: domain.SendCodeProviderRoomFull}, day}, false, domain.SendDiffNotRead},
		{"beside a slowdown that no rule of the lane names", []string{ruleDomainSpent}, []domain.Wait{{Code: domain.SendCodeProviderSlowdown}, day}, false, domain.SendDiffUnexplained},
		{"beside a share that no rule of the lane names", []string{ruleDomainSpent}, []domain.Wait{{Code: domain.SendCodeProviderShareFull}, day}, false, domain.SendDiffUnexplained},
		{"beside an integration that is off", []string{ruleDomainSpent}, []domain.Wait{{Code: domain.SendCodeIntegrationOff}, day}, false, domain.SendDiffUnexplained},
		{"beside a hold, in a lane that wrote down only the rule it stopped at", []string{ruleDomainSpent}, []domain.Wait{{Code: domain.SendCodeDomainHeld}, day}, true, domain.SendDiffUnexplained},
		{"an unknown of the records", []string{ruleDomainSpent}, []domain.Wait{unreadWait(domain.UnreadRecords)}, false, domain.SendDiffUnexplained},
		{"an unknown of the records beside the sends'", []string{ruleDomainSpent}, []domain.Wait{unreadWait(domain.UnreadDay, domain.UnreadRecords)}, false, domain.SendDiffUnexplained},
		{"an unknown with no word of what it could not read", []string{ruleDomainSpent}, []domain.Wait{{Code: domain.SendCodeUnknown}}, false, domain.SendDiffUnexplained},
		{"a group's full window that a failed read of the day cannot explain", []string{ruleGroupFull}, []domain.Wait{day}, false, domain.SendDiffUnexplained},
		{"the unchecked share that could not be counted", []string{rulePairUnchecked}, []domain.Wait{unreadWait(domain.UnreadUncheckedShare)}, false, domain.SendDiffNotRead},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			name, differs := classifyGroup(c.hits, c.waits, c.partial, true)
			assert.True(t, differs)
			assert.Equal(t, c.want, name)
		})
	}
}

// A count read more than a minute before the comparison cannot be placed against the copy (it keeps the sends that left the day for a minute before it): the
// day is not compared, whatever name its numbers would have had, and the reason is in the details. The clock moves on while the pool is reading.
func TestShadowClassify_Pool_ACountOlderThanAMinuteIsNotCompared(t *testing.T) {
	const limit = 480
	readAt := func(secondsBeforeTheCopy int) func(a *domain.PoolSenderAsk) {
		return func(a *domain.PoolSenderAsk) {
			a.Counted, a.CountKnown = 478, true
			a.CountReadAt = tableDay.Add(-time.Duration(secondsBeforeTheCopy) * time.Second)
		}
	}
	places := []time.Time{tableDay.Add(-5 * time.Second), tableDay.Add(-20 * time.Second)}

	t.Run("read 50 seconds before the comparison: it has its name, as before", func(t *testing.T) {
		rows := poolAskedLaterRows(t, dayOf(t, limit-2, places...), 0, readAt(50))
		require.Len(t, rows, 1)
		assert.Equal(t, domain.SendDiffPoolCountOlder, rows[0].Name)
	})
	t.Run("the clock moves 20 seconds on before the comparison: read 70 seconds before it, it is not compared", func(t *testing.T) {
		rows := poolAskedLaterRows(t, dayOf(t, limit-2, places...), 20*time.Second, readAt(50))
		require.Len(t, rows, 1)
		assert.Equal(t, domain.SendDiffNotCompared, rows[0].Name, "no name that rests on the count's age")
		var facts map[string]interface{}
		require.NoError(t, json.Unmarshal(rows[0].ExampleFacts, &facts))
		assert.Equal(t, "count_too_old", facts["reason"], "the reason is in the details")
		assert.EqualValues(t, 70, facts["count_age_seconds"])
	})
	t.Run("a count whose numbers no age explains is not compared either when it is too old, and is unexplained when it is not", func(t *testing.T) {
		young := poolAskedLaterRows(t, dayOf(t, limit), 0, func(a *domain.PoolSenderAsk) {
			a.Counted, a.CountKnown, a.CountReadAt = 400, true, tableDay.Add(-10*time.Second)
		})
		require.Len(t, young, 1)
		assert.Equal(t, domain.SendDiffUnexplained, young[0].Name)
		old := poolAskedLaterRows(t, dayOf(t, limit), 0, func(a *domain.PoolSenderAsk) {
			a.Counted, a.CountKnown, a.CountReadAt = 400, true, tableDay.Add(-90*time.Second)
		})
		require.Len(t, old, 1)
		assert.Equal(t, domain.SendDiffNotCompared, old[0].Name)
	})
	t.Run("the pool says the day is spent and the function says it is not: the same", func(t *testing.T) {
		spent := func(secondsBefore int) func(a *domain.PoolSenderAsk) {
			return func(a *domain.PoolSenderAsk) {
				a.Free, a.OldCode, a.Counted, a.CountKnown = false, domain.SendCodeDomainDaySpent, limit, true
				a.CountReadAt = tableDay.Add(-time.Duration(secondsBefore) * time.Second)
			}
		}
		sent := []time.Time{tableDay.Add(-24*time.Hour - 5*time.Second), tableDay.Add(-24*time.Hour - 20*time.Second)}
		rows := poolAskedLaterRows(t, dayOf(t, limit-2, sent...), 0, spent(50))
		require.Len(t, rows, 1)
		assert.Equal(t, domain.SendDiffPoolCountOlder, rows[0].Name)
		rows = poolAskedLaterRows(t, dayOf(t, limit-2, sent...), 20*time.Second, spent(50))
		require.Len(t, rows, 1)
		assert.Equal(t, domain.SendDiffNotCompared, rows[0].Name)
	})
}
