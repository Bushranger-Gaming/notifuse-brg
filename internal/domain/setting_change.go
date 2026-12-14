package domain

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// The record of changes (docs/setting-changes.md, issue #126): the database writes one row for every change of the tables that decide what is
// sent or checked. This file holds what the server knows about it: who makes a change, how the list of rows is asked for, and what a row is.

// ChangeKind says what made a change.
type ChangeKind string

const (
	// ChangeKindUser is a person signed in to the console.
	ChangeKindUser ChangeKind = "user"
	// ChangeKindKey is an API key.
	ChangeKindKey ChangeKind = "key"
	// ChangeKindEngine is a part of the server that changes a setting on its own: the judging of a day, the 5% stop, a broadcast's progress.
	ChangeKindEngine ChangeKind = "engine"
	// ChangeKindMigration is a database migration.
	ChangeKindMigration ChangeKind = "migration"
	// ChangeKindDirect is a change nobody named: somebody in psql, or a version that does not know the record. The database writes it with
	// the name of the database user.
	ChangeKindDirect ChangeKind = "direct"
)

// The parts of the server that change a setting without a person or a key behind the request. Each is a name in the record, so a reader can
// tell the 5% stop from the judging of a day.
const (
	ChangePartWarmupJudging     = "warmup_judging"
	ChangePartBounceStop        = "bounce_stop"
	ChangePartSenderDomain      = "sender_domain"
	ChangePartNightPause        = "night_pause"
	ChangePartAutomation        = "automation"
	ChangePartBroadcast         = "broadcast"
	ChangePartWorkspace         = "workspace"
	ChangePartIntegrationSwitch = "integration_switch"
	ChangePartSlowdown          = "destination_slowdown"
	ChangePartMarketingPause    = "marketing_pause"
	ChangePartDecisionShadow    = "decision_shadow"
	ChangePartDefaultThrottle   = "default_throttle"
	ChangePartSESSettings       = "ses_settings"
	ChangePartSecretRotation    = "secret_key_rotation"
	ChangePartDemo              = "demo"
	// ChangePartFlowRestore is the server putting a live flow back, or pausing it, after the change of an owner could not be finished.
	ChangePartFlowRestore = "flow_restore"
)

// ChangeWho says who makes the writes of one request. The server's own middleware puts the route and the request id in at the start of a
// request, the authentication adds the user or the key, and a route that has a reason for its change adds it.
type ChangeWho struct {
	// ID is the id of the user or the key, empty for the engine.
	ID string
	// Name is the email of the user or the key, empty when the request has not loaded it.
	Name      string
	Kind      ChangeKind
	Route     string
	RequestID string
	Reason    string
}

type changeWhoContextKey struct{}

// WithChangeWho returns a context that carries who. It replaces the one it was handed.
func WithChangeWho(ctx context.Context, who ChangeWho) context.Context {
	return context.WithValue(ctx, changeWhoContextKey{}, who)
}

// ChangeWhoFromContext returns who the context carries, and whether it carries one.
func ChangeWhoFromContext(ctx context.Context) (ChangeWho, bool) {
	who, ok := ctx.Value(changeWhoContextKey{}).(ChangeWho)
	return who, ok
}

// WithChangeActor adds the user or the key a request is made by, to what the context already says of it (the route and the request id).
// userType is the type claim of the token: "api_key" for a key, anything else is a person.
func WithChangeActor(ctx context.Context, userID, userType string) context.Context {
	who, _ := ChangeWhoFromContext(ctx)
	who.ID = userID
	who.Kind = ChangeKindUser
	if userType == string(UserTypeAPIKey) {
		who.Kind = ChangeKindKey
	}
	return WithChangeWho(ctx, who)
}

// WithChangeActorName adds the email of the user or the key to the actor the context carries. It does nothing when the request has no actor.
func WithChangeActorName(ctx context.Context, name string) context.Context {
	who, ok := ChangeWhoFromContext(ctx)
	if !ok || who.ID == "" || who.Name == name {
		return ctx
	}
	who.Name = name
	return WithChangeWho(ctx, who)
}

