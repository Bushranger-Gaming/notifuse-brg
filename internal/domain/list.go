package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/asaskevich/govalidator"
	"github.com/lib/pq"
)

//go:generate mockgen -destination mocks/mock_list_service.go -package mocks github.com/Notifuse/notifuse/internal/domain ListService
//go:generate mockgen -destination mocks/mock_list_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain ListRepository

// List represents a subscription list
type List struct {
	ID                  string             `json:"id"`
	Name                string             `json:"name"`
	IsDoubleOptin       bool               `json:"is_double_optin" db:"is_double_optin"`
	IsPublic            bool               `json:"is_public" db:"is_public"`
	Description         string             `json:"description,omitempty"`
	DoubleOptInTemplate *TemplateReference `json:"double_optin_template,omitempty"`
	Category            string             `json:"category,omitempty"` // free-form grouping on the list page; empty means none
	Tags                []string           `json:"tags,omitempty"`     // lowercase labels, normalised on save (see NormalizeTags)
	CreatedAt           time.Time          `json:"created_at"`
	UpdatedAt           time.Time          `json:"updated_at"`
	DeletedAt           *time.Time         `json:"-" db:"deleted_at"`

	// Written by UpdateListRequest.Validate for a body that never named the key (or
	// sent null), so the service can keep the stored value. The zero value means
	// "specified", which is what a list assembled in Go has.
	categoryOmitted bool
	tagsOmitted     bool
}

// CategorySpecified reports whether this list carries an opinion about its category.
// It is false only for one built from an update body that never named the key: the
// service then keeps the stored category instead of clearing it.
func (l *List) CategorySpecified() bool {
	return !l.categoryOmitted
}

// TagsSpecified is CategorySpecified for the tags. An explicit empty list is
// specified (it clears the tags).
func (l *List) TagsSpecified() bool {
	return !l.tagsOmitted
}

// PublicView returns a copy of the list for a player-facing response. The category
// and tags are the operator's own filing ("churn-risk", "vip-whales") and are left
// out, so the keys are not on the wire at all (they are omitted when empty). The
// receiver is not modified: the stored row is shared with the repository's callers.
func (l *List) PublicView() *List {
	view := *l
	view.Category = ""
	view.Tags = nil
	return &view
}

// Validate performs validation on the list fields
func (l *List) Validate() error {
	if l.ID == "" {
		return fmt.Errorf("invalid list: id is required")
	}
	if !govalidator.IsAlphanumeric(l.ID) {
		return fmt.Errorf("invalid list: id must be alphanumeric")
	}
	if len(l.ID) > 32 {
		return fmt.Errorf("invalid list: id length must be between 1 and 32")
	}

	if l.Name == "" {
		return fmt.Errorf("invalid list: name is required")
	}
	if len(l.Name) > 255 {
		return fmt.Errorf("invalid list: name length must be between 1 and 255")
	}

	// Category and tags share the classification bounds of every list page item.
	category, tags, err := ValidateClassification(l.Category, l.Tags)
	if err != nil {
		return fmt.Errorf("invalid list: %w", err)
	}
	l.Category = category
	l.Tags = tags

	// Validate optional template references if they exist
	if l.DoubleOptInTemplate != nil {
		if err := l.DoubleOptInTemplate.Validate(); err != nil {
			return fmt.Errorf("invalid list: double opt-in template: %w", err)
		}
	}

	return nil
}

// For database scanning
type dbList struct {
	ID                  string
	Name                string
	IsDoubleOptin       bool
	IsPublic            bool
	Description         string
	DoubleOptInTemplate *TemplateReference
	Category            sql.NullString
	Tags                pq.StringArray
	CreatedAt           time.Time
	UpdatedAt           time.Time
	DeletedAt           *time.Time
}

