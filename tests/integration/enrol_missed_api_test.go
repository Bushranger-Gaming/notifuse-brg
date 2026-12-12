package integration

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// enrolMissedCall posts to automations.enrolMissed and returns the status and the decoded body.
func (h *enrolMissedHarness) enrolMissedCall(body map[string]interface{}) (int, map[string]interface{}) {
	body["workspace_id"] = h.workspaceID
	resp, err := h.suite.APIClient.Post("/api/automations.enrolMissed", body)
	require.NoError(h.t, err)
	raw := h.readBody(resp)
	decoded := map[string]interface{}{}
	require.NoErrorf(h.t, json.Unmarshal([]byte(raw), &decoded), "body: %s", raw)
	return resp.StatusCode, decoded
}

// cron asks the task system to run what is due. The endpoint answers at once and the work goes on
// in the background, so this waits a moment for it.
func (h *enrolMissedHarness) cron() {
	resp, err := h.suite.APIClient.ExecutePendingTasks(10)
	require.NoError(h.t, err)
	_ = h.readBody(resp)
	time.Sleep(1200 * time.Millisecond)
}

func (h *enrolMissedHarness) taskStatus(taskID string) string {
	var status string
	require.NoError(h.t, h.suite.DBManager.GetDB().QueryRowContext(h.ctx, `SELECT status FROM tasks WHERE id = $1::uuid`, taskID).Scan(&status))
	return status
}

