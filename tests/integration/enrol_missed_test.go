package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lithammer/shortuuid/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/tests/testutil"
)

// enrolMissedHarness is a workspace with a list and the means to build a flow on it, put
// people on the list at chosen moments, and read back what the flow did with them.
type enrolMissedHarness struct {
	t           *testing.T
	suite       *testutil.IntegrationTestSuite
	workspaceID string
	listID      string
	templateID  string
	db          *sql.DB
	repo        domain.EnrolMissedRepository
	ctx         context.Context
}

func newEnrolMissedHarness(t *testing.T) *enrolMissedHarness {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	t.Cleanup(testutil.CleanupTestEnvironment)

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface {
		return app.NewApp(cfg)
	})
	t.Cleanup(suite.Cleanup)

	factory := suite.DataFactory
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	user, err := factory.CreateUser()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	require.NoError(t, suite.APIClient.Login(user.Email, "password"))
	suite.APIClient.SetWorkspaceID(workspace.ID)

	list, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	template, err := factory.CreateTemplate(workspace.ID)
	require.NoError(t, err)
	db, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	return &enrolMissedHarness{
		t:           t,
		suite:       suite,
		workspaceID: workspace.ID,
		listID:      list.ID,
		templateID:  template.ID,
		db:          db,
		repo: repository.NewEnrolMissedRepositoryWithDB(db,
			service.NewAutomationTriggerGenerator(service.NewQueryBuilder())),
		ctx: context.Background(),
	}
}

func (h *enrolMissedHarness) readBody(resp *http.Response) string {
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(h.t, err)
	return string(body)
}

// newFlow creates a draft flow on the harness list whose trigger is list.subscribed.
func (h *enrolMissedHarness) newFlow(frequency string, conditions map[string]interface{}) (id, rootNodeID string) {
	id = shortuuid.New()
	rootNodeID = shortuuid.New()
	emailNodeID := shortuuid.New()
	trigger := map[string]interface{}{
		"event_kind": "list.subscribed",
		"list_id":    h.listID,
		"frequency":  frequency,
	}
	if conditions != nil {
		trigger["conditions"] = conditions
	}
	resp, err := h.suite.APIClient.CreateAutomation(map[string]interface{}{
		"workspace_id": h.workspaceID,
		"automation": map[string]interface{}{
			"id":           id,
			"workspace_id": h.workspaceID,
			"name":         "flow " + id,
			"status":       "draft",
			"list_id":      h.listID,
			"trigger":      trigger,
			"root_node_id": rootNodeID,
			"nodes": []map[string]interface{}{
				{
					"id": rootNodeID, "automation_id": id, "type": "trigger",
					"config": map[string]interface{}{}, "next_node_id": emailNodeID,
					"position": map[string]interface{}{"x": 0, "y": 0},
				},
				{
					"id": emailNodeID, "automation_id": id, "type": "email",
					"config":   map[string]interface{}{"template_id": h.templateID},
					"position": map[string]interface{}{"x": 0, "y": 100},
				},
			},
			"stats": map[string]interface{}{"enrolled": 0, "completed": 0, "exited": 0, "failed": 0},
		},
	})
	require.NoError(h.t, err)
	require.Equalf(h.t, http.StatusCreated, resp.StatusCode, "create: %s", h.readBody(resp))
	return id, rootNodeID
}

func (h *enrolMissedHarness) activate(id string) {
	resp, err := h.suite.APIClient.ActivateAutomation(map[string]interface{}{"workspace_id": h.workspaceID, "automation_id": id})
	require.NoError(h.t, err)
	require.Equalf(h.t, http.StatusOK, resp.StatusCode, "activate: %s", h.readBody(resp))
}

func (h *enrolMissedHarness) pause(id string) {
	resp, err := h.suite.APIClient.PauseAutomation(map[string]interface{}{"workspace_id": h.workspaceID, "automation_id": id})
	require.NoError(h.t, err)
	require.Equalf(h.t, http.StatusOK, resp.StatusCode, "pause: %s", h.readBody(resp))
}

// liveFlow is a flow that was activated, paused and activated again, the way the six flows
// were: live now, with the trigger installed, and a pause in its past.
func (h *enrolMissedHarness) spec(id, rootNodeID, frequency string, joinedAfter time.Time) domain.EnrolMissedSpec {
	return domain.EnrolMissedSpec{
		AutomationID: id,
		RootNodeID:   rootNodeID,
		Frequency:    frequency,
		ListID:       h.listID,
		JoinedAfter:  joinedAfter,
		OrderField:   domain.EnrolMissedOrderJoined,
	}
}

