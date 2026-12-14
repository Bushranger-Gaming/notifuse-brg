package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// AutomationService handles automation business logic
type AutomationService struct {
	repo          domain.AutomationRepository
	authService   domain.AuthService
	workspaceRepo domain.WorkspaceRepository
	logger        logger.Logger
	// allowPrivateWebhookHosts mirrors WEBHOOK_DELIVERY_ALLOW_PRIVATE_HOSTS. It only
	// relaxes the save-time check on webhook node URLs; the dial-time guard on the
	// node's client is configured from the same setting in app wiring.
	allowPrivateWebhookHosts bool
	// novuBridge answers the workflow list of novu_message nodes; nil until SetNovuBridge.
	novuBridge *NovuBridge
	// enrolRepo and enrolRuns answer automations.enrolMissed; nil until SetEnrolMissed.
	enrolRepo domain.EnrolMissedRepository
	enrolRuns domain.EnrolMissedRunRepository
	// nightPauseRepo answers the flow's own night pause beside the flow (automations.get
	// and automations.list); nil until SetNightPauseRepo, and then the fields are absent.
	nightPauseRepo domain.NightPauseRepository
}

// NewAutomationService creates a new AutomationService
func NewAutomationService(
	repo domain.AutomationRepository,
	authService domain.AuthService,
	workspaceRepo domain.WorkspaceRepository,
	logger logger.Logger,
	allowPrivateWebhookHosts bool,
) *AutomationService {
	return &AutomationService{
		repo:                     repo,
		authService:              authService,
		workspaceRepo:            workspaceRepo,
		logger:                   logger,
		allowPrivateWebhookHosts: allowPrivateWebhookHosts,
	}
}

// SetNovuBridge sets the CRM bridge that ListNovuWorkflows asks. Without it the list answers
// that the bridge is not set up.
func (s *AutomationService) SetNovuBridge(bridge *NovuBridge) {
	s.novuBridge = bridge
}

// Create creates a new automation
func (s *AutomationService) Create(ctx context.Context, workspaceID string, automation *domain.Automation) error {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeWrite) {
		return domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to automations required",
		)
	}

	// Create runs no DDL, so an automation created as live would be a row claiming to be
	// live with nothing listening on contact_timeline — it would show a Live badge, enrol
	// nobody, and refuse activation as "already live". Overwritten rather than rejected,
	// as in Update: clients echo the field back without meaning to set it.
	automation.Status = domain.AutomationStatusDraft

	if err := automation.Validate(); err != nil {
		return fmt.Errorf("invalid automation: %w", err)
	}

	if err := validateWebhookNodeTargets(automation.Nodes, s.allowPrivateWebhookHosts); err != nil {
		return fmt.Errorf("invalid automation: %w", err)
	}

	if err := s.validateEmailNodeSenders(ctx, workspaceID, automation.Nodes); err != nil {
		return fmt.Errorf("invalid automation: %w", err)
	}
	clearSenderBehindPools(automation.Nodes)

	if err := s.repo.Create(ctx, workspaceID, automation); err != nil {
		s.logger.WithField("automation_id", automation.ID).Error(fmt.Sprintf("failed to create automation: %v", err))
		return fmt.Errorf("failed to create automation: %w", err)
	}

	return nil
}

// Get retrieves an automation by ID
func (s *AutomationService) Get(ctx context.Context, workspaceID, automationID string) (*domain.Automation, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to automations required",
		)
	}

	automation, err := s.repo.GetByID(ctx, workspaceID, automationID)
	if err != nil {
		return nil, fmt.Errorf("failed to get automation: %w", err)
	}
	if err := s.describeNightPause(ctx, workspaceID, automation); err != nil {
		return nil, err
	}

	return automation, nil
}

// List retrieves automations with optional filters
func (s *AutomationService) List(ctx context.Context, workspaceID string, filter domain.AutomationFilter) ([]*domain.Automation, int, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeRead) {
		return nil, 0, domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to automations required",
		)
	}

	automations, count, err := s.repo.List(ctx, workspaceID, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list automations: %w", err)
	}
	// The pause of every flow of the page from the one read of the settings.
	if len(automations) > 0 {
		rows, rules, err := s.nightPauseRows(ctx, workspaceID)
		if err != nil {
			return nil, 0, err
		}
		for _, automation := range automations {
			s.applyNightPause(automation, rows, rules)
		}
	}

	return automations, count, nil
}

// SetNightPauseRepo injects the repository the flow answers read their night pause through.
// Optional; when unset the fields are simply absent from the answers.
func (s *AutomationService) SetNightPauseRepo(repo domain.NightPauseRepository) {
	s.nightPauseRepo = repo
}

// nightPauseRows reads the workspace's own settings and its sending rules' night pause, or
// nothing when the repo is not wired.
func (s *AutomationService) nightPauseRows(ctx context.Context, workspaceID string) (map[domain.NightPauseKey]domain.NightPauseRow, domain.NightPauseRule, error) {
	if s.nightPauseRepo == nil {
		return nil, domain.NightPauseRule{}, nil
	}
	rows, err := s.nightPauseRepo.List(ctx, workspaceID)
	if err != nil {
		return nil, domain.NightPauseRule{}, fmt.Errorf("failed to read the night pause settings: %w", err)
	}
	workspace, err := s.workspaceRepo.GetByID(ctx, workspaceID)
	if err != nil {
		return nil, domain.NightPauseRule{}, err
	}
	own := make(map[domain.NightPauseKey]domain.NightPauseRow, len(rows))
	for _, row := range rows {
		own[row.Key()] = row
	}
	return own, workspace.Settings.EffectiveSendingRules().NightPause, nil
}

