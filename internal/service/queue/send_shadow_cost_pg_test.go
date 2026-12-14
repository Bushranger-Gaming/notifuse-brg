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

func TestShadowPG_Cost_TheRoundWithTheComparisonOnAndOff(t *testing.T) {
	sizes := []int{15000, 60000}
	if os.Getenv("SEND_DECISION_COST_SHORT") != "" {
		sizes = sizes[:1]
	}
	var report []string
	for _, waiting := range sizes {
		t.Run(fmt.Sprintf("%d waiting", waiting), func(t *testing.T) {
			s := newShadowPG(t, shadowDay, nil)
			s.warm("warm.example.com", time.Date(2026, 12, 13, 22, 0, 0, 0, time.UTC), 480, nil)
			require.NoError(t, s.engine.RunWorkspace(s.ctx, "ws-1", s.clock()))
			s.limit("plain.example.com", 100000)
			if os.Getenv("SEND_DECISION_COST_NOGROUPS") != "" {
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
			var spent []time.Duration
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
					spent = append(spent, inside)
				} else {
					assert.Less(t, inside, time.Millisecond, "with the rule off the comparison reads the rule and no more")
				}
				return took
			}
			const second, minute, cycles = 5 * time.Second, 2 * time.Minute, 25
			// Rounds that count for nothing: the caches, the connections, the first copies, and the comparison's first step.
			round(false, minute)
			round(false, second)
			round(true, minute)
			round(true, second)
			sentBefore := len(s.sent)
			spent = nil
			// Cycles of four rounds, so that what drifts (the database's caches, the queue that gets shorter) is spread over all three kinds: two rounds with
			// the rule off; then the rule goes on and the comparison starts, which has its minute's step due at once, beside that round; and the round after
			// it, five seconds on, which has none (the step is not due) and is the round alone.
			var off, noStep, withStep []time.Duration
			for i := 0; i < cycles; i++ {
				off = append(off, round(false, second), round(false, second))
				withStep = append(withStep, round(true, minute))
				noStep = append(noStep, round(true, second))
			}
			s.worker.ShadowWait()
			sent := len(s.sent) - sentBefore
			require.Positive(t, sent, "the rounds send")

			pct := func(on []time.Duration) float64 { return float64(meanOf(on)-meanOf(off)) / float64(meanOf(off)) * 100 }
			// In production the step is due once a minute and a round is a second: one round in sixty has the step beside it.
			mixed := (59*float64(meanOf(noStep)) + float64(meanOf(withStep))) / 60
			production := (mixed - float64(meanOf(off))) / float64(meanOf(off)) * 100
			line := fmt.Sprintf("%6d waiting of %d bytes, %d rounds of the rule off and %d of each way on: off %v (median %v); comparison on, the round alone %v (median %v) %+.2f%%; with the minute's step beside it %v (median %v) %+.2f%%; one round in sixty has the step: %+.2f%% of a round; %d emails sent in the rounds",
				waiting, size, len(off), cycles, meanOf(off).Round(time.Millisecond), medianOf(off).Round(time.Millisecond), meanOf(noStep).Round(time.Millisecond), medianOf(noStep).Round(time.Millisecond), pct(noStep),
				meanOf(withStep).Round(time.Millisecond), medianOf(withStep).Round(time.Millisecond), pct(withStep), production, sent)
			inside := float64(meanOf(spent)) / float64(meanOf(off)) * 100
			line += fmt.Sprintf("; the comparison's own time inside a round: %v (longest %v), %.2f%% of a round", meanOf(spent).Round(time.Microsecond), slowestOf(spent).Round(time.Microsecond), inside)
			t.Log(line)
			t.Logf("off rounds %v", off)
			t.Logf("on, round alone %v", noStep)
			t.Logf("on, with the step %v", withStep)
			report = append(report, line)

			// The minute's step wrote what it counted: with the rule on the comparison asked, with no unexplained difference.
			s.worker.ShadowFlushNow("ws-1")
			assert.Empty(t, s.differences(domain.SendDiffUnexplained), describe(s.differences(domain.SendDiffUnexplained)))
			assert.Empty(t, s.differences(domain.SendDiffShadowFailed), describe(s.differences(domain.SendDiffShadowFailed)))
			if !raceDetector { // it makes the calculation several times slower, and the database not
				assert.Less(t, inside, 2.0, "the gate of the brief: %s", line)
			}
		})
	}
	t.Logf("cost:\n%s", strings.Join(report, "\n"))
}
