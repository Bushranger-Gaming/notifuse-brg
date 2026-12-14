package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"
)

// The comparison of the send decision (docs/send-decision-shadow.md): beside the live sending, the worker asks
// DecideSend the questions the old checks answer and counts where the two disagree. It sends, holds and delays
// nothing. The counts are kept in memory and written once a minute to two small tables of the workspace's
// database, by the hour; nothing here is written while the sending rule decision_shadow is off.

// The moments the two answers are compared at, and the fifth number counted beside them.
const (
	// SendMomentShadow is no moment of the sending: it is the comparison itself, for the counts of its own failures (shadow_failed).
	SendMomentShadow = 0
	// SendMomentLeaves is an email that leaves, right before the provider call: it goes, so the function must say "may go".
	SendMomentLeaves = 1
	// SendMomentPutBack is an email taken from the queue and put back: the reason it was put back with must be in the answer.
	SendMomentPutBack = 2
	// SendMomentGroups is a group of waiting emails once a minute: what the fetch left out, and why, against the group's reasons.
	SendMomentGroups = 3
	// SendMomentPool is a flow or a broadcast picking a sender: free or not, against the function's answer for the sender.
	SendMomentPool = 4
	// SendMomentOneClock is not a moment: it is the number of emails one clock for the daily limit would have allowed more or fewer,
	// kept beside the differences and never counted with them.
	SendMomentOneClock = 5
)

// The names a difference is counted under. The first five are the known differences: expected, and kept or
// ended on purpose by the piece that puts the sending on the new function. Every other difference is unexplained.
const (
	// SendDiffTwoSeconds is the last look and the limit two seconds apart: the round looks two seconds ahead for a place, the last look does not.
	SendDiffTwoSeconds = "two_seconds"
	// SendDiffPoolReadFailed is the pool going on when its own read failed, where the function says it cannot know.
	SendDiffPoolReadFailed = "pool_read_failed"
	// SendDiffRoundReadFailed is the pool's question answered `unknown` only, because reads of the worker's own round failed (its records, its daily limits)
	// and the pool, which reads for itself, went on: every reason in the answer is such a read, and the round's own facts show each of them failed.
	SendDiffRoundReadFailed = "round_read_failed"
	// SendDiffIntegrationNotInRound is the pool's question about an integration that the round's own snapshot of the workspace does not have (it was added
	// after the round read it): the function can only say `unknown` of it, and no read failed. Given only when that is the whole answer.
	SendDiffIntegrationNotInRound = "integration_not_in_round"
	// SendDiffPoolCountOlder is the flow's pool answering from its own count of the day, which it keeps for half a minute: near the
	// limit it is a few emails behind the limit's own.
	SendDiffPoolCountOlder = "pool_count_older"
	// SendDiffNotRead is a limit of 0 that is really a failed read of the sends already made.
	SendDiffNotRead = "not_read"
	// SendDiffLastLookOnly is what only the last look knows: an unsubscribe, the block list, a check or a delivery that came in since,
	// the one test email after a pause for provider errors, a read of the person that failed.
	SendDiffLastLookOnly = "last_look_only"
	// SendDiffBeganMeanwhile is a pause or a new day that began between the round's reads and the send.
	SendDiffBeganMeanwhile = "began_meanwhile"
	// SendDiffUnexplained is every other difference. It is an error in the new function until shown otherwise.
	SendDiffUnexplained = "unexplained"
	// SendDiffShadowFailed counts a question the comparison could not ask or a minute it could not do (a panic, a read that took
	// over two seconds): it is the comparison failing, never a difference of the two answers.
	SendDiffShadowFailed = "shadow_failed"
	// SendDiffNotRunTooMany counts the rounds in which the comparison did not run for a workspace because one of its sender domains has a daily limit,
	// or holds places in its day, over what the comparison can look at without costing the sending more than it is worth (the number is the comparison's
	// own, not named here). It is no difference and no failure: it is the comparison saying that it has stopped, and why.
	SendDiffNotRunTooMany = "not_run_too_many"
	// SendDiffNotCompared counts the groups of waiting emails the minute could not compare, by why: it is no difference, but a comparison
	// that skips most of its groups must say so.
	SendDiffNotCompared = "not_compared"
	// SendDiffOneClock names the fifth number's rows.
	SendDiffOneClock = "one_clock"
)