// applyNightPause writes the pause fields of one flow's answer: its own setting ("follow"
// when it has none), and what is in force for it now (its own setting, else the
// workspace's — the sender's level is not read here, see the fields' own words).
func (s *AutomationService) applyNightPause(automation *domain.Automation, rows map[domain.NightPauseKey]domain.NightPauseRow, rule domain.NightPauseRule) {
	if rows == nil {
		return
	}
	setting := domain.NightPauseSetting{Mode: domain.NightPauseModeFollow}
	if row, ok := rows[domain.NightPauseKey{Kind: domain.NightPauseKindAutomation, Ref: automation.ID}]; ok {
		setting = row.SettingOf()
	}
	automation.NightPause = &setting
	state := domain.NightPauseInForce(time.Now(), rule, rows, domain.NightPauseKindAutomation, automation.ID, "")
	automation.NightPauseInForce = &state
}

// describeNightPause is applyNightPause for one flow, reading what it needs.
func (s *AutomationService) describeNightPause(ctx context.Context, workspaceID string, automation *domain.Automation) error {
	if automation == nil {
		return nil
	}
	rows, rule, err := s.nightPauseRows(ctx, workspaceID)
	if err != nil {
		return err
	}
	s.applyNightPause(automation, rows, rule)
	return nil
}

// ListCategories answers the distinct categories of the workspace's non-deleted
// automations with their counts, for the list page's category filter and the editor's
// suggestions.
func (s *AutomationService) ListCategories(ctx context.Context, workspaceID string) ([]domain.AutomationCategoryCount, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to automations required",
		)
	}

	categories, err := s.repo.ListCategories(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to list automation categories: %w", err)
	}

	return categories, nil
}

// ListTags answers the distinct tags of the workspace's non-deleted automations with
// their counts, for the list page's tags filter.
func (s *AutomationService) ListTags(ctx context.Context, workspaceID string) ([]domain.AutomationTagCount, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to automations required",
		)
	}

	tags, err := s.repo.ListTags(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to list automation tags: %w", err)
	}

	return tags, nil
}

// ListNovuWorkflows lists the Novu workflows of the CRM bridge that a novu_message node can
// send through. Reading the automations is enough: the list only fills a picker. It returns
// *domain.NovuBridgeUnavailableError when the bridge is not set up or cannot answer.
func (s *AutomationService) ListNovuWorkflows(ctx context.Context, workspaceID string) ([]domain.NovuWorkflow, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to automations required",
		)
	}

	workflows, err := s.novuBridge.ListWorkflows(ctx)
	if err != nil {
		s.logger.WithField("workspace_id", workspaceID).Warn(fmt.Sprintf("failed to list Novu workflows: %v", err))
		return nil, err
	}
	return workflows, nil
}