// ScanList scans a list from the database
func ScanList(scanner interface {
	Scan(dest ...interface{}) error
}) (*List, error) {
	var dbl dbList
	if err := scanner.Scan(
		&dbl.ID,
		&dbl.Name,
		&dbl.IsDoubleOptin,
		&dbl.IsPublic,
		&dbl.Description,
		&dbl.DoubleOptInTemplate,
		&dbl.Category,
		&dbl.Tags,
		&dbl.CreatedAt,
		&dbl.UpdatedAt,
		&dbl.DeletedAt,
	); err != nil {
		return nil, err
	}

	l := &List{
		ID:                  dbl.ID,
		Name:                dbl.Name,
		IsDoubleOptin:       dbl.IsDoubleOptin,
		IsPublic:            dbl.IsPublic,
		Description:         dbl.Description,
		DoubleOptInTemplate: dbl.DoubleOptInTemplate,
		Category:            dbl.Category.String,
		Tags:                dbl.Tags,
		CreatedAt:           dbl.CreatedAt,
		UpdatedAt:           dbl.UpdatedAt,
		DeletedAt:           dbl.DeletedAt,
	}

	return l, nil
}

// Request/Response types
type CreateListRequest struct {
	WorkspaceID         string             `json:"workspace_id"`
	ID                  string             `json:"id"`
	Name                string             `json:"name"`
	IsDoubleOptin       bool               `json:"is_double_optin"`
	IsPublic            bool               `json:"is_public"`
	Description         string             `json:"description,omitempty"`
	DoubleOptInTemplate *TemplateReference `json:"double_optin_template,omitempty"`
	Category            string             `json:"category,omitempty"`
	Tags                []string           `json:"tags,omitempty"`
}

func (r *CreateListRequest) Validate() (list *List, workspaceID string, err error) {
	if r.WorkspaceID == "" {
		return nil, "", fmt.Errorf("invalid create list request: workspace_id is required")
	}
	if r.ID == "" {
		return nil, "", fmt.Errorf("invalid create list request: id is required")
	}
	if !govalidator.IsAlphanumeric(r.ID) {
		return nil, "", fmt.Errorf("invalid create list request: id must be alphanumeric")
	}
	if len(r.ID) > 32 {
		return nil, "", fmt.Errorf("invalid create list request: id length must be between 1 and 32")
	}

	if r.Name == "" {
		return nil, "", fmt.Errorf("invalid create list request: name is required")
	}
	if len(r.Name) > 255 {
		return nil, "", fmt.Errorf("invalid create list request: name length must be between 1 and 255")
	}

	// The classification is bounded here, so a bad one is a 400 like every other field:
	// List.Validate runs it again inside the service, where a refusal reaches the
	// client as a 500.
	category, tags, err := ValidateClassification(r.Category, r.Tags)
	if err != nil {
		return nil, "", fmt.Errorf("invalid create list request: %w", err)
	}
	if len(tags) == 0 {
		tags = nil
	}

	// Validate optional template references if they exist
	if r.DoubleOptInTemplate != nil {
		if err := r.DoubleOptInTemplate.Validate(); err != nil {
			return nil, "", fmt.Errorf("invalid create list request: double opt-in template: %w", err)
		}
	}

	if r.IsDoubleOptin && r.DoubleOptInTemplate == nil {
		return nil, "", fmt.Errorf("invalid create list request: double opt-in template is required when is_double_optin is true")
	}

	return &List{
		ID:                  r.ID,
		Name:                r.Name,
		IsDoubleOptin:       r.IsDoubleOptin,
		IsPublic:            r.IsPublic,
		Description:         r.Description,
		DoubleOptInTemplate: r.DoubleOptInTemplate,
		Category:            category,
		Tags:                tags,
	}, r.WorkspaceID, nil
}

type GetListsRequest struct {
	WorkspaceID string `json:"workspace_id"`
}

func (r *GetListsRequest) FromURLParams(queryParams url.Values) (err error) {
	r.WorkspaceID = queryParams.Get("workspace_id")

	if r.WorkspaceID == "" {
		return fmt.Errorf("invalid get lists request: workspace_id is required")
	}
	if len(r.WorkspaceID) > 20 {
		return fmt.Errorf("invalid get lists request: workspace_id length must be between 1 and 20")
	}

	return nil
}

type GetListRequest struct {
	WorkspaceID string `json:"workspace_id"`
	ID          string `json:"id"`
}

func (r *GetListRequest) FromURLParams(queryParams url.Values) (err error) {
	r.WorkspaceID = queryParams.Get("workspace_id")
	r.ID = queryParams.Get("id")

	if r.WorkspaceID == "" {
		return fmt.Errorf("invalid get list request: workspace_id is required")
	}

	if r.ID == "" {
		return fmt.Errorf("invalid get list request: id is required")
	}
	if !govalidator.IsAlphanumeric(r.ID) {
		return fmt.Errorf("invalid get list request: id must be alphanumeric")
	}
	if len(r.ID) > 32 {
		return fmt.Errorf("invalid get list request: id length must be between 1 and 32")
	}

	return nil
}