// SendDecisionDifference is one kind of difference in one hour: one row, however often it happened, so that a fault
// is 24 rows a day and not 15,000. The example is one email (its queue id) and the facts of that example as JSON:
// limits, counts and states, never an address or a name.
type SendDecisionDifference struct {
	Hour           time.Time       `json:"hour"`
	Moment         int             `json:"moment"`
	OldCode        string          `json:"old_code"`
	NewCode        string          `json:"new_code"`
	Name           string          `json:"name"`
	Count          int64           `json:"count"`
	LastAt         time.Time       `json:"last_at"`
	ExampleEntryID string          `json:"example_entry_id,omitempty"`
	ExampleFacts   json.RawMessage `json:"example_facts,omitempty"`
}

// SendDecisionQuestions is how many questions were asked at one moment in one hour, and how many emails the worker
// sent in it (kept on the row of the first moment). Zero differences with zero questions is not a pass.
type SendDecisionQuestions struct {
	Hour       time.Time `json:"hour"`
	Moment     int       `json:"moment"`
	Asked      int64     `json:"asked"`
	EmailsSent int64     `json:"emails_sent"`
}

// SendDecisionBatch is what one flush writes, in one statement.
type SendDecisionBatch struct {
	Differences []SendDecisionDifference `json:"differences"`
	Questions   []SendDecisionQuestions  `json:"questions"`
}

// WaitingGroup is one group of waiting emails, which all get the same answer: the integration they are queued on, the
// sender domain they leave from, the destination group of the address, the campaign and the mark of the unchecked
// share. ExampleEntryID is the id of one of its emails.
type WaitingGroup struct {
	IntegrationID  string
	SenderDomain   string
	Group          DestinationGroup
	SourceType     EmailQueueSourceType
	SourceID       string
	UncheckedFirst bool
	Count          int64
	ExampleEntryID string
}

//go:generate mockgen -destination mocks/mock_send_decision_store.go -package mocks github.com/Notifuse/notifuse/internal/domain SendDecisionStore,SendDecisionPoolShadow,SendDecisionService

// SendDecisionStore is what the comparison reads and writes. It is the only door to the two tables and to the queue's
// groups; with the rule off nothing of it is called.
type SendDecisionStore interface {
	// WaitingGroups reads the groups of the emails that are due, once a minute, within ctx's limit.
	WaitingGroups(ctx context.Context, workspaceID string) ([]WaitingGroup, error)
	// Flush adds the counts of a minute to the hour's rows, in one statement.
	Flush(ctx context.Context, workspaceID string, batch SendDecisionBatch) error
	// DeleteBefore removes the rows of the hours before the time given.
	DeleteBefore(ctx context.Context, workspaceID string, before time.Time) error
	// DeleteBeforeIfIdle is DeleteBefore for the daily delete of a workspace that no round is asking about: it uses a pool of the workspace's database that
	// is ALREADY open and has a connection idle, and creates none. It answers false, with no error, when there is no such pool: nothing was deleted, and
	// the caller tries again after a later round. All of its work is held to the context's limit.
	DeleteBeforeIfIdle(ctx context.Context, workspaceID string, before time.Time) (done bool, err error)
	// Differences and Questions read the two tables for the route: the hours from since on.
	Differences(ctx context.Context, workspaceID string, since time.Time) ([]SendDecisionDifference, error)
	Questions(ctx context.Context, workspaceID string, since time.Time) ([]SendDecisionQuestions, error)
}

// SendDecisionPoolShadow is what a flow's pool and a broadcast's pool are given to tell the comparison which
// sender they picked from and what they found free. They call Enabled first and nothing else while it says no.
type SendDecisionPoolShadow interface {
	// Enabled says whether the workspace's comparison is on and wants the pools' answers.
	Enabled(workspaceID string) bool
	// PoolSenderAsked says what the pool answered for one sender it asked about.
	PoolSenderAsked(workspaceID string, ask PoolSenderAsk)
	// PoolFailed counts a panic in what a pool does for the comparison (the pools recover it and go on with their pick).
	PoolFailed(workspaceID string)
}