// Update updates an existing automation
func (s *AutomationService) Update(ctx context.Context, workspaceID string, automation *domain.Automation) error {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeWrite) {
		return domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to automations required",
		)
	}

	if err := automation.Validate(); err != nil {
		return fmt.Errorf("invalid automation: %w", err)
	}

	// Only the nodes this request carries. One that omits them — an API rename,
	// say — keeps the stored ones below without a second look. One that carries
	// them, as every console save does, is checked in full, unchanged nodes
	// included: a URL saved before this check existed is reported the next time
	// someone edits the automation, and the dial-time guard refuses it meanwhile.
	if err := validateWebhookNodeTargets(automation.Nodes, s.allowPrivateWebhookHosts); err != nil {
		return fmt.Errorf("invalid automation: %w", err)
	}

	if err := s.validateEmailNodeSenders(ctx, workspaceID, automation.Nodes); err != nil {
		return fmt.Errorf("invalid automation: %w", err)
	}
	clearSenderBehindPools(automation.Nodes)

	existing, err := s.repo.GetByID(ctx, workspaceID, automation.ID)
	if err != nil {
		return fmt.Errorf("failed to get automation: %w", err)
	}

	// A request that carries no nodes at all is a partial update, not an instruction to
	// delete the workflow. Validate skips the root-node check when the set is empty, so such
	// a request is accepted as it stands, and this update rewrites the whole row: the
	// automation is left with no steps, while a live one keeps enrolling contacts into a
	// journey that has nothing to run. The nodes live only in that row, so nothing can put
	// them back.
	//
	// Emptying it stays expressible, through an explicit empty array — nil against non-nil
	// is the only thing separating "not part of this edit" from "delete every node".
	//
	// The root node names one of the nodes, so it comes along; a caller that named its own
	// is taken at its word, and Validate below is what holds it to a node that exists.
	if automation.Nodes == nil && len(existing.Nodes) > 0 {
		automation.Nodes = existing.Nodes
		if automation.RootNodeID == "" {
			automation.RootNodeID = existing.RootNodeID
		}
		// The pair has not been checked together yet: the check above ran against an empty
		// set, which is precisely the case Validate lets through.
		if err := automation.Validate(); err != nil {
			return fmt.Errorf("invalid automation: %w", err)
		}
	}

	// exit_on_reply is not part of what this update replaces unless the body says so. It is
	// a plain bool on a request that rewrites the whole row, so a body that never names it
	// decodes as false and switches reply detection off — for any client that patches a
	// name or a node without echoing the whole automation back. What that switch controls
	// is the only thing that stops a live journey from mailing a contact who has already
	// answered, and nothing about the automation afterwards shows that it was turned off.
	//
	// Switching it off stays expressible, through an explicit false.
	if !automation.ExitOnReplySpecified() {
		automation.ExitOnReply = existing.ExitOnReply
	}

	// Nor is list_id, on the same grounds: it is a plain string that Validate treats as
	// optional, so a body that never names it decodes as "" — which is how an automation
	// says it has no list. That decides who gets enrolled, so the omission would quietly
	// retarget the automation; and because the restriction below is read from the same
	// field, on one that mails it would instead be refused for a removal the caller never
	// asked for.
	//
	// Detaching an automation from its list stays expressible, through an explicit "".
	if !automation.ListIDSpecified() {
		automation.ListID = existing.ListID
	}

	// Nor are category and tags, on the same grounds: they are the automation's grouping,
	// which an update rewrites wholesale, so a body that never names them would clear the
	// grouping nobody asked to change. Clearing stays expressible, through an explicit ""
	// or an explicit empty array.
	if !automation.CategorySpecified() {
		automation.Category = existing.Category
	}
	if !automation.TagsSpecified() {
		automation.Tags = existing.Tags
	}

	// If list_id is being removed/empty, check that there are no email nodes in the embedded
	// nodes. Against the nodes that will actually be stored, preserved ones included — an
	// email node needs the contact data list membership provides, whether or not this
	// request is the one that sent it. It runs after the preservation above, so only a
	// removal the caller actually asked for reaches it.
	if automation.HasEmailNodeRestriction() {
		if domain.HasEmailNodes(automation.Nodes) {
			return fmt.Errorf("cannot remove list_id from automation with email nodes - remove email nodes first")
		}
	}

	// Status is not the caller's to set here. Transitions belong to activate and pause,
	// which install and drop the trigger; honouring one would persist a live automation
	// with no trigger installed — one that never fires and that nothing ever repairs.
	//
	// The stored value is kept rather than the request rejected, because the whole object
	// is overwritten on update: every read-modify-write client sends back the status it
	// read, and the console sends it on every save. Erroring would fail those saves for a
	// field the caller never meant to change.
	automation.Status = existing.Status

	// A live automation is held to what activation demands, on every save. A draft may be
	// stored half-finished (an email step's recency setting with no field picked yet), which
	// Activate then refuses; but an edit to one that is already running would put that same
	// setting straight into the flow, and every email the step sends would fail on it.
	if existing.Status == domain.AutomationStatusLive {
		if err := automation.ValidateForActivation(); err != nil {
			return fmt.Errorf("invalid automation: %w", err)
		}
	}

	// Through the status predicate, so the status read a moment ago cannot be written back
	// over a transition that has landed since. Without it, a Pause completing between the
	// read above and this write is silently reverted to live — and the trigger it dropped is
	// never reinstalled, leaving an automation that shows Live and enrols nobody.
	updated, err := s.repo.UpdateIfStatus(ctx, workspaceID, automation, existing.Status)
	if err != nil {
		// A live automation changed to use a deleted list is the caller's to fix, and the
		// answer tells them so: a refusal, not logged as a failure.
		var deletedList *domain.AutomationDeletedListError
		if !errors.As(err, &deletedList) {
			s.logger.WithField("automation_id", automation.ID).Error(fmt.Sprintf("failed to update automation: %v", err))
		}
		return fmt.Errorf("failed to update automation: %w", err)
	}
	if !updated {
		// The trigger decision below was taken from the row this write just failed to match,
		// so there is nothing safe to do with it.
		return fmt.Errorf("failed to update automation: %w",
			domain.NewAutomationConflictError(automation.ID, existing.Status))
	}

	// The installed trigger is compiled from the trigger config and the root node, so a
	// live automation whose config just changed is running a trigger that no longer
	// matches it.
	//
	// The row is written first and the trigger install compensated on failure, rather
	// than the reverse. Installing first and then failing to write the row would leave a
	// trigger compiled from a configuration the database does not store — and nothing
	// would ever repair it, because the next edit compares against that stale stored row,
	// finds no change, and skips regeneration.
	if existing.Status != domain.AutomationStatusLive || !triggerInputsChanged(existing, automation) {
		return nil
	}

	if err := s.repo.CreateAutomationTrigger(ctx, workspaceID, automation); err != nil {
		err = fmt.Errorf("failed to update automation trigger: %w", err)
		// Told only of the failure, the caller would take the automation for live, and the
		// next save, which succeeds, for proof of it. The audit row of the failed update says
		// what it changed all the same.
		switch undo, lists := s.undoFailedTriggerUpdate(ctx, workspaceID, existing); undo {
		case undoPaused:
			domain.AuditFromContext(ctx).AddMetadata("paused", true)
			return domain.NewAutomationPausedError(automation.ID, lists, err)
		case undoFailed:
			domain.AuditFromContext(ctx).AddMetadata("running_previous_trigger", true)
			return domain.NewAutomationUndoFailedError(automation.ID, err)
		}
		return err
	}

	return nil
}

// triggerUpdateUndo is what undoFailedTriggerUpdate made of the automation.
type triggerUpdateUndo int

const (
	// undoSettled: the previous version is back live, or a transition that landed meanwhile
	// has the last word. The failure is all there is to tell.
	undoSettled triggerUpdateUndo = iota
	// undoPaused: the previous version went back paused instead.
	undoPaused
	// undoFailed: the previous version could be written back neither live nor paused, so the
	// automation is left live on the version the update stored, running the previous version's
	// trigger.
	undoFailed
)