// member puts a contact on the list with the given status and join time, without going
// through the API, so the join moment is the one the test names.
func (h *enrolMissedHarness) member(email, status string, joinedAt time.Time, contactCols map[string]interface{}) {
	cols := []string{"email", "created_at", "updated_at"}
	args := []interface{}{email, joinedAt, joinedAt}
	for col, val := range contactCols {
		cols = append(cols, col)
		args = append(args, val)
	}
	placeholders := make([]string, len(args))
	for i := range args {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	_, err := h.db.ExecContext(h.ctx, fmt.Sprintf(
		`INSERT INTO contacts (%s) VALUES (%s) ON CONFLICT (email) DO NOTHING`,
		strings.Join(cols, ", "), strings.Join(placeholders, ", ")), args...)
	require.NoError(h.t, err)
	_, err = h.db.ExecContext(h.ctx,
		`INSERT INTO contact_lists (email, list_id, status, created_at, updated_at) VALUES ($1, $2, $3, $4, $4)`,
		email, h.listID, status, joinedAt)
	require.NoError(h.t, err)
}

func (h *enrolMissedHarness) count(query string, args ...interface{}) int {
	var n int
	require.NoError(h.t, h.db.QueryRowContext(h.ctx, query, args...).Scan(&n))
	return n
}

func (h *enrolMissedHarness) journeys(id string) int {
	return h.count(`SELECT COUNT(*) FROM contact_automations WHERE automation_id = $1`, id)
}

func (h *enrolMissedHarness) enrolledStat(id string) int {
	return h.count(`SELECT COALESCE((stats->>'enrolled')::int, 0) FROM automations WHERE id = $1`, id)
}

func (h *enrolMissedHarness) startEvents(id string) int {
	return h.count(`SELECT COUNT(*) FROM contact_timeline WHERE kind = 'automation.start' AND entity_id = $1`, id)
}

func (h *enrolMissedHarness) inFlow(id, email string) bool {
	return h.count(`SELECT COUNT(*) FROM contact_automations WHERE automation_id = $1 AND contact_email = $2`, id, email) > 0
}

func uniqueEmail(tag string) string {
	return fmt.Sprintf("%s-%s@example.com", tag, strings.ToLower(shortuuid.New()))
}

// TestEnrolMissedSelection runs the "who" rules against real PostgreSQL: the counts, the order
// the people come in, and the enrolment itself through automation_enroll_contact.
func TestEnrolMissedSelection(t *testing.T) {
	h := newEnrolMissedHarness(t)

	cutoff := time.Now().UTC().Add(-48 * time.Hour)
	during := cutoff.Add(24 * time.Hour)
	before := cutoff.Add(-24 * time.Hour)

	countryAU := map[string]interface{}{
		"kind": "leaf",
		"leaf": map[string]interface{}{
			"source": "contacts",
			"contact": map[string]interface{}{"filters": []map[string]interface{}{{
				"field_name": "country", "field_type": "string", "operator": "equals", "string_values": []string{"AU"},
			}}},
		},
	}

	// A flow that was live, was paused, and is live again: its trigger is gone for the
	// time in between, and that is when the members below joined.
	id, root := h.newFlow("once", countryAU)
	h.activate(id)
	h.pause(id)

	joinedDuring := uniqueEmail("during")
	joinedBefore := uniqueEmail("before")
	inFlowJourney := uniqueEmail("journey")
	inFlowLogOnly := uniqueEmail("logonly")
	suppressed := uniqueEmail("suppressed")
	selfExcluded := uniqueEmail("selfexcl")
	disabled := uniqueEmail("disabled")
	wrongCountry := uniqueEmail("country")
	unsubscribed := uniqueEmail("unsub")
	emptyFlags := uniqueEmail("emptyflags")
	au := map[string]interface{}{"country": "AU"}
	withFlag := func(col, val string) map[string]interface{} {
		return map[string]interface{}{"country": "AU", col: val}
	}

	h.member(joinedDuring, "active", during, au)
	h.member(joinedBefore, "active", before, au)
	h.member(inFlowJourney, "active", during, au)
	h.member(inFlowLogOnly, "active", during, au)
	h.member(suppressed, "active", during, au)
	h.member(selfExcluded, "active", during, withFlag("custom_string_3", "TRUE"))
	h.member(disabled, "active", during, withFlag("custom_string_5", "True"))
	h.member(wrongCountry, "active", during, map[string]interface{}{"country": "NZ"})
	h.member(unsubscribed, "unsubscribed", during, au)
	h.member(emptyFlags, "active", during, map[string]interface{}{"country": "AU", "custom_string_3": "", "custom_string_5": "false"})

	// Already in the flow, once with a journey row whatever its status, once with only the
	// once-log row.
	_, err := h.db.ExecContext(h.ctx, `INSERT INTO contact_automations (id, automation_id, contact_email, current_node_id, status, entered_at)
		VALUES ($1, $2, $3, $4, 'completed', NOW() - interval '1 day')`, shortuuid.New(), id, inFlowJourney, root)
	require.NoError(t, err)
	_, err = h.db.ExecContext(h.ctx, `INSERT INTO automation_trigger_log (id, automation_id, contact_email, triggered_at)
		VALUES ($1, $2, $3, NOW() - interval '1 day')`, shortuuid.New(), id, inFlowLogOnly)
	require.NoError(t, err)
	_, err = h.db.ExecContext(h.ctx, `INSERT INTO email_suppressions (email, cause, source) VALUES ($1, 'bounced', 'test')`, suppressed)
	require.NoError(t, err)

	h.activate(id)
	spec := h.spec(id, root, "once", cutoff)
	spec.Conditions = treeFromMap(t, countryAU)

	t.Run("counts by reason", func(t *testing.T) {
		counts, err := h.repo.Count(h.ctx, h.workspaceID, spec)
		require.NoError(t, err)
		assert.Equal(t, int64(2), counts.WouldEnter, "joined during the pause, and the one whose flags are empty or false")
		assert.Equal(t, int64(2), counts.AlreadyInFlow, "a journey row of any status, or only a once-log row")
		assert.Equal(t, int64(1), counts.LeftOut.Suppressed)
		assert.Equal(t, int64(1), counts.LeftOut.SelfExcluded, "TRUE matches case-insensitively")
		assert.Equal(t, int64(1), counts.LeftOut.Disabled)
		assert.Equal(t, int64(1), counts.LeftOut.ConditionsNotMet)
	})

	t.Run("preview changes nothing", func(t *testing.T) {
		journeysBefore := h.journeys(id)
		_, err := h.repo.Count(h.ctx, h.workspaceID, spec)
		require.NoError(t, err)
		_, err = h.repo.NextBatch(h.ctx, h.workspaceID, spec, 10)
		require.NoError(t, err)
		assert.Equal(t, journeysBefore, h.journeys(id))
		assert.Equal(t, 0, h.enrolledStat(id))
	})

	t.Run("only the eligible come out, oldest first", func(t *testing.T) {
		emails, err := h.repo.NextBatch(h.ctx, h.workspaceID, spec, 10)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{joinedDuring, emptyFlags}, emails)
	})

	t.Run("a person enters once, with the count, the timeline and the once-log right", func(t *testing.T) {
		entered, err := h.repo.Enrol(h.ctx, h.workspaceID, spec, joinedDuring)
		require.NoError(t, err)
		assert.True(t, entered)
		again, err := h.repo.Enrol(h.ctx, h.workspaceID, spec, joinedDuring)
		require.NoError(t, err)
		assert.False(t, again, "running it again enrols nobody twice")

		assert.Equal(t, 1, h.count(`SELECT COUNT(*) FROM contact_automations WHERE automation_id = $1 AND contact_email = $2`, id, joinedDuring))
		assert.Equal(t, 1, h.enrolledStat(id))
		assert.Equal(t, 1, h.startEvents(id))
		assert.Equal(t, 1, h.count(`SELECT COUNT(*) FROM automation_trigger_log WHERE automation_id = $1 AND contact_email = $2`, id, joinedDuring))
	})

	t.Run("none of the left-out can be enrolled even when asked by name", func(t *testing.T) {
		for _, email := range []string{joinedBefore, inFlowJourney, inFlowLogOnly, suppressed, selfExcluded, disabled, wrongCountry, unsubscribed} {
			entered, err := h.repo.Enrol(h.ctx, h.workspaceID, spec, email)
			require.NoError(t, err)
			assert.False(t, entered)
		}
		assert.Equal(t, 2, h.journeys(id), "the one entered above and the journey row of the person who was already in")
		assert.False(t, h.inFlow(id, selfExcluded))
		assert.False(t, h.inFlow(id, disabled))
		assert.False(t, h.inFlow(id, suppressed))
	})
}