// The pools the second kind of question comes from.
const (
	SendPoolFlow      = "flow"
	SendPoolBroadcast = "broadcast"
)

// PoolSenderAsk is one sender a pool asked about and what it found: the integration its route names and the
// domain its address is on, free or not and why, and which of the checks the pool makes it made. The broadcast's
// pool asks only whether the integration is on and the domain held; the flow's pool also asks the day. The
// comparison asks the function the same checks only, and no more.
type PoolSenderAsk struct {
	Pool          string
	IntegrationID string
	SenderDomain  string
	// Free is the pool's answer: the sender may be picked as far as these checks say. OldCode is the check that
	// held it when it is not free: integration_off, domain_held or domain_day_spent.
	Free    bool
	OldCode SendCode
	// Checked are the checks of the pool, as codes of the function.
	Checked []SendCode
	// RecordsRead and CountsRead say the pool's own reads worked for this sender: with one that failed the pool goes on, and a
	// difference with the function's answer is counted as pool_read_failed. CountsRead is of the sender's own day: a sender whose day
	// the pool never asked (its domain has no record) has it true whatever happened to the others'.
	RecordsRead bool
	CountsRead  bool
	// Counted is how many emails of the sender domain's day the pool counted, when it asked that (CountKnown), and CountReadAt when it read that count: the
	// pool keeps a count for half a minute, so it is the moment of the read that says what the count can lack or still hold, and not the moment of the question.
	// Zero when the pool did not say.
	Counted     int
	CountKnown  bool
	CountReadAt time.Time
	// Limit is the daily limit the pool judged the count against (the effective daily cap of the sender domain's record), when it has one (LimitKnown).
	// The comparison names a difference of the day after the pool's own count or the two seconds only when the function judges against the same limit.
	Limit      int
	LimitKnown bool
}

// SendDecisionHour is one hour of the route's answer.
type SendDecisionHour struct {
	Hour        time.Time        `json:"hour"`
	Asked       map[string]int64 `json:"asked"`
	EmailsSent  int64            `json:"emails_sent"`
	Differences map[string]int64 `json:"differences"`
}

// SendDecisionOneClockHour is the fifth number of one sender in one hour.
type SendDecisionOneClockHour struct {
	Hour   time.Time `json:"hour"`
	Sender string    `json:"sender"`
	More   int64     `json:"more"`
	Fewer  int64     `json:"fewer"`
}

// SendDecisionReport is the answer of sendDecision.differences: the last 14 days by hour, the totals by name,
// the newest example of every unexplained kind, and the hours in which emails were sent and no question was asked.
type SendDecisionReport struct {
	Since            time.Time                  `json:"since"`
	Until            time.Time                  `json:"until"`
	Hours            []SendDecisionHour         `json:"hours"`
	TotalsByName     map[string]int64           `json:"totals_by_name"`
	UnexplainedKinds []SendDecisionDifference   `json:"unexplained_examples"`
	SilentHours      []time.Time                `json:"silent_hours"`
	OneClock         []SendDecisionOneClockHour `json:"one_clock"`
}

// SendDecisionService answers the route sendDecision.differences: the counts of the last 14 days, read from the two small tables, with no
// work on the queue.
type SendDecisionService interface {
	Differences(ctx context.Context, workspaceID string) (*SendDecisionReport, error)
	// SetShadow switches the comparison on or off and does nothing else.
	SetShadow(ctx context.Context, req SetDecisionShadowRequest) (*DecisionShadowChange, error)
}

// SetDecisionShadowRequest switches the comparison of the send decision on or off. These are all the fields there are: the route refuses
// a body with any other, so that nobody believes another sending rule was changed with it.
type SetDecisionShadowRequest struct {
	WorkspaceID    string `json:"workspace_id"`
	DecisionShadow string `json:"decision_shadow"`
}

// Validate checks the request.
func (r *SetDecisionShadowRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if r.DecisionShadow != DecisionShadowOn && r.DecisionShadow != DecisionShadowOff {
		return fmt.Errorf("decision_shadow must be %q or %q", DecisionShadowOn, DecisionShadowOff)
	}
	return nil
}