// undoFailedTriggerUpdate undoes an update to a live automation once the trigger compiled from
// the new version failed to install: the trigger still installed is the previous version's,
// and the row has to describe it again. It reports what became of the automation, and the
// lists that kept the previous version from going back live, if that is why it was paused.
//
// The previous version goes back through UpdateIfStatus, like any write that leaves an
// automation live. Its status predicate leaves alone a transition that landed meanwhile: a
// pause, which an unconditional write would revert to live with no trigger. It compares the
// status only, so another update that left the automation live meanwhile is overwritten:
// updated_at, the one mark of a row's version, also moves with every enrolment.
//
// Its list check refuses the previous version when a list it uses is deleted or does not exist:
// deleted meanwhile, while only the new version was stored, or before the update, on an
// automation left live on it. The previous version then goes back paused instead, and so it
// does when it cannot be written back live for another reason, such as a deletion in progress,
// which holds its list for as long as it takes to remove every member. The paused write takes
// no list lock and has a budget of its own, and still yields to a transition that landed
// meanwhile. The trigger the failed install left installed is then dropped, or left in place
// but inactive when it can't be. When the paused write fails too, nothing is undone.
func (s *AutomationService) undoFailedTriggerUpdate(ctx context.Context, workspaceID string, previous *domain.Automation) (undo triggerUpdateUndo, lists []domain.ListRef) {
	// The restore and the pause below are the server's own safety actions, not the owner's change: the record of changes says so.
	ctx = database.AsEngine(ctx, domain.ChangePartFlowRestore)
	// Each step detached from the request context: a client disconnect is one of the ways the
	// install fails, and the undo would then be cancelled by the very thing it exists to undo.
	detached := func(timeout time.Duration) (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.WithoutCancel(ctx), timeout)
	}

	restoreCtx, cancelRestore := detached(5 * time.Second)
	defer cancelRestore()
	// Without an error, either restored or no longer live: then the transition that landed
	// meanwhile decides what becomes of the trigger.
	_, restoreErr := s.repo.UpdateIfStatus(restoreCtx, workspaceID, previous, domain.AutomationStatusLive)
	if restoreErr == nil {
		return undoSettled, nil
	}
	var deletedList *domain.AutomationDeletedListError
	if errors.As(restoreErr, &deletedList) {
		lists = deletedList.Lists
	}

	pauseCtx, cancelPause := detached(5 * time.Second)
	defer cancelPause()
	pausedVersion := *previous
	pausedVersion.Status = domain.AutomationStatusPaused
	updated, err := s.repo.UpdateIfStatus(pauseCtx, workspaceID, &pausedVersion, domain.AutomationStatusLive)
	if err == nil && !updated {
		return undoSettled, nil
	}

	// With the workspace, since each one is its own database.
	log := s.logger.WithField("automation_id", previous.ID).WithField("workspace_id", workspaceID)
	if err != nil {
		// The row now describes a configuration the installed trigger does not implement.
		// Nothing detects that on its own, so it has to be said out loud, here and to the
		// caller.
		log.Error(fmt.Sprintf("failed to restore automation after trigger update failed, stored config no longer matches the installed trigger: %v; pausing it failed too: %v", restoreErr, err))
		return undoFailed, nil
	}
	log.Warn(fmt.Sprintf("automation paused after its update failed, since its previous version could not go back live: %v", restoreErr))

	// Bounded like the install, as it waits for the same lock, and every write to
	// contact_timeline queues behind a DROP TRIGGER waiting there.
	dropCtx, cancelDrop := detached(10 * time.Second)
	defer cancelDrop()
	if err := s.repo.DropAutomationTriggerWithLockTimeout(dropCtx, workspaceID, previous.ID); err != nil {
		// Inert meanwhile: automation_enroll_contact enrols nobody into a paused automation.
		log.Error(fmt.Sprintf("automation is paused but its trigger is still installed, pause it to drop it: %v", err))
	}
	return undoPaused, lists
}

// triggerInputsChanged reports whether anything the trigger generator reads has changed.
// The generated function and WHEN clause are a function of the automation's id, root
// node and trigger config, and of nothing else in the record — so comparing those is
// enough to decide whether the installed trigger has to be rebuilt. It is worth the
// comparison: DROP/CREATE TRIGGER takes ACCESS EXCLUSIVE on contact_timeline, which
// every contact event in the workspace passes through.
func triggerInputsChanged(existing, updated *domain.Automation) bool {
	if existing.RootNodeID != updated.RootNodeID {
		return true
	}

	existingTrigger, err := json.Marshal(existing.Trigger)
	if err != nil {
		return true
	}
	updatedTrigger, err := json.Marshal(updated.Trigger)
	if err != nil {
		return true
	}

	return !bytes.Equal(existingTrigger, updatedTrigger)
}

// Delete soft-deletes an automation (can delete live automations)
// The repository handles dropping triggers and exiting active contacts
func (s *AutomationService) Delete(ctx context.Context, workspaceID, automationID string) error {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeWrite) {
		return domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to automations required",
		)
	}

	// Repository handles:
	// 1. Dropping the DB trigger (if automation was live)
	// 2. Marking all active contact_automations as 'exited'
	// 3. Soft-deleting the automation (setting deleted_at)
	if err := s.repo.Delete(ctx, workspaceID, automationID); err != nil {
		s.logger.WithField("automation_id", automationID).Error(fmt.Sprintf("failed to delete automation: %v", err))
		return fmt.Errorf("failed to delete automation: %w", err)
	}

	return nil
}