// WithChangeReason adds the reason a route was given for its change.
func WithChangeReason(ctx context.Context, reason string) context.Context {
	who, _ := ChangeWhoFromContext(ctx)
	who.Reason = strings.TrimSpace(reason)
	return WithChangeWho(ctx, who)
}

var changeRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

// ValidChangeRequestID reports whether a request id sent by a client may be kept as it is: at most 64 plain characters.
func ValidChangeRequestID(id string) bool {
	return changeRequestIDPattern.MatchString(id)
}

// SettingChange is one row of the record.
type SettingChange struct {
	// Source is the database the row is kept in: "system" or "workspace". An id is unique inside its source.
	Source      string          `json:"source"`
	ID          int64           `json:"id"`
	At          time.Time       `json:"at"`
	WorkspaceID string          `json:"workspace_id"`
	What        string          `json:"what"`
	Which       string          `json:"which"`
	Operation   string          `json:"operation"`
	Changes     json.RawMessage `json:"changes"`
	FieldsTotal int             `json:"fields_total"`
	Who         string          `json:"who"`
	WhoName     string          `json:"who_name"`
	WhoKind     string          `json:"who_kind"`
	Route       string          `json:"route"`
	RequestID   string          `json:"request_id"`
	Reason      string          `json:"reason"`
}

const (
	SettingChangeSourceSystem    = "system"
	SettingChangeSourceWorkspace = "workspace"

	// SettingChangeDefaultLimit and SettingChangeMaxLimit bound a page of the list.
	SettingChangeDefaultLimit = 50
	SettingChangeMaxLimit     = 200
)

// SettingChangeSystemWhats and SettingChangeWorkspaceWhats are the tables the record watches, by database. A caller sees a row only of a table
// whose settings it could see in the console.
var (
	SettingChangeSystemWhats    = []string{"workspaces"}
	SettingChangeWorkspaceWhats = []string{"sender_domains", "night_pauses", "automations", "broadcasts"}
)

// ListSettingChangesRequest asks for a page of the record of one workspace, newest first.
type ListSettingChangesRequest struct {
	WorkspaceID string
	// What, Which and Who narrow the list: a table, one row of it, a user or key id or an email.
	What  string
	Which string
	Who   string
	// From and To bound the time of a change: From is included, To is not.
	From   *time.Time
	To     *time.Time
	Cursor string
	Limit  int
}

// Validate checks the request and sets the default limit.
func (r *ListSettingChangesRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if r.Limit == 0 {
		r.Limit = SettingChangeDefaultLimit
	}
	if r.Limit < 0 || r.Limit > SettingChangeMaxLimit {
		return fmt.Errorf("limit must be between 1 and %d", SettingChangeMaxLimit)
	}
	if r.What != "" && !isWatchedTable(r.What) {
		return fmt.Errorf("what must be one of %s", strings.Join(append(append([]string{}, SettingChangeSystemWhats...), SettingChangeWorkspaceWhats...), ", "))
	}
	if r.From != nil && r.To != nil && !r.From.Before(*r.To) {
		return fmt.Errorf("from must be before to")
	}
	if r.Cursor != "" {
		if _, err := DecodeSettingChangeCursor(r.Cursor); err != nil {
			return err
		}
	}
	return nil
}

func isWatchedTable(name string) bool {
	for _, list := range [][]string{SettingChangeSystemWhats, SettingChangeWorkspaceWhats} {
		for _, w := range list {
			if w == name {
				return true
			}
		}
	}
	return false
}

// SettingChangeCursor is where a page ended: the last row it returned. Rows are ordered by time, then by source, then by id, all newest
// first, so a page is told by that triple alone and two databases make one list.
type SettingChangeCursor struct {
	At     time.Time `json:"at"`
	Source string    `json:"source"`
	ID     int64     `json:"id"`
}

