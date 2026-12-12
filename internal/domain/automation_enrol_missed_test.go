package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnrolMissedRequest_Validate(t *testing.T) {
	joined := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	t.Run("start is the default and the pace defaults to 250 an hour", func(t *testing.T) {
		req := &EnrolMissedRequest{WorkspaceID: "ws", AutomationID: "a", JoinedAfter: &joined}
		require.NoError(t, req.Validate())
		assert.Equal(t, EnrolMissedActionStart, req.Action)
		assert.Equal(t, DefaultEnrolMissedPerHour, req.PerHour)
	})

	t.Run("start needs a cut-off and a sane pace", func(t *testing.T) {
		zero := time.Time{}
		for name, req := range map[string]*EnrolMissedRequest{
			"no workspace":     {AutomationID: "a", JoinedAfter: &joined},
			"no automation":    {WorkspaceID: "ws", JoinedAfter: &joined},
			"no cut-off":       {WorkspaceID: "ws", AutomationID: "a"},
			"zero cut-off":     {WorkspaceID: "ws", AutomationID: "a", JoinedAfter: &zero},
			"negative pace":    {WorkspaceID: "ws", AutomationID: "a", JoinedAfter: &joined, PerHour: -5},
			"over the ceiling": {WorkspaceID: "ws", AutomationID: "a", JoinedAfter: &joined, PerHour: MaxEnrolMissedPerHour + 1},
			"unknown action":   {WorkspaceID: "ws", AutomationID: "a", Action: "explode"},
		} {
			assert.Error(t, req.Validate(), name)
		}
	})

	t.Run("steering needs no cut-off", func(t *testing.T) {
		for _, action := range []string{EnrolMissedActionPause, EnrolMissedActionResume, EnrolMissedActionStop, EnrolMissedActionStatus} {
			req := &EnrolMissedRequest{WorkspaceID: "ws", AutomationID: "a", Action: action}
			assert.NoError(t, req.Validate(), action)
		}
	})
}

func TestFindLifetimeDepositsField(t *testing.T) {
	assert.Equal(t, "custom_number_3", FindLifetimeDepositsField(map[string]string{
		"custom_number_1": "Age", "custom_number_3": "Lifetime deposits", "custom_number_9": "Total deposits"}),
		"the lowest numbered field whose label says lifetime or total deposits")
	assert.Equal(t, "custom_number_2", FindLifetimeDepositsField(map[string]string{"custom_number_2": "Deposit LTV"}))
	assert.Equal(t, "custom_number_4", FindLifetimeDepositsField(map[string]string{"custom_number_4": "total DEPOSITS (AUD)"}))
	assert.Empty(t, FindLifetimeDepositsField(map[string]string{"custom_number_1": "Deposit count", "custom_number_2": "Lifetime bonus"}), "a deposit field that is not the lifetime total")
	assert.Empty(t, FindLifetimeDepositsField(map[string]string{"custom_string_1": "Lifetime deposits"}), "only a numeric field can be ordered by")
	assert.Empty(t, FindLifetimeDepositsField(map[string]string{"custom_number_16": "Lifetime deposits"}), "and only one that exists")
	assert.Empty(t, FindLifetimeDepositsField(nil))
}

func TestValidEnrolMissedOrderField(t *testing.T) {
	for _, ok := range []string{"custom_number_1", "custom_number_15"} {
		assert.True(t, ValidEnrolMissedOrderField(ok), ok)
	}
	for _, bad := range []string{"", "joined_at", "custom_number_0", "custom_number_16", "custom_string_1", "custom_number_1; DROP TABLE contacts", "email"} {
		assert.False(t, ValidEnrolMissedOrderField(bad), bad)
	}
}

func TestEnrolMissedLeftOut_Total(t *testing.T) {
	assert.Equal(t, int64(10), EnrolMissedLeftOut{Suppressed: 1, SelfExcluded: 2, Disabled: 3, ConditionsNotMet: 4}.Total())
}

func TestEnrolMissedErrors(t *testing.T) {
	assert.Equal(t, "must be live", (&EnrolMissedRefusedError{Message: "must be live"}).Error())
	assert.Contains(t, (&EnrolMissedRunningError{TaskID: "t-1"}).Error(), "t-1")
}