// Activate activates an automation (changes status to live and creates trigger)
func (s *AutomationService) Activate(ctx context.Context, workspaceID, automationID string) error {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeWrite) {
		return domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to automations required",
		)
	}

	// Get existing automation
	automation, err := s.repo.GetByID(ctx, workspaceID, automationID)
	if err != nil {
		return fmt.Errorf("failed to get automation: %w", err)
	}

	// Check if already live
	if automation.Status == domain.AutomationStatusLive {
		return fmt.Errorf("automation is already live")
	}

	// If no list_id, check that there are no email nodes in the embedded nodes
	if automation.HasEmailNodeRestriction() {
		if domain.HasEmailNodes(automation.Nodes) {
			return fmt.Errorf("cannot activate automation with email nodes when list_id is not set")
		}
	}

	// Validate what is stored before generating DDL from it. A row written before a
	// validation rule existed can still be structurally unusable, and the generator
	// dereferences the trigger config without checking. The activation-level check also
	// refuses a draft saved half-configured: an email step's recency setting with no
	// field picked yet would fail every email the step sends.
	if err := automation.ValidateForActivation(); err != nil {
		return domain.NewTriggerConditionError(fmt.Sprintf("cannot activate automation: %v", err))
	}

	// Update status to live, through the status predicate: the "already live" check above
	// read the row a moment ago, and installing the trigger for an automation another admin
	// has since paused would arm what they just disarmed.
	previousStatus := automation.Status
	automation.Status = domain.AutomationStatusLive
	updated, err := s.repo.UpdateIfStatus(ctx, workspaceID, automation, previousStatus)
	if err != nil {
		return fmt.Errorf("failed to update automation status: %w", err)
	}
	if !updated {
		return fmt.Errorf("failed to update automation status: %w",
			domain.NewAutomationConflictError(automationID, previousStatus))
	}

	// Create the database trigger
	if err := s.repo.CreateAutomationTrigger(ctx, workspaceID, automation); err != nil {
		// Roll the status back to where it was, not unconditionally to draft: a failed
		// re-activation of a paused automation should leave it paused.
		automation.Status = previousStatus

		// Detached, for the same reason as in Update: a cancelled request must not also
		// cancel the write that undoes it. The residue here is worse — a live row with no
		// trigger installed.
		// It is the server that puts the status back, so the record of changes says the engine did, not the owner whose request it was.
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(database.AsEngine(ctx, domain.ChangePartFlowRestore)), 5*time.Second)
		defer cancel()

		if rollbackErr := s.repo.Update(restoreCtx, workspaceID, automation); rollbackErr != nil {
			// The row is now live with no trigger installed. Say so — silently
			// discarding this leaves an automation that will never fire and no trace.
			s.logger.WithField("automation_id", automationID).
				WithField("workspace_id", workspaceID).
				Error(fmt.Sprintf("failed to roll back automation status after trigger creation failed: %v", rollbackErr))
		}
		return fmt.Errorf("failed to create automation trigger: %w", err)
	}

	return nil
}

// Pause pauses a live automation (changes status to paused and drops trigger)
func (s *AutomationService) Pause(ctx context.Context, workspaceID, automationID string) error {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeWrite) {
		return domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to automations required",
		)
	}

	// Get existing automation
	automation, err := s.repo.GetByID(ctx, workspaceID, automationID)
	if err != nil {
		return fmt.Errorf("failed to get automation: %w", err)
	}

	// An automation that is already paused is accepted, and only its trigger dropped: that
	// is the state an interrupted pause leaves behind, and refusing it here would make the
	// leftover trigger undroppable except by activating the automation again first.
	if automation.Status != domain.AutomationStatusLive && automation.Status != domain.AutomationStatusPaused {
		return fmt.Errorf("automation is not live")
	}

	// The status is written before the trigger is dropped, not after.
	//
	// Both orders can be interrupted between the two steps — the drop is the only DDL path
	// with no lock_timeout, so it can block on a busy contact_timeline for longer than the
	// caller waits. What differs is the residue. Dropping first leaves a live automation with
	// no trigger: it shows a Live badge, enrols nobody, and nothing in the product detects or
	// repairs it. Writing first leaves a paused automation with its trigger still installed —
	// which enrols nobody either, because automation_enroll_contact refuses to enrol for an
	// automation that is not live, and which a retry of this same call repairs.
	if automation.Status == domain.AutomationStatusLive {
		// The status alone is written (PauseIfLive), not the whole row read above: a pause is a stop, and the record of changes lets a write
		// through that changes the status and nothing else when it cannot write its row.
		updated, err := s.repo.PauseIfLive(ctx, workspaceID, automationID)
		if err != nil {
			return fmt.Errorf("failed to update automation status: %w", err)
		}
		if !updated {
			// Dropping the trigger now would disarm an automation someone else has just
			// re-armed, having read a row that no longer says what it said.
			return fmt.Errorf("failed to update automation status: %w",
				domain.NewAutomationConflictError(automationID, domain.AutomationStatusLive))
		}
	}

	// Detached from the request context, for the same reason as the compensating writes in
	// Update and Activate: a client that gives up waiting must not cancel the drop, or the
	// disconnect would leave behind exactly the orphan this ordering exists to make safe.
	dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	if err := s.repo.DropAutomationTrigger(dropCtx, workspaceID, automationID); err != nil {
		// The automation is paused either way: the scheduler and the executor both stop at
		// it, and the leftover trigger enrols nobody. Rolling the status back to match the
		// trigger would resume an automation the admin asked to stop.
		s.logger.WithField("automation_id", automationID).
			WithField("workspace_id", workspaceID).
			Error(fmt.Sprintf("automation is paused but its trigger is still installed, retry the pause to drop it: %v", err))
		return fmt.Errorf("failed to drop automation trigger: %w", err)
	}

	return nil
}