// UpdateListRequest replaces the stored list wholesale: ListRepository.UpdateList
// writes every column from the List that Validate builds, so a field the body left
// out is written as its zero value rather than left alone.
//
// For the two booleans that is not survivable. is_double_optin off means new
// subscribers are activated without a confirmation email — a consent decision — and
// is_public off drops the list from the public subscription surfaces. Neither can be
// read out of silence, and the layer that could merge them with the stored row (the
// service) is not on this path, so the request records which of them the wire
// actually carried and Validate refuses the ones it did not.
type UpdateListRequest struct {
	WorkspaceID         string             `json:"workspace_id"`
	ID                  string             `json:"id"`
	Name                string             `json:"name"`
	IsDoubleOptin       bool               `json:"is_double_optin"`
	IsPublic            bool               `json:"is_public"`
	Description         string             `json:"description,omitempty"`
	DoubleOptInTemplate *TemplateReference `json:"double_optin_template,omitempty"`
	// Category and Tags are patch keys, unlike the rest of the request: a body that
	// names neither keeps the stored values (the service merges them), one that names
	// them replaces them, and an explicit empty category or empty tag list clears.
	Category string   `json:"category,omitempty"`
	Tags     []string `json:"tags,omitempty"`

	// Named for omission so that the zero value means "present": a request
	// assembled in Go has no body to read presence from, and a caller filling the
	// struct in by hand has stated every field.
	isDoubleOptinOmitted bool
	isPublicOmitted      bool
	categoryOmitted      bool
	tagsOmitted          bool
}

func (r *UpdateListRequest) UnmarshalJSON(data []byte) error {
	// The alias drops the methods, so this does not recurse.
	type alias UpdateListRequest
	if err := json.Unmarshal(data, (*alias)(r)); err != nil {
		return err
	}

	var sent map[string]json.RawMessage
	if err := json.Unmarshal(data, &sent); err != nil {
		return err
	}

	// A null counts as omitted: there is no bool a null could have meant, so it can only be a
	// serializer writing out an absent optional — and reading it as false is the silent "off"
	// this record exists to refuse.
	r.isDoubleOptinOmitted = jsonKeyOmitted(sent, "is_double_optin")
	r.isPublicOmitted = jsonKeyOmitted(sent, "is_public")
	// Category and tags are patch keys; a null counts as omitted here too.
	r.categoryOmitted = jsonKeyOmitted(sent, "category")
	r.tagsOmitted = jsonKeyOmitted(sent, "tags")

	return nil
}

func (r *UpdateListRequest) Validate() (list *List, workspaceID string, err error) {
	if r.WorkspaceID == "" {
		return nil, "", fmt.Errorf("invalid update list request: workspace_id is required")
	}
	if r.ID == "" {
		return nil, "", fmt.Errorf("invalid update list request: id is required")
	}
	if !govalidator.IsAlphanumeric(r.ID) {
		return nil, "", fmt.Errorf("invalid update list request: id must be alphanumeric")
	}
	if len(r.ID) > 32 {
		return nil, "", fmt.Errorf("invalid update list request: id length must be between 1 and 32")
	}

	if r.Name == "" {
		return nil, "", fmt.Errorf("invalid update list request: name is required")
	}
	if len(r.Name) > 255 {
		return nil, "", fmt.Errorf("invalid update list request: name length must be between 1 and 255")
	}

	// An explicit false still turns either flag off; only silence is refused.
	if r.isDoubleOptinOmitted {
		return nil, "", fmt.Errorf("invalid update list request: is_double_optin is required; omitting it would turn off confirmed opt-in and activate new subscribers without a confirmation email")
	}
	if r.isPublicOmitted {
		return nil, "", fmt.Errorf("invalid update list request: is_public is required; omitting it would hide the list from the public subscription pages")
	}

	// Bounded here, so a bad classification is a 400 (see CreateListRequest.Validate).
	category, tags, err := ValidateClassification(r.Category, r.Tags)
	if err != nil {
		return nil, "", fmt.Errorf("invalid update list request: %w", err)
	}
	if len(tags) == 0 {
		tags = nil
	}

	// Validate optional template references if they exist
	if r.DoubleOptInTemplate != nil {
		if err := r.DoubleOptInTemplate.Validate(); err != nil {
			return nil, "", fmt.Errorf("invalid update list request: double opt-in template: %w", err)
		}
	}

	if r.IsDoubleOptin && r.DoubleOptInTemplate == nil {
		return nil, "", fmt.Errorf("invalid update list request: double opt-in template is required when is_double_optin is true")
	}

	return &List{
		ID:                  r.ID,
		Name:                r.Name,
		IsDoubleOptin:       r.IsDoubleOptin,
		IsPublic:            r.IsPublic,
		Description:         r.Description,
		DoubleOptInTemplate: r.DoubleOptInTemplate,
		Category:            category,
		Tags:                tags,
		categoryOmitted:     r.categoryOmitted,
		tagsOmitted:         r.tagsOmitted,
	}, r.WorkspaceID, nil
}

