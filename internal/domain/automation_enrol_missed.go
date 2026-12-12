package domain

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// EnrolMissedTaskType is the task-system type of a run that enrols the people who joined a
// paused automation's list while its trigger was dropped.
const EnrolMissedTaskType = "enrol_missed"

const (
	// DefaultEnrolMissedPerHour is the pace of a run that names none.
	DefaultEnrolMissedPerHour = 250
	// MaxEnrolMissedPerHour caps the pace: one a second is already faster than anything the
	// flow behind it can send.
	MaxEnrolMissedPerHour = 3600
)

// Actions of automations.enrolMissed. "start" is the default and also what preview uses.
const (
	EnrolMissedActionStart  = "start"
	EnrolMissedActionPause  = "pause"
	EnrolMissedActionResume = "resume"
	EnrolMissedActionStop   = "stop"
	EnrolMissedActionStatus = "status"
)

// Controls stored in the run's state, read by the processor before every enrolment.
const (
	EnrolMissedControlRun   = ""
	EnrolMissedControlPause = "pause"
	EnrolMissedControlStop  = "stop"
)

// Reasons a member of the list is left out, in the order they are attributed.
const (
	EnrolMissedReasonSuppressed       = "suppressed"
	EnrolMissedReasonSelfExcluded     = "self_excluded"
	EnrolMissedReasonDisabled         = "disabled"
	EnrolMissedReasonConditionsNotMet = "conditions_not_met"
)

// EnrolMissedSelfExcludedField and EnrolMissedDisabledField are the contact fields that mark a
// player as self-excluded or as having a disabled account. Same two fields, same match (a
// case-insensitive 'true'; empty or missing does not match) as the queued-email cancellation
// run before a release.
const (
	EnrolMissedSelfExcludedField = "custom_string_3"
	EnrolMissedDisabledField     = "custom_string_5"
)

// EnrolMissedOrderJoined is the order of a run when the workspace has no lifetime-deposits field:
// oldest member of the list first.
const EnrolMissedOrderJoined = "joined_at"

var enrolMissedNumberField = regexp.MustCompile(`^custom_number_([0-9]+)$`)

// ValidEnrolMissedOrderField reports whether field may be interpolated as the contact column a
// run orders by: a numeric custom field that exists.
func ValidEnrolMissedOrderField(field string) bool {
	m := enrolMissedNumberField.FindStringSubmatch(field)
	if m == nil {
		return false
	}
	n, err := strconv.Atoi(m[1])
	return err == nil && n >= 1 && n <= 15
}

// FindLifetimeDepositsField looks for the numeric custom field the workspace labels as the
// lifetime (or total) deposits of a player, and returns "" when there is none. The labels are
// the workspace's own (workspaces.setCustomFieldLabels), so the field is found by its label.
func FindLifetimeDepositsField(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for key := range labels {
		if ValidEnrolMissedOrderField(key) {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, _ := strconv.Atoi(strings.TrimPrefix(keys[i], "custom_number_"))
		b, _ := strconv.Atoi(strings.TrimPrefix(keys[j], "custom_number_"))
		return a < b
	})
	for _, key := range keys {
		label := strings.ToLower(labels[key])
		if !strings.Contains(label, "deposit") {
			continue
		}
		if strings.Contains(label, "lifetime") || strings.Contains(label, "total") || strings.Contains(label, "ltv") {
			return key
		}
	}
	return ""
}

// EnrolMissedRequest is the body of automations.enrolMissed.
type EnrolMissedRequest struct {
	WorkspaceID  string `json:"workspace_id"`
	AutomationID string `json:"automation_id"`
	// Action is start (the default), pause, resume, stop or status. Preview only applies to start.
	Action string `json:"action,omitempty"`
	// JoinedAfter: only members who joined the list after this moment. Required to start or preview.
	JoinedAfter *time.Time `json:"joined_after,omitempty"`
	// PerHour is how many people the run enrols an hour. Zero means DefaultEnrolMissedPerHour.
	PerHour int `json:"per_hour,omitempty"`
	// Preview counts and changes nothing.
	Preview bool `json:"preview,omitempty"`
}

// Validate validates the request and fills in the defaults.
func (r *EnrolMissedRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if r.AutomationID == "" {
		return fmt.Errorf("automation_id is required")
	}
	switch r.Action {
	case "":
		r.Action = EnrolMissedActionStart
	case EnrolMissedActionStart, EnrolMissedActionPause, EnrolMissedActionResume, EnrolMissedActionStop, EnrolMissedActionStatus:
	default:
		return fmt.Errorf("action must be one of start, pause, resume, stop, status")
	}
	if r.Action != EnrolMissedActionStart {
		return nil
	}
	if r.JoinedAfter == nil || r.JoinedAfter.IsZero() {
		return fmt.Errorf("joined_after is required")
	}
	if r.PerHour < 0 || r.PerHour > MaxEnrolMissedPerHour {
		return fmt.Errorf("per_hour must be between 1 and %d", MaxEnrolMissedPerHour)
	}
	if r.PerHour == 0 {
		r.PerHour = DefaultEnrolMissedPerHour
	}
	return nil
}

// EnrolMissedLeftOut counts the members who are left out, by the first reason that applies.
type EnrolMissedLeftOut struct {
	Suppressed       int64 `json:"suppressed"`
	SelfExcluded     int64 `json:"self_excluded"`
	Disabled         int64 `json:"disabled"`
	ConditionsNotMet int64 `json:"conditions_not_met"`
}