// GetContactNodeExecutions retrieves the node executions of a contact through an automation
func (s *AutomationService) GetContactNodeExecutions(ctx context.Context, workspaceID, automationID, email string) (*domain.ContactAutomation, []*domain.NodeExecution, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to authenticate: %w", err)
	}

	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeRead) {
		return nil, nil, domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to automations required",
		)
	}

	// Get the contact automation record
	contactAutomation, err := s.repo.GetContactAutomationByEmail(ctx, workspaceID, automationID, email)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get contact automation: %w", err)
	}

	// Get the node executions
	entries, err := s.repo.GetNodeExecutions(ctx, workspaceID, contactAutomation.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get node executions: %w", err)
	}

	return contactAutomation, entries, nil
}

// validateWebhookNodeTargets refuses a webhook node whose URL names an internal
// target, unless allowPrivateHosts (WEBHOOK_DELIVERY_ALLOW_PRIVATE_HOSTS) is set.
//
// Like validateURL for subscriptions, it only reads what the URL spells, through
// the same rejectPrivateWebhookHost. A public name that resolves privately passes
// here and is refused at dial time by the node's client, the layer that actually
// protects the request; the point of this one is a clear error when the
// automation is saved, rather than a node that looks fine and fails every contact.
//
// A URL that is empty, not a string or does not parse is left alone: drafts are
// savable unfinished, and such a node already fails when it runs.
func validateWebhookNodeTargets(nodes []*domain.AutomationNode, allowPrivateHosts bool) error {
	if allowPrivateHosts {
		return nil
	}
	for _, node := range nodes {
		if node == nil || node.Type != domain.NodeTypeWebhook {
			continue
		}
		rawURL, _ := node.Config["url"].(string)
		if rawURL == "" {
			continue
		}
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Host == "" {
			continue
		}
		if err := rejectPrivateWebhookHost(parsed.Hostname()); err != nil {
			return domain.NewValidationError(fmt.Sprintf("webhook node %s: %v", node.ID, err))
		}
	}
	return nil
}

// decodeEmailNodeConfig reads an email node's config as the node executor does (parseEmailNodeConfig):
// a JSON round trip into EmailNodeConfig, which matches keys whatever their case, so "SENDER_ID"
// is the sender_id the executor sends with. Reading exact keys here let such a key skip the checks
// below. A key that is absent or null reads as empty, as in the executor. A value of the wrong
// type would fail every execution of the node, so it is refused when the automation is saved.
// parseEmailNodeConfig's own Validate, which asks for a template, is left out: a draft is savable
// unfinished.
func decodeEmailNodeConfig(node *domain.AutomationNode) (*domain.EmailNodeConfig, error) {
	data, err := json.Marshal(node.Config)
	if err != nil {
		return nil, domain.NewValidationError(fmt.Sprintf("email node %s: invalid config: %v", node.ID, err))
	}
	var config domain.EmailNodeConfig
	if err := json.Unmarshal(data, &config); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return nil, domain.NewValidationError(fmt.Sprintf("email node %s: %s must be a %s", node.ID, typeErr.Field, typeErr.Type))
		}
		return nil, domain.NewValidationError(fmt.Sprintf("email node %s: invalid config: %v", node.ID, err))
	}
	return &config, nil
}

// clearSenderBehindPools drops the sender override of each email step that has a sender pool, as
// the pool replaces it. With none of the pool's senders left, such a step sends with its template's
// sender, so an override kept behind the pool would be one that nothing validates and nothing uses.
// The key is matched as the executor's decode matches it, whatever its case. It runs on nodes
// validateEmailNodeSenders has accepted, so their config decodes.
func clearSenderBehindPools(nodes []*domain.AutomationNode) {
	for _, node := range nodes {
		if node == nil || node.Type != domain.NodeTypeEmail {
			continue
		}
		config, err := decodeEmailNodeConfig(node)
		if err != nil || config.SenderPool == nil {
			continue
		}
		for key := range node.Config {
			if strings.EqualFold(key, "sender_id") {
				delete(node.Config, key)
			}
		}
	}
}