// Encode returns the cursor as the opaque word a client sends back.
func (c SettingChangeCursor) Encode() string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeSettingChangeCursor reads a cursor a client sent back.
func DecodeSettingChangeCursor(word string) (SettingChangeCursor, error) {
	var c SettingChangeCursor
	raw, err := base64.RawURLEncoding.DecodeString(word)
	if err != nil || json.Unmarshal(raw, &c) != nil || c.At.IsZero() ||
		(c.Source != SettingChangeSourceSystem && c.Source != SettingChangeSourceWorkspace) {
		return c, fmt.Errorf("cursor is not one this list gave")
	}
	return c, nil
}

// SettingChangePage is one page of the list. NextCursor is empty on the last page.
type SettingChangePage struct {
	Changes    []SettingChange `json:"changes"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

// SettingChangeRefusal is what a refused save says of itself: the database refused a change of a watched table because it could not write the row
// that says who made it, and rolled the change back. The trigger cannot count that inside the transaction it rolls back, so the server counts it,
// from this, in a statement of its own after the rollback. Ids only: no name and no address.
type SettingChangeRefusal struct {
	Table       string `json:"table"`
	WorkspaceID string `json:"workspace"`
	SQLState    string `json:"sqlstate"`
	WhoKind     string `json:"who_kind"`
	Who         string `json:"who"`
	Which       string `json:"which"`
}

// SettingChangeRefusalCounter counts a refused save in the database whose table refused it (setting_change_failures, in the row of its own that the
// keeper reads and tells on change).
type SettingChangeRefusalCounter interface {
	CountRefusal(ctx context.Context, refusal SettingChangeRefusal) error
}

// SettingChangeRefusedPrefix is what the name of a table is given in setting_change_failures, in the row that counts the saves that were
// refused: "refused:broadcasts". The row of the table itself counts the changes that went through without their record.
const SettingChangeRefusedPrefix = "refused:"

// SettingChangeFailure is how many changes the record of one database could not write for one table, as setting_change_failures counts them.
// When Refused is true it is how many saves of the table were refused instead: nothing went through.
type SettingChangeFailure struct {
	Source       string
	WorkspaceID  string
	Table        string
	Refused      bool
	Failures     int64
	LastFailedAt time.Time
	LastSQLState string
	// LastWhoKind, LastWho and LastWhich say whose change failed last: the kind of who, the id of the user or key (the part of the engine, or
	// the database role of a direct change), and which row of the table. Ids only: no name and no address is kept here.
	LastWhoKind string
	LastWho     string
	LastWhich   string
}

// SettingChangeUnreadable is a database whose count of failures the keeper could not read, with why. The keeper tells it once, when the set of
// such databases changes, so one broken workspace does not hide the counts of the others.
type SettingChangeUnreadable struct {
	Source      string
	WorkspaceID string
	Reason      string
}

// SettingChangeFailureLook is what one look at the counts of failures found: the counts it could read, and the databases it could not.
type SettingChangeFailureLook struct {
	Failures   []SettingChangeFailure
	Unreadable []SettingChangeUnreadable
}

// ErrRecordOfChangesCannotWrite says that the record of changes cannot be written now, asked before something is done that cannot be undone.
// Nothing was changed when it is returned.
var ErrRecordOfChangesCannotWrite = errors.New("the record of changes cannot be written")

// RecordOfChangesChecker is what a repository offers that can say whether the record can be written (WorkspaceRepository's does). It is asked
// through this small interface, not through WorkspaceRepository, which a great many tests stand in for.
type RecordOfChangesChecker interface {
	CheckRecordOfChanges(ctx context.Context) error
}

// WorkspaceDeletionIncompleteError says that a workspace was not deleted after the first part of its deletion was tried: its integrations were
// taken out one by one, with the resources they own at their providers, and its tasks were removed. It says only what was really done: the
// integrations that were removed, the ones whose provider-side resources could not be removed, the ones that could not be removed at all, and
// whether the tasks were removed. Deleting the workspace again finishes what can be finished.
type WorkspaceDeletionIncompleteError struct {
	WorkspaceID string
	// IntegrationsRemoved is how many integrations were taken out of the workspace before the deletion failed.
	IntegrationsRemoved int
	// IntegrationsKept names the integrations that could not be removed: they are still in the workspace, with what they own at their providers.
	IntegrationsKept []string
	// ProviderResourcesLeft names the removed integrations whose resources at their provider could not be removed: they stay there, and only
	// whoever holds the provider's own account can remove them, because the integration's credentials went with it.
	ProviderResourcesLeft []string
	// TasksRemoved says whether the tasks of the workspace were removed. They go in one statement, so it is all of them or none.
	TasksRemoved bool
	Err          error
}

// WhatWasDone says in plain words what the deletion had done when it failed, and nothing it did not do. Each thing is a sentence of its own that
// begins with a word of ours, so that the name of an integration, which is whatever its owner typed, is never changed or cut.
func (e *WorkspaceDeletionIncompleteError) WhatWasDone() string {
	var sentences []string
	switch {
	case e.IntegrationsRemoved == 1:
		sentences = append(sentences, "1 integration was removed.")
	case e.IntegrationsRemoved > 1:
		sentences = append(sentences, fmt.Sprintf("%d integrations were removed.", e.IntegrationsRemoved))
	}
	if len(e.ProviderResourcesLeft) > 0 {
		sentences = append(sentences, "The resources at the provider of "+strings.Join(e.ProviderResourcesLeft, ", ")+" could not be removed and are still there.")
	}
	// A workspace that was gone when it was dropped has no integration left in it: what stayed is said as what was not removed in time.
	switch {
	case len(e.IntegrationsKept) == 1 && e.NotFound():
		sentences = append(sentences, "The integration "+e.IntegrationsKept[0]+" could not be removed before the workspace was deleted.")
	case len(e.IntegrationsKept) > 1 && e.NotFound():
		sentences = append(sentences, "The integrations "+strings.Join(e.IntegrationsKept, ", ")+" could not be removed before the workspace was deleted.")
	case len(e.IntegrationsKept) == 1:
		sentences = append(sentences, "The integration "+e.IntegrationsKept[0]+" could not be removed and is still in the workspace.")
	case len(e.IntegrationsKept) > 1:
		sentences = append(sentences, "The integrations "+strings.Join(e.IntegrationsKept, ", ")+" could not be removed and are still in the workspace.")
	}
	if e.TasksRemoved {
		sentences = append(sentences, "Its tasks were removed.")
	} else {
		sentences = append(sentences, "Its tasks could not be removed.")
	}
	return strings.Join(sentences, " ")
}

// NotFound says whether the deletion failed because the workspace was no longer there when it was dropped.
func (e *WorkspaceDeletionIncompleteError) NotFound() bool {
	var notFound *ErrWorkspaceNotFound
	return errors.As(e.Err, &notFound)
}

func (e *WorkspaceDeletionIncompleteError) Error() string {
	return fmt.Sprintf("workspace %s was not deleted: %v. %s", e.WorkspaceID, e.Err, e.WhatWasDone())
}

// Unwrap lets errors.Is and errors.As see the failure of the deletion itself.
func (e *WorkspaceDeletionIncompleteError) Unwrap() error { return e.Err }

// SettingChangeRepository reads the record. Nothing writes to it but the database's own trigger.
type SettingChangeRepository interface {
	// List returns one page of the changes of the workspace's tables in both databases, restricted to the tables in allowedWhats.
	List(ctx context.Context, req ListSettingChangesRequest, allowedWhats []string) (*SettingChangePage, error)
	// Failures returns the failure counts of the system database and of every workspace database. Every read has a deadline of its own, and a
	// database it cannot read in time does not stop the others: it comes back in Unreadable. The error is only for what stops the whole look, the
	// list of workspaces.
	Failures(ctx context.Context) (*SettingChangeFailureLook, error)
	// Clean deletes the rows older than keepDays in the system database and in every workspace database, and answers how many.
	Clean(ctx context.Context, keepDays int) (int64, error)
}

// SettingChangeService answers the route that lists the record.
type SettingChangeService interface {
	List(ctx context.Context, req ListSettingChangesRequest) (*SettingChangePage, error)
}