// Total is everyone left out, whatever the reason.
func (l EnrolMissedLeftOut) Total() int64 {
	return l.Suppressed + l.SelfExcluded + l.Disabled + l.ConditionsNotMet
}

// EnrolMissedCounts is what a run would do, or has left to do. Numbers only: no address.
type EnrolMissedCounts struct {
	WouldEnter    int64              `json:"would_enter"`
	AlreadyInFlow int64              `json:"already_in_flow"`
	LeftOut       EnrolMissedLeftOut `json:"left_out"`
}

// EnrolMissedState is the resumable state of a run, kept in the task it runs as.
type EnrolMissedState struct {
	AutomationID string    `json:"automation_id"`
	ListID       string    `json:"list_id"`
	JoinedAfter  time.Time `json:"joined_after"`
	PerHour      int       `json:"per_hour"`
	// OrderField is the contact column members are ordered by, highest first, or
	// EnrolMissedOrderJoined for oldest member first.
	OrderField string `json:"order_field"`
	// Control is the last request from the console: "", pause or stop. The processor reads it
	// from the stored task before every enrolment.
	Control  string `json:"control,omitempty"`
	Enrolled int64  `json:"enrolled"`
	// Refused counts the people the enrol function declined after they were picked: they
	// entered the flow by another route in the meantime, or the flow stopped being live.
	Refused int64 `json:"refused"`
	// WouldEnterAtStart is the preview number at the moment the run was started.
	WouldEnterAtStart int64 `json:"would_enter_at_start"`
	// NextDueAt is when the next person is due. Pacing credit accrues from it, so a late
	// scheduler tick is made up for on the next.
	NextDueAt *time.Time `json:"next_due_at,omitempty"`
}

// EnrolMissedResult is the answer of automations.enrolMissed.
type EnrolMissedResult struct {
	Preview bool   `json:"preview"`
	TaskID  string `json:"task_id,omitempty"`
	// Status is the task's status: pending, running, paused, completed, failed.
	Status string `json:"status,omitempty"`
	// Control is the last pause or stop request.
	Control string `json:"control,omitempty"`
	// OrderField is the contact column members are ordered by, or "joined_at".
	OrderField string             `json:"order_field,omitempty"`
	PerHour    int                `json:"per_hour,omitempty"`
	Counts     *EnrolMissedCounts `json:"counts,omitempty"`
	Enrolled   int64              `json:"enrolled,omitempty"`
	Refused    int64              `json:"refused,omitempty"`
	Message    string             `json:"message,omitempty"`
}

// EnrolMissedSpec is what the repository needs to find the people of a run.
type EnrolMissedSpec struct {
	AutomationID string
	RootNodeID   string
	Frequency    string
	ListID       string
	JoinedAfter  time.Time
	// Conditions are the trigger's own conditions, evaluated now against the contact.
	Conditions *TreeNode
	// OrderField is a numeric custom field (highest first) or EnrolMissedOrderJoined.
	OrderField string
}

// EnrolMissedRepository selects and enrols the people of a run.
type EnrolMissedRepository interface {
	// Count answers what a run would do, changing nothing.
	Count(ctx context.Context, workspaceID string, spec EnrolMissedSpec) (*EnrolMissedCounts, error)
	// NextBatch returns up to limit addresses that are due to enter, in the run's order.
	NextBatch(ctx context.Context, workspaceID string, spec EnrolMissedSpec, limit int) ([]string, error)
	// Enrol enrols one address through automation_enroll_contact, after checking every rule
	// again under a lock, and reports whether the person entered the flow.
	Enrol(ctx context.Context, workspaceID string, spec EnrolMissedSpec, email string) (bool, error)
}

// EnrolMissedRefusedError refuses a run the automation cannot have: it is not live, or its
// trigger is not one that a list join fires. A 400, like a trigger that cannot be installed.
type EnrolMissedRefusedError struct {
	Message string
}

// Error implements the error interface.
func (e *EnrolMissedRefusedError) Error() string { return e.Message }

// EnrolMissedRunningError answers a start while a run of the same automation is not finished.
// A 409: the run that exists is the answer.
type EnrolMissedRunningError struct {
	TaskID string
}

// Error implements the error interface.
func (e *EnrolMissedRunningError) Error() string {
	return fmt.Sprintf("a run for this automation is already in progress (task %s)", e.TaskID)
}

// EnrolMissedRunRepository keeps the runs, which are tasks of type EnrolMissedTaskType. It is
// the part of the task table the generic TaskRepository cannot do: finding a run by its
// automation, starting one only if none is active, and writing a control request without
// overwriting the state a running execution holds.
type EnrolMissedRunRepository interface {
	// Start stores a new run, unless a run of the same automation is pending, running or
	// paused: then nothing is stored and that run is returned. Two starts at once cannot both win.
	Start(ctx context.Context, workspaceID string, task *Task) (existing *Task, err error)
	// Latest returns the run of the automation that is not finished or, failing that, the most
	// recent one, or nil when the automation never had one.
	Latest(ctx context.Context, workspaceID, automationID string) (*Task, error)
	// SetControl records a pause, resume (EnrolMissedControlRun) or stop request in the stored
	// state of the run and, when no execution holds it, makes it due now so the request is acted
	// on at once. It reports false when the run does not exist or is finished.
	SetControl(ctx context.Context, workspaceID, taskID, control string) (bool, error)
}