type DeleteListRequest struct {
	WorkspaceID string `json:"workspace_id"`
	ID          string `json:"id"`
}

func (r *DeleteListRequest) Validate() (workspaceID string, err error) {
	if r.WorkspaceID == "" {
		return "", fmt.Errorf("invalid delete list request: workspace_id is required")
	}

	if r.ID == "" {
		return "", fmt.Errorf("invalid delete list request: id is required")
	}
	if !govalidator.IsAlphanumeric(r.ID) {
		return "", fmt.Errorf("invalid delete list request: id must be alphanumeric")
	}
	if len(r.ID) > 32 {
		return "", fmt.Errorf("invalid delete list request: id length must be between 1 and 32")
	}

	return r.WorkspaceID, nil
}

type ListStats struct {
	TotalActive       int `json:"total_active"`
	TotalPending      int `json:"total_pending"`
	TotalUnsubscribed int `json:"total_unsubscribed"`
	TotalBounced      int `json:"total_bounced"`
	TotalComplained   int `json:"total_complained"`
}

type SubscribeToListsRequest struct {
	WorkspaceID string   `json:"workspace_id"`
	Contact     Contact  `json:"contact"`
	ListIDs     []string `json:"list_ids"`
	// EmailCheck is "mark_only" for a caller whose contact must never be refused: an invalid
	// address is stored marked invalid and subscribed to nothing. Empty rejects it.
	EmailCheck string `json:"email_check,omitempty"`
}

// SubscribeToListsResult is what lists.subscribe reports: the membership each requested list
// ended up in, and the address check's refusal when it stopped the subscription.
type SubscribeToListsResult struct {
	ContactLists []*ContactList `json:"contact_lists"`
	// Rejected holds one row (row 1) when the address check refused the address: nothing was
	// written, and the request still answers 200.
	Rejected []RejectedContact `json:"rejected"`
}

func (r *SubscribeToListsRequest) Validate() (err error) {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}

	// An address that is not an address passes here: the address check answers for it (reason
	// `syntax`), and the service refuses it itself when no check is wired. Any other fault of the
	// contact is still a malformed request.
	if err := r.Contact.Validate(); err != nil && !errors.Is(err, ErrInvalidEmailFormat) {
		return fmt.Errorf("invalid contact: %w", err)
	}

	if len(r.ListIDs) == 0 {
		return fmt.Errorf("list_ids is required")
	}

	return nil
}

type UnsubscribeFromListsRequest struct {
	WorkspaceID string   `json:"wid"`
	Email       string   `json:"email"`
	EmailHMAC   string   `json:"email_hmac"`
	ListIDs     []string `json:"lids"`
	MessageID   string   `json:"mid"`
	// UnsubscribeToken is the list-scoped credential new unsubscribe links carry
	// (ut) in place of EmailHMAC. It authorizes exactly one list - the one it
	// signs - and is verified by ListService.UnsubscribeFromLists against the
	// workspace secret key.
	UnsubscribeToken string `json:"ut,omitempty"`
	// All ends every one of the contact's subscriptions, for an unsubscribe link
	// that names no list. The client cannot name them - the same link must not
	// teach it which lists exist - so the server looks them up itself.
	All bool `json:"all,omitempty"`
}