// TestEnrolMissedEveryTimeAndRaces covers frequency every_time, where the function itself does
// not dedupe, and two enrolments of the same person at once.
func TestEnrolMissedEveryTimeAndRaces(t *testing.T) {
	h := newEnrolMissedHarness(t)
	cutoff := time.Now().UTC().Add(-48 * time.Hour)
	during := cutoff.Add(24 * time.Hour)

	for _, frequency := range []string{"once", "every_time"} {
		t.Run(frequency+" never twice, even at once", func(t *testing.T) {
			id, root := h.newFlow(frequency, nil)
			h.activate(id)
			h.pause(id)
			email := uniqueEmail("race")
			h.member(email, "active", during, nil)
			h.activate(id)
			spec := h.spec(id, root, frequency, cutoff)

			const workers = 8
			var wg sync.WaitGroup
			results := make([]bool, workers)
			errs := make([]error, workers)
			for i := 0; i < workers; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					results[i], errs[i] = h.repo.Enrol(h.ctx, h.workspaceID, spec, email)
				}(i)
			}
			wg.Wait()

			entered := 0
			for i := range results {
				require.NoError(t, errs[i])
				if results[i] {
					entered++
				}
			}
			assert.Equal(t, 1, entered, "exactly one of the concurrent enrolments enters the person")
			assert.Equal(t, 1, h.journeys(id))
			assert.Equal(t, 1, h.enrolledStat(id))
			assert.Equal(t, 1, h.startEvents(id))
		})
	}

	t.Run("every_time: someone already in the flow is not entered again", func(t *testing.T) {
		h.newList()
		id, root := h.newFlow("every_time", nil)
		h.activate(id)
		email := uniqueEmail("joinedlive")
		// Joins by the live trigger: the trigger enrols them.
		h.member(email, "active", during, nil)
		require.Equal(t, 1, h.journeys(id), "the live trigger enrolled them")

		spec := h.spec(id, root, "every_time", cutoff)
		counts, err := h.repo.Count(h.ctx, h.workspaceID, spec)
		require.NoError(t, err)
		assert.Equal(t, int64(0), counts.WouldEnter)
		assert.Equal(t, int64(1), counts.AlreadyInFlow)
		entered, err := h.repo.Enrol(h.ctx, h.workspaceID, spec, email)
		require.NoError(t, err)
		assert.False(t, entered)
		assert.Equal(t, 1, h.journeys(id))
	})

	t.Run("a flow that is not live enrols nobody", func(t *testing.T) {
		id, root := h.newFlow("once", nil)
		h.activate(id)
		h.pause(id)
		email := uniqueEmail("notlive")
		h.member(email, "active", during, nil)
		spec := h.spec(id, root, "once", cutoff)
		entered, err := h.repo.Enrol(h.ctx, h.workspaceID, spec, email)
		require.NoError(t, err)
		assert.False(t, entered, "automation_enroll_contact refuses while the flow is paused")
		assert.Equal(t, 0, h.journeys(id))
		assert.Equal(t, 0, h.count(`SELECT COUNT(*) FROM automation_trigger_log WHERE automation_id = $1`, id), "no once-log row left behind")
	})
}