// validateEmailNodeSenders checks that the sender an email node overrides its template's
// with is usable: it exists on the node's email provider — the one of its integration, or
// the workspace's marketing provider when the node names no integration — or on another
// email integration of the workspace, which the send is then routed through. The workspace
// is read only when a node carries a sender, so automations that never choose one cost no
// extra lookup. The config is decoded as the executor decodes it, so the sender and the
// integration the node names must each be a string, whether or not the other is set.
//
// A node with a sender pool is checked on the pool in place of its own sender, which the pool
// replaces: the pool's shape, then each of its senders as a sender of the node would be, so each
// must exist where the node's send resolves them, which is the node's integration when it names one
// and any marketing-usable integration of the workspace when it names none.
func (s *AutomationService) validateEmailNodeSenders(ctx context.Context, workspaceID string, nodes []*domain.AutomationNode) error {
	var workspace *domain.Workspace
	for _, node := range nodes {
		if node == nil || node.Type != domain.NodeTypeEmail {
			continue
		}
		config, err := decodeEmailNodeConfig(node)
		if err != nil {
			return err
		}
		var integrationID string
		if config.IntegrationID != nil {
			integrationID = *config.IntegrationID
		}
		pooled := config.SenderPool != nil
		var senderIDs []string
		if pooled {
			// The shape is the node's own to get right, before the workspace is looked at
			if err := config.SenderPool.Validate(); err != nil {
				return domain.NewValidationError(fmt.Sprintf("email node %s: %v", node.ID, err))
			}
			for _, entry := range config.SenderPool.Senders {
				senderIDs = append(senderIDs, entry.SenderID)
			}
		} else if config.SenderID != nil && *config.SenderID != "" {
			senderIDs = []string{*config.SenderID}
		}
		if len(senderIDs) == 0 && integrationID == "" {
			continue
		}

		if workspace == nil {
			var err error
			workspace, err = s.workspaceRepo.GetByID(ctx, workspaceID)
			if err != nil {
				return fmt.Errorf("failed to get workspace: %w", err)
			}
		}

		var emailProvider *domain.EmailProvider
		if integrationID != "" {
			integration := workspace.GetIntegrationByID(integrationID)
			if integration == nil || integration.Type != domain.IntegrationTypeEmail {
				if len(senderIDs) == 0 {
					// Nothing the node chose is wrong about the sender; a missing
					// integration is reported as it always was, when the node runs
					continue
				}
				return domain.NewValidationError(fmt.Sprintf("email node %s: email integration %s not found", node.ID, integrationID))
			}
			// A node sends through the integration it names, and every automation email is
			// a marketing send: a kind that cannot serve marketing is refused here, as
			// GetEmailProviderWithIntegrationID refuses it for the workspace default
			if integration.EmailProvider.Kind.IsTransactionalOnly() {
				return domain.NewValidationError(fmt.Sprintf("email node %s: integration %s (%s) cannot send marketing email", node.ID, integrationID, integration.EmailProvider.Kind))
			}
			if len(senderIDs) == 0 {
				continue
			}
			emailProvider = &integration.EmailProvider
		} else {
			var err error
			emailProvider, integrationID, err = workspace.GetEmailProviderWithIntegrationID(true)
			if err != nil {
				return domain.NewValidationError(fmt.Sprintf("email node %s: %v", node.ID, err))
			}
			if emailProvider == nil {
				if pooled {
					return domain.NewValidationError(fmt.Sprintf("email node %s: the sender pool cannot be used, no marketing email provider is configured", node.ID))
				}
				return domain.NewValidationError(fmt.Sprintf("email node %s: sender %s cannot be used, no marketing email provider is configured", node.ID, senderIDs[0]))
			}
		}

		// The send goes out through the integration that owns the sender, which may be
		// another email integration of the workspace than the one the node resolved to.
		for _, senderID := range senderIDs {
			route, err := workspace.ResolveSenderRoute(emailProvider, integrationID, senderID, "")
			if err != nil {
				if pooled {
					return domain.NewValidationError(fmt.Sprintf("email node %s: sender_pool: %v", node.ID, err))
				}
				return domain.NewValidationError(fmt.Sprintf("email node %s: %v", node.ID, err))
			}
			if route.Blocked {
				if pooled {
					return domain.NewValidationError(fmt.Sprintf("email node %s: sender_pool: sender %s is on an integration that cannot send marketing email", node.ID, senderID))
				}
				return domain.NewValidationError(fmt.Sprintf("email node %s: sender %s is on an integration that cannot send marketing email", node.ID, senderID))
			}
		}
	}
	return nil
}

// SetEnrolMissed sets the repositories automations.enrolMissed works through. Without them the
// route answers that the feature is not set up.
func (s *AutomationService) SetEnrolMissed(repo domain.EnrolMissedRepository, runs domain.EnrolMissedRunRepository) {
	s.enrolRepo = repo
	s.enrolRuns = runs
}

// enrolMissedRunResult describes a run as the caller sees it.
func enrolMissedRunResult(task *domain.Task) *domain.EnrolMissedResult {
	result := &domain.EnrolMissedResult{TaskID: task.ID, Status: string(task.Status)}
	if task.State == nil {
		return result
	}
	result.Message = task.State.Message
	if state := task.State.EnrolMissed; state != nil {
		result.Control = state.Control
		result.OrderField = state.OrderField
		result.PerHour = state.PerHour
		result.Enrolled = state.Enrolled
		result.Refused = state.Refused
	}
	return result
}

// auditEnrolMissed puts the numbers of a run on the audit row of the call. Numbers only.
func auditEnrolMissed(ctx context.Context, req *domain.EnrolMissedRequest, result *domain.EnrolMissedResult) {
	audit := domain.AuditFromContext(ctx)
	audit.AddMetadata("action", req.Action)
	audit.AddMetadata("preview", req.Preview)
	if result.TaskID != "" {
		audit.AddMetadata("task_id", result.TaskID)
	}
	if result.OrderField != "" {
		audit.AddMetadata("order_field", result.OrderField)
	}
	if result.PerHour > 0 {
		audit.AddMetadata("per_hour", result.PerHour)
	}
	if c := result.Counts; c != nil {
		audit.AddMetadata("would_enter", c.WouldEnter)
		audit.AddMetadata("already_in_flow", c.AlreadyInFlow)
		audit.AddMetadata("left_out_suppressed", c.LeftOut.Suppressed)
		audit.AddMetadata("left_out_self_excluded", c.LeftOut.SelfExcluded)
		audit.AddMetadata("left_out_disabled", c.LeftOut.Disabled)
		audit.AddMetadata("left_out_conditions_not_met", c.LeftOut.ConditionsNotMet)
	}
	if req.Action == domain.EnrolMissedActionStart && req.JoinedAfter != nil {
		audit.AddMetadata("joined_after", req.JoinedAfter.UTC().Format(time.RFC3339))
	}
}