// from url params
func (r *UnsubscribeFromListsRequest) FromURLParams(queryParams url.Values) (err error) {
	r.WorkspaceID = queryParams.Get("workspace_id")
	r.Email = queryParams.Get("email")
	r.EmailHMAC = queryParams.Get("email_hmac")
	r.ListIDs = queryParams["list_ids"]
	r.MessageID = queryParams.Get("mid")

	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}

	if r.Email == "" {
		return fmt.Errorf("email is required")
	}

	if r.MessageID == "" {
		return fmt.Errorf("message_id is required")
	}

	if len(r.ListIDs) == 0 {
		return fmt.Errorf("list_ids is required")
	}

	return nil
}

// FromOneClickURLParams parses an RFC 8058 one-click unsubscribe request from the
// List-Unsubscribe URL query string. Per RFC 8058 (section 2.1) the identifying
// parameters are carried in the URL query, not in the POST body, so the handler
// reads them from here and ignores the body. The keys match those emitted by
// BuildTemplateData when it builds the one-click unsubscribe URL (wid, email,
// ut, lids, mid; links minted before the list-scoped token carry email_hmac).
//
// Neither credential is required here: authentication is owned by
// ListService.UnsubscribeFromLists, which verifies the token (or the legacy HMAC)
// against the workspace secret key. This method only validates that the request
// structurally identifies a contact and list(s) to act on.
func (r *UnsubscribeFromListsRequest) FromOneClickURLParams(queryParams url.Values) error {
	r.WorkspaceID = queryParams.Get("wid")
	r.Email = queryParams.Get("email")
	r.EmailHMAC = queryParams.Get("email_hmac")
	r.UnsubscribeToken = queryParams.Get("ut")
	r.ListIDs = queryParams["lids"]
	r.MessageID = queryParams.Get("mid")

	if r.WorkspaceID == "" {
		return fmt.Errorf("wid is required")
	}

	if r.Email == "" {
		return fmt.Errorf("email is required")
	}

	if len(r.ListIDs) == 0 {
		return fmt.Errorf("lids is required")
	}

	return nil
}

// FromJSONBody parses a notification-center unsubscribe request from the first-party
// SPA's JSON body (the widget's "Unsubscribe" action and per-list toggle, and the
// console). Unlike the mail-client one-click POST (see FromOneClickURLParams), the SPA
// sends the identifying params as a JSON body with no query string and no
// "List-Unsubscribe=One-Click" token; the struct's json tags map the body keys
// (wid, email, email_hmac or ut, lids, mid, all).
//
// Neither credential is required here, matching FromOneClickURLParams:
// authentication is owned by ListService.UnsubscribeFromLists, which verifies the
// list-scoped token (or the legacy HMAC) against the workspace secret key. This
// method only validates that the request structurally identifies a contact and
// list(s) to act on: named list(s), or every subscription at once (All).
func (r *UnsubscribeFromListsRequest) FromJSONBody(body io.Reader) error {
	if err := json.NewDecoder(body).Decode(r); err != nil {
		return fmt.Errorf("invalid request body: %w", err)
	}

	if r.WorkspaceID == "" {
		return fmt.Errorf("wid is required")
	}

	if r.Email == "" {
		return fmt.Errorf("email is required")
	}

	if len(r.ListIDs) == 0 && !r.All {
		return fmt.Errorf("lids is required")
	}

	return nil
}

// ListService provides operations for managing lists
type ListService interface {
	// SubscribeToLists subscribes a contact to a list
	SubscribeToLists(ctx context.Context, payload *SubscribeToListsRequest, hasBearerToken bool) error

	// UnsubscribeFromLists unsubscribes a contact from a list
	UnsubscribeFromLists(ctx context.Context, payload *UnsubscribeFromListsRequest, hasBearerToken bool) error

	// CreateList creates a new list
	CreateList(ctx context.Context, workspaceID string, list *List) error

	// GetListByID retrieves a list by ID
	GetListByID(ctx context.Context, workspaceID string, id string) (*List, error)

	// GetListNameByID reads a list's id and name with no workspace user
	// authenticated, for public surfaces reached through a signed link (an
	// unsubscribe link naming a private list) rather than a console session. It
	// exposes nothing else about the list.
	GetListNameByID(ctx context.Context, workspaceID string, id string) (*List, error)

	// GetLists retrieves all lists
	GetLists(ctx context.Context, workspaceID string) ([]*List, error)

	// UpdateList updates an existing list
	UpdateList(ctx context.Context, workspaceID string, list *List) error

	// DeleteList deletes a list by ID. While live automations use the list it deletes nothing
	// and returns *ErrListInUse, which names them only to a caller who may read automations.
	DeleteList(ctx context.Context, workspaceID string, id string) error

	GetListStats(ctx context.Context, workspaceID string, id string) (*ListStats, error)
}