// TestEnrolMissedOrder puts the richest players first when the workspace has a deposits field.
func TestEnrolMissedOrder(t *testing.T) {
	h := newEnrolMissedHarness(t)
	cutoff := time.Now().UTC().Add(-48 * time.Hour)
	id, root := h.newFlow("once", nil)
	h.activate(id)
	h.pause(id)

	oldest := uniqueEmail("oldest")
	rich := uniqueEmail("rich")
	richer := uniqueEmail("richer")
	h.member(oldest, "active", cutoff.Add(1*time.Hour), nil)
	h.member(rich, "active", cutoff.Add(2*time.Hour), map[string]interface{}{"custom_number_2": 500})
	h.member(richer, "active", cutoff.Add(3*time.Hour), map[string]interface{}{"custom_number_2": 9000})
	h.activate(id)

	spec := h.spec(id, root, "once", cutoff)
	emails, err := h.repo.NextBatch(h.ctx, h.workspaceID, spec, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{oldest, rich, richer}, emails, "no deposits field: oldest member first")

	spec.OrderField = "custom_number_2"
	emails, err = h.repo.NextBatch(h.ctx, h.workspaceID, spec, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{richer, rich, oldest}, emails, "highest first, those without a value last")

	spec.OrderField = "custom_string_1; DROP TABLE contacts"
	_, err = h.repo.NextBatch(h.ctx, h.workspaceID, spec, 10)
	assert.Error(t, err, "only a numeric custom field may name the column")
}

func treeFromMap(t *testing.T, m map[string]interface{}) *domain.TreeNode {
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	var tree domain.TreeNode
	require.NoError(t, json.Unmarshal(raw, &tree))
	return &tree
}

// newList moves the harness onto a fresh list, so a test that counts is not counting the
// members an earlier test left behind.
func (h *enrolMissedHarness) newList() {
	list, err := h.suite.DataFactory.CreateList(h.workspaceID)
	require.NoError(h.t, err)
	h.listID = list.ID
}