// EnrolMissed enrols the people who joined a flow's list while it was paused: its trigger is
// dropped by Pause, so the ones who joined in between never entered, not even after a resume.
//
// start counts them and queues a paced background run; with Preview it only counts. pause,
// resume and stop steer the run, and status reads it.
func (s *AutomationService) EnrolMissed(ctx context.Context, req *domain.EnrolMissedRequest) (*domain.EnrolMissedResult, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate: %w", err)
	}
	if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeWrite) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceAutomations,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to automations required",
		)
	}
	if s.enrolRepo == nil || s.enrolRuns == nil {
		return nil, fmt.Errorf("enrolling missed members is not set up")
	}

	automation, err := s.repo.GetByID(ctx, req.WorkspaceID, req.AutomationID)
	if err != nil {
		return nil, fmt.Errorf("failed to get automation: %w", err)
	}

	var result *domain.EnrolMissedResult
	switch req.Action {
	case domain.EnrolMissedActionStart:
		result, err = s.startEnrolMissed(ctx, req, automation)
	case domain.EnrolMissedActionStatus:
		result, err = s.enrolMissedStatus(ctx, req, automation)
	default:
		result, err = s.steerEnrolMissed(ctx, req)
	}
	if err != nil {
		return nil, err
	}
	auditEnrolMissed(ctx, req, result)
	return result, nil
}

func (s *AutomationService) startEnrolMissed(ctx context.Context, req *domain.EnrolMissedRequest, automation *domain.Automation) (*domain.EnrolMissedResult, error) {
	// automation_enroll_contact refuses to enrol into an automation that is not live, and the
	// run would only wait: say so now.
	if automation.Status != domain.AutomationStatusLive {
		return nil, &domain.EnrolMissedRefusedError{Message: "the automation must be live to enrol people into it"}
	}

	// Ordered by lifetime deposits when the workspace labels such a field; oldest member first
	// otherwise.
	orderField := domain.EnrolMissedOrderJoined
	workspace, err := s.workspaceRepo.GetByID(ctx, req.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace: %w", err)
	}
	if workspace != nil {
		if field := domain.FindLifetimeDepositsField(workspace.Settings.CustomFieldLabels); field != "" {
			orderField = field
		}
	}

	spec, err := EnrolMissedSpecFor(automation, "", *req.JoinedAfter, orderField)
	if err != nil {
		return nil, err
	}
	counts, err := s.enrolRepo.Count(ctx, req.WorkspaceID, spec)
	if err != nil {
		var conditionErr *domain.TriggerConditionError
		if errors.As(err, &conditionErr) {
			return nil, err
		}
		return nil, fmt.Errorf("failed to count the people to enrol: %w", err)
	}

	result := &domain.EnrolMissedResult{
		Preview:    req.Preview,
		OrderField: orderField,
		PerHour:    req.PerHour,
		Counts:     counts,
	}
	if req.Preview {
		return result, nil
	}
	if counts.WouldEnter == 0 {
		result.Message = "nobody to enrol"
		return result, nil
	}

	now := time.Now().UTC()
	task := &domain.Task{
		WorkspaceID:   req.WorkspaceID,
		Type:          domain.EnrolMissedTaskType,
		Status:        domain.TaskStatusPending,
		NextRunAfter:  &now,
		MaxRuntime:    50,
		MaxRetries:    3,
		RetryInterval: 60,
		State: &domain.TaskState{
			Message: "Enrolment queued",
			EnrolMissed: &domain.EnrolMissedState{
				AutomationID:      automation.ID,
				ListID:            spec.ListID,
				JoinedAfter:       req.JoinedAfter.UTC(),
				PerHour:           req.PerHour,
				OrderField:        orderField,
				WouldEnterAtStart: counts.WouldEnter,
			},
		},
	}
	existing, err := s.enrolRuns.Start(ctx, req.WorkspaceID, task)
	if err != nil {
		return nil, fmt.Errorf("failed to start the run: %w", err)
	}
	if existing != nil {
		return nil, &domain.EnrolMissedRunningError{TaskID: existing.ID}
	}
	result.TaskID = task.ID
	result.Status = string(task.Status)
	return result, nil
}

func (s *AutomationService) enrolMissedStatus(ctx context.Context, req *domain.EnrolMissedRequest, automation *domain.Automation) (*domain.EnrolMissedResult, error) {
	task, err := s.enrolRuns.Latest(ctx, req.WorkspaceID, req.AutomationID)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return &domain.EnrolMissedResult{Message: "no run for this automation"}, nil
	}
	result := enrolMissedRunResult(task)
	// What is left, from the data as it is now.
	if task.State != nil && task.State.EnrolMissed != nil && task.Status != domain.TaskStatusCompleted {
		state := task.State.EnrolMissed
		if spec, specErr := EnrolMissedSpecFor(automation, state.ListID, state.JoinedAfter, state.OrderField); specErr == nil {
			if counts, countErr := s.enrolRepo.Count(ctx, req.WorkspaceID, spec); countErr == nil {
				result.Counts = counts
			}
		}
	}
	return result, nil
}

func (s *AutomationService) steerEnrolMissed(ctx context.Context, req *domain.EnrolMissedRequest) (*domain.EnrolMissedResult, error) {
	task, err := s.enrolRuns.Latest(ctx, req.WorkspaceID, req.AutomationID)
	if err != nil {
		return nil, err
	}
	if task == nil || task.Status == domain.TaskStatusCompleted || task.Status == domain.TaskStatusFailed {
		return nil, &domain.EnrolMissedRefusedError{Message: "there is no run in progress for this automation"}
	}

	control := domain.EnrolMissedControlRun
	switch req.Action {
	case domain.EnrolMissedActionPause:
		control = domain.EnrolMissedControlPause
	case domain.EnrolMissedActionStop:
		control = domain.EnrolMissedControlStop
	}
	found, err := s.enrolRuns.SetControl(ctx, req.WorkspaceID, task.ID, control)
	if err != nil {
		return nil, fmt.Errorf("failed to %s the run: %w", req.Action, err)
	}
	if !found {
		return nil, &domain.EnrolMissedRefusedError{Message: "there is no run in progress for this automation"}
	}
	result := enrolMissedRunResult(task)
	result.Control = control
	return result, nil
}