type ListRepository interface {
	// CreateList creates a new list in the database
	CreateList(ctx context.Context, workspaceID string, list *List) error

	// GetListByID retrieves a list by its ID
	GetListByID(ctx context.Context, workspaceID string, id string) (*List, error)

	// GetLists retrieves all lists
	GetLists(ctx context.Context, workspaceID string) ([]*List, error)

	// UpdateList updates an existing list
	UpdateList(ctx context.Context, workspaceID string, list *List) error

	// DeleteList deletes a list and removes its members. While live automations use the list
	// (Automation.RequiredListIDs) it deletes nothing and returns *ErrListInUse naming them,
	// checked in the deletion's own transaction.
	DeleteList(ctx context.Context, workspaceID string, id string) error

	GetListStats(ctx context.Context, workspaceID string, id string) (*ListStats, error)
}

// ErrListNotFound is returned when a list is not found
type ErrListNotFound struct {
	Message string
}

func (e *ErrListNotFound) Error() string {
	return e.Message
}

// ListRef names a list in an answer that has to tell the caller which ones are involved.
type ListRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Missing marks a list with no row at all, named by its id: one that does not exist,
	// rather than one that was deleted.
	Missing bool `json:"missing,omitempty"`
}

// label is how a message names the list: by name, or by id when there is no row to take a
// name from.
func (l ListRef) label() string {
	if l.Name != "" {
		return l.Name
	}
	return l.ID
}

// ErrListInUse refuses the deletion of a list that live automations require (see
// Automation.RequiredListIDs). Paused and draft automations do not hold a list: they cannot go
// live again while it is deleted.
//
// It answers 409: nothing is wrong with the request, the list is in use, and pausing the
// automations it names, or counts, is what lets the deletion through.
type ErrListInUse struct {
	ListID   string
	ListName string
	// Automations names the live automations that use the list. It is empty in the refusal
	// given to a caller who may not read automations (WithoutAutomations), which counts them
	// instead.
	Automations []AutomationRef
	// AutomationCount is how many live automations use the list, whether or not they are named.
	AutomationCount int
}

// NewErrListInUse refuses the deletion of a list, naming the live automations that use it.
func NewErrListInUse(listID, listName string, automations []AutomationRef) *ErrListInUse {
	return &ErrListInUse{
		ListID:          listID,
		ListName:        listName,
		Automations:     automations,
		AutomationCount: len(automations),
	}
}

// WithoutAutomations is the same refusal for a caller who may not read automations: it says how
// many use the list and names none of them, since a name or an id would disclose an automation
// across a permission the caller does not have.
func (e *ErrListInUse) WithoutAutomations() *ErrListInUse {
	return &ErrListInUse{ListID: e.ListID, ListName: e.ListName, AutomationCount: e.AutomationCount}
}

func (e *ErrListInUse) Error() string {
	list := quoted(ListRef{ID: e.ListID, Name: e.ListName}.label())
	if len(e.Automations) == 0 {
		if e.AutomationCount == 1 {
			return fmt.Sprintf("cannot delete list %s while 1 live automation uses it: ask someone with access to automations to pause it", list)
		}
		return fmt.Sprintf("cannot delete list %s while %d live automations use it: ask someone with access to automations to pause them",
			list, e.AutomationCount)
	}

	names := make([]string, len(e.Automations))
	for i, automation := range e.Automations {
		names[i] = automation.Name
	}
	if len(names) == 1 {
		return fmt.Sprintf("cannot delete list %s while the live automation %s uses it: pause the automation first, or change it to stop using the list",
			list, quotedNames(names))
	}
	return fmt.Sprintf("cannot delete list %s while the live automations %s use it: pause the automations first, or change them to stop using the list",
		list, quotedNames(names))
}