// DecisionShadowChange is what the switch was and is.
type DecisionShadowChange struct {
	Before string `json:"before"`
	After  string `json:"after"`
}

// SenderPoolCountsTTL is how long the flow's pool keeps its count of a sender domain's day before it reads it again. The pool's pick and the
// comparison both take it from here: it is the most the pool's count can be behind the limit's own.
const SenderPoolCountsTTL = 30 * time.Second

// SendDecisionKeepDays is how long the hours are kept: older rows are deleted by the flush, once an hour.
const SendDecisionKeepDays = 14

// BuildSendDecisionReport makes the route's answer from the two tables' rows, by hour. An hour with emails sent and no
// question about one that left is silent. The fifth number's rows are read out of the differences and never counted with them.
func BuildSendDecisionReport(since, until time.Time, differences []SendDecisionDifference, questions []SendDecisionQuestions) SendDecisionReport {
	report := SendDecisionReport{Since: since, Until: until, Hours: []SendDecisionHour{}, TotalsByName: map[string]int64{},
		UnexplainedKinds: []SendDecisionDifference{}, SilentHours: []time.Time{}, OneClock: []SendDecisionOneClockHour{}}
	byHour := map[time.Time]*SendDecisionHour{}
	hour := func(at time.Time) *SendDecisionHour {
		at = at.UTC().Truncate(time.Hour)
		if found, ok := byHour[at]; ok {
			return found
		}
		made := &SendDecisionHour{Hour: at, Asked: map[string]int64{}, Differences: map[string]int64{}}
		byHour[at] = made
		return made
	}
	for _, q := range questions {
		h := hour(q.Hour)
		h.Asked[momentName(q.Moment)] += q.Asked
		h.EmailsSent += q.EmailsSent
	}
	oneClock := map[[2]interface{}]*SendDecisionOneClockHour{}
	var oneClockKeys [][2]interface{}
	newest := map[[3]string]SendDecisionDifference{}
	for _, d := range differences {
		if d.Moment == SendMomentOneClock {
			key := [2]interface{}{d.Hour.UTC().Truncate(time.Hour), d.OldCode}
			row, ok := oneClock[key]
			if !ok {
				row = &SendDecisionOneClockHour{Hour: d.Hour.UTC().Truncate(time.Hour), Sender: d.OldCode}
				oneClock[key] = row
				oneClockKeys = append(oneClockKeys, key)
			}
			if d.NewCode == "more" {
				row.More += d.Count
			} else {
				row.Fewer += d.Count
			}
			continue
		}
		hour(d.Hour).Differences[d.Name] += d.Count
		report.TotalsByName[d.Name] += d.Count
		if d.Name == SendDiffUnexplained {
			key := [3]string{strconv.Itoa(d.Moment), d.OldCode, d.NewCode}
			if seen, ok := newest[key]; !ok || d.LastAt.After(seen.LastAt) {
				newest[key] = d
			}
		}
	}
	for _, key := range oneClockKeys {
		report.OneClock = append(report.OneClock, *oneClock[key])
	}
	for _, d := range newest {
		report.UnexplainedKinds = append(report.UnexplainedKinds, d)
	}
	sortDifferences(report.UnexplainedKinds)
	for _, h := range byHour {
		report.Hours = append(report.Hours, *h)
	}
	sortHours(report.Hours)
	for _, h := range report.Hours {
		// Judged by the emails that leave alone: the groups are asked every minute whatever else has stopped.
		if h.EmailsSent > 0 && h.Asked[momentName(SendMomentLeaves)] == 0 {
			report.SilentHours = append(report.SilentHours, h.Hour)
		}
	}
	return report
}

func momentName(moment int) string { return strconv.Itoa(moment) }

func sortDifferences(list []SendDecisionDifference) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Moment != list[j].Moment {
			return list[i].Moment < list[j].Moment
		}
		if list[i].OldCode != list[j].OldCode {
			return list[i].OldCode < list[j].OldCode
		}
		return list[i].NewCode < list[j].NewCode
	})
}

func sortHours(list []SendDecisionHour) {
	sort.Slice(list, func(i, j int) bool { return list[i].Hour.Before(list[j].Hour) })
}