// TestEnrolMissedAPI drives automations.enrolMissed over HTTP, with the task system running the
// run: the preview, the start, a second start, the pace, pause, resume and stop.
func TestEnrolMissedAPI(t *testing.T) {
	h := newEnrolMissedHarness(t)
	cutoff := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	cutoffText := cutoff.Format(time.RFC3339)

	t.Run("refusals", func(t *testing.T) {
		draft, _ := h.newFlow("once", nil)
		status, body := h.enrolMissedCall(map[string]interface{}{"automation_id": draft, "joined_after": cutoffText})
		assert.Equal(t, http.StatusBadRequest, status, "a flow that is not live: %v", body)

		live, _ := h.newFlow("once", nil)
		h.activate(live)
		status, _ = h.enrolMissedCall(map[string]interface{}{"automation_id": live})
		assert.Equal(t, http.StatusBadRequest, status, "joined_after is required")
		status, _ = h.enrolMissedCall(map[string]interface{}{"automation_id": live, "joined_after": cutoffText, "per_hour": 1000000})
		assert.Equal(t, http.StatusBadRequest, status, "per_hour has a ceiling")
		status, _ = h.enrolMissedCall(map[string]interface{}{"automation_id": live, "joined_after": cutoffText, "action": "explode"})
		assert.Equal(t, http.StatusBadRequest, status)
		status, _ = h.enrolMissedCall(map[string]interface{}{"automation_id": live, "action": "pause"})
		assert.Equal(t, http.StatusBadRequest, status, "nothing to pause")
	})

	t.Run("preview, start, second start, and the run to its end", func(t *testing.T) {
		h.newList()
		id, _, _ := h.pausedFlow("once", 6, cutoff)

		status, body := h.enrolMissedCall(map[string]interface{}{"automation_id": id, "joined_after": cutoffText, "preview": true})
		require.Equal(t, http.StatusOK, status, "%v", body)
		assert.Equal(t, true, body["preview"])
		counts := body["counts"].(map[string]interface{})
		assert.EqualValues(t, 6, counts["would_enter"])
		assert.EqualValues(t, 0, counts["already_in_flow"])
		assert.Equal(t, domain.EnrolMissedOrderJoined, body["order_field"], "no deposits field in this workspace, so oldest first")
		assert.Empty(t, body["task_id"], "a preview starts nothing")
		assert.Equal(t, 0, h.count(`SELECT COUNT(*) FROM contact_automations WHERE automation_id = $1`, id))

		status, body = h.enrolMissedCall(map[string]interface{}{"automation_id": id, "joined_after": cutoffText, "per_hour": domain.MaxEnrolMissedPerHour})
		require.Equal(t, http.StatusOK, status, "%v", body)
		taskID, _ := body["task_id"].(string)
		require.NotEmpty(t, taskID)

		status, again := h.enrolMissedCall(map[string]interface{}{"automation_id": id, "joined_after": cutoffText})
		assert.Equal(t, http.StatusConflict, status, "a second start while one is running")
		assert.Equal(t, taskID, again["task_id"], "and it names the run that exists")

		// The task system runs it, at one a second.
		deadline := time.Now().Add(60 * time.Second)
		for time.Now().Before(deadline) && h.taskStatus(taskID) != "completed" {
			h.cron()
		}
		assert.Equal(t, "completed", h.taskStatus(taskID))
		assert.Equal(t, 6, h.journeys(id))
		assert.Equal(t, 6, h.enrolledStat(id), "the enrolled count is the flow's own")
		assert.Equal(t, 6, h.startEvents(id), "each has a timeline event")

		status, body = h.enrolMissedCall(map[string]interface{}{"automation_id": id, "action": "status"})
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, "completed", body["status"])
		assert.EqualValues(t, 6, body["enrolled"])

		// Running it again, from scratch, enrols nobody twice.
		status, body = h.enrolMissedCall(map[string]interface{}{"automation_id": id, "joined_after": cutoffText})
		require.Equal(t, http.StatusOK, status, "%v", body)
		assert.Empty(t, body["task_id"], "nobody is left, so no run is started")
		assert.Equal(t, "nobody to enrol", body["message"])
		assert.Equal(t, 6, h.journeys(id))
	})

	t.Run("pace: 250 an hour is one every 14 seconds", func(t *testing.T) {
		h.newList()
		id, _, _ := h.pausedFlow("once", 5, cutoff)
		status, body := h.enrolMissedCall(map[string]interface{}{"automation_id": id, "joined_after": cutoffText})
		require.Equal(t, http.StatusOK, status, "%v", body)
		assert.EqualValues(t, domain.DefaultEnrolMissedPerHour, body["per_hour"], "the default pace")
		taskID := body["task_id"].(string)

		h.cron()
		assert.Equal(t, 1, h.journeys(id), "the first person at once")
		h.cron()
		h.cron()
		assert.Equal(t, 1, h.journeys(id), "the task system does not run it again before the next person is due")
		var nextRun time.Time
		require.NoError(t, h.suite.DBManager.GetDB().QueryRowContext(h.ctx, `SELECT next_run_after FROM tasks WHERE id = $1::uuid`, taskID).Scan(&nextRun))
		assert.WithinDuration(t, time.Now().UTC().Add(14400*time.Millisecond), nextRun, 4*time.Second)

		// Stop it, so that it does not run on.
		status, _ = h.enrolMissedCall(map[string]interface{}{"automation_id": id, "action": "stop"})
		assert.Equal(t, http.StatusOK, status)
	})

	t.Run("pause, resume and stop", func(t *testing.T) {
		h.newList()
		id, _, _ := h.pausedFlow("once", 80, cutoff)
		status, body := h.enrolMissedCall(map[string]interface{}{"automation_id": id, "joined_after": cutoffText, "per_hour": domain.MaxEnrolMissedPerHour})
		require.Equal(t, http.StatusOK, status, "%v", body)
		taskID := body["task_id"].(string)

		h.cron()
		assert.GreaterOrEqual(t, h.journeys(id), 1)

		status, body = h.enrolMissedCall(map[string]interface{}{"automation_id": id, "action": "pause"})
		require.Equal(t, http.StatusOK, status, "%v", body)
		assert.Equal(t, domain.EnrolMissedControlPause, body["control"])
		h.cron() // acts on the pause
		frozen := h.journeys(id)
		time.Sleep(2 * time.Second)
		h.cron()
		time.Sleep(2 * time.Second)
		h.cron()
		assert.Equal(t, frozen, h.journeys(id), "a paused run enrols nobody")
		assert.NotEqual(t, "completed", h.taskStatus(taskID))

		status, body = h.enrolMissedCall(map[string]interface{}{"automation_id": id, "action": "resume"})
		require.Equal(t, http.StatusOK, status, "%v", body)
		time.Sleep(2 * time.Second)
		h.cron()
		assert.Greater(t, h.journeys(id), frozen, "resumed")

		status, _ = h.enrolMissedCall(map[string]interface{}{"automation_id": id, "action": "stop"})
		require.Equal(t, http.StatusOK, status)
		h.cron()
		assert.Equal(t, "completed", h.taskStatus(taskID), "stopped")
		stopped := h.journeys(id)
		time.Sleep(2 * time.Second)
		h.cron()
		assert.Equal(t, stopped, h.journeys(id))

		status, _ = h.enrolMissedCall(map[string]interface{}{"automation_id": id, "action": "pause"})
		assert.Equal(t, http.StatusBadRequest, status, "no run in progress any more")
	})

	t.Run("a run survives a restart: the state is in the task", func(t *testing.T) {
		h.newList()
		id, _, _ := h.pausedFlow("once", 4, cutoff)
		status, body := h.enrolMissedCall(map[string]interface{}{"automation_id": id, "joined_after": cutoffText, "per_hour": domain.MaxEnrolMissedPerHour})
		require.Equal(t, http.StatusOK, status, "%v", body)
		taskID := body["task_id"].(string)
		h.cron()

		var raw []byte
		require.NoError(t, h.suite.DBManager.GetDB().QueryRowContext(h.ctx, `SELECT state FROM tasks WHERE id = $1::uuid`, taskID).Scan(&raw))
		var state domain.TaskState
		require.NoError(t, json.Unmarshal(raw, &state))
		require.NotNil(t, state.EnrolMissed)
		assert.Equal(t, id, state.EnrolMissed.AutomationID)
		assert.Equal(t, h.listID, state.EnrolMissed.ListID)
		assert.True(t, state.EnrolMissed.JoinedAfter.Equal(cutoff))
		assert.Equal(t, domain.MaxEnrolMissedPerHour, state.EnrolMissed.PerHour)
		assert.GreaterOrEqual(t, state.EnrolMissed.Enrolled, int64(1))
	})

	t.Run("the call is audited with the numbers and no address", func(t *testing.T) {
		h.newList()
		id, _, emails := h.pausedFlow("once", 3, cutoff)
		status, _ := h.enrolMissedCall(map[string]interface{}{"automation_id": id, "joined_after": cutoffText, "preview": true})
		require.Equal(t, http.StatusOK, status)

		page := listAuditLogs(t, h.suite.APIClient, map[string]string{"workspace_id": h.workspaceID, "actions": "automations.enrolMissed"})
		var row *domain.AuditLog
		for _, candidate := range page.Logs {
			if candidate.TargetID == id {
				row = candidate
				break
			}
		}
		require.NotNil(t, row, "an audit row for the call")
		assert.EqualValues(t, 3, row.Metadata["would_enter"])
		assert.EqualValues(t, 0, row.Metadata["already_in_flow"])
		assert.Equal(t, true, row.Metadata["preview"])
		assert.Equal(t, cutoffText, row.Metadata["joined_after"])
		raw, err := json.Marshal(row)
		require.NoError(t, err)
		for _, email := range emails {
			assert.NotContains(t, string(raw), email)
		}
	})
}
