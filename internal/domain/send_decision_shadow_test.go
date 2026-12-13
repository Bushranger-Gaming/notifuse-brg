package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildSendDecisionReport(t *testing.T) {
	hour := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	later := hour.Add(time.Hour)
	since, until := hour.Add(-time.Hour), later.Add(time.Hour)

	t.Run("an empty database is an empty report, with lists and not nulls", func(t *testing.T) {
		report := BuildSendDecisionReport(since, until, nil, nil)
		encoded, err := json.Marshal(report)
		require.NoError(t, err)
		assert.JSONEq(t, `{"since":"2026-12-14T02:00:00Z","until":"2026-12-14T05:00:00Z","hours":[],"totals_by_name":{},"unexplained_examples":[],"silent_hours":[],"one_clock":[]}`, string(encoded))
	})

	t.Run("hours, totals by name, the newest example of each unexplained kind, the silent hours and the fifth number apart", func(t *testing.T) {
		old := SendDecisionDifference{Hour: hour, Moment: 2, OldCode: "night_pause", NewCode: "may_go", Name: SendDiffUnexplained, Count: 2, LastAt: hour.Add(5 * time.Minute), ExampleEntryID: "e-old"}
		newer := SendDecisionDifference{Hour: later, Moment: 2, OldCode: "night_pause", NewCode: "may_go", Name: SendDiffUnexplained, Count: 1, LastAt: later.Add(time.Minute), ExampleEntryID: "e-new"}
		other := SendDecisionDifference{Hour: later, Moment: 3, OldCode: "domain_held", NewCode: "may_go", Name: SendDiffUnexplained, Count: 4, LastAt: later, ExampleEntryID: "e-held"}
		known := SendDecisionDifference{Hour: later, Moment: 2, OldCode: "domain_day_spent", NewCode: "may_go", Name: SendDiffTwoSeconds, Count: 7, LastAt: later}
		one := []SendDecisionDifference{
			{Hour: hour, Moment: SendMomentOneClock, OldCode: "a.example.com", NewCode: "more", Name: SendDiffOneClock, Count: 12},
			{Hour: hour, Moment: SendMomentOneClock, OldCode: "a.example.com", NewCode: "fewer", Name: SendDiffOneClock, Count: 3},
		}
		questions := []SendDecisionQuestions{
			{Hour: hour, Moment: 1, Asked: 5, EmailsSent: 5},
			{Hour: later, Moment: 1, Asked: 0, EmailsSent: 9}, // sent, and only the groups were asked: silent
			{Hour: later, Moment: 3, Asked: 14},
			{Hour: later.Add(time.Hour), Moment: 1, Asked: 0, EmailsSent: 3}, // silent too
		}
		report := BuildSendDecisionReport(since, until, append([]SendDecisionDifference{old, newer, other, known}, one...), questions)

		require.Len(t, report.Hours, 3)
		assert.Equal(t, map[string]int64{SendDiffUnexplained: 7, SendDiffTwoSeconds: 7}, report.TotalsByName, "the fifth number is in no total")
		assert.Equal(t, int64(5), report.Hours[0].Asked["1"])
		assert.Equal(t, int64(2), report.Hours[0].Differences[SendDiffUnexplained])
		assert.Equal(t, int64(14), report.Hours[1].Asked["3"])
		require.Len(t, report.UnexplainedKinds, 2, "one example for each kind of unexplained difference, the newest")
		assert.Equal(t, "e-new", report.UnexplainedKinds[0].ExampleEntryID)
		assert.Equal(t, "e-held", report.UnexplainedKinds[1].ExampleEntryID)
		assert.Equal(t, []time.Time{later, later.Add(time.Hour)}, report.SilentHours, "emails sent and no question: zero differences there is not a pass")
		assert.Equal(t, []SendDecisionOneClockHour{{Hour: hour, Sender: "a.example.com", More: 12, Fewer: 3}}, report.OneClock)
	})
}
