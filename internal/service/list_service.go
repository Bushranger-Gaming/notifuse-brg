package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/addresscheck"
	"github.com/Notifuse/notifuse/pkg/cache"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/google/uuid"
)

type ListService struct {
	repo               domain.ListRepository
	workspaceRepo      domain.WorkspaceRepository
	contactListRepo    domain.ContactListRepository
	contactRepo        domain.ContactRepository
	messageHistoryRepo domain.MessageHistoryRepository
	authService        domain.AuthService
	emailService       domain.EmailServiceInterface
	logger             logger.Logger
	apiEndpoint        string
	blogCache          cache.Cache
	// addressCheck checks the address of every subscription. Injected by SetAddressCheck, kept
	// out of the constructor so its many callers do not churn; the app always wires it, and a
	// service without one (a test harness) subscribes without a check.
	addressCheck AddressChecker
}

// SetAddressCheck wires the address check of lists.subscribe.
func (s *ListService) SetAddressCheck(checker AddressChecker) {
	s.addressCheck = checker
}

func NewListService(repo domain.ListRepository, workspaceRepo domain.WorkspaceRepository, contactListRepo domain.ContactListRepository, contactRepo domain.ContactRepository, messageHistoryRepo domain.MessageHistoryRepository, authService domain.AuthService, emailService domain.EmailServiceInterface, logger logger.Logger, apiEndpoint string, blogCache cache.Cache) *ListService {
	return &ListService{
		repo:               repo,
		workspaceRepo:      workspaceRepo,
		contactListRepo:    contactListRepo,
		contactRepo:        contactRepo,
		messageHistoryRepo: messageHistoryRepo,
		authService:        authService,
		emailService:       emailService,
		logger:             logger,
		apiEndpoint:        apiEndpoint,
		blogCache:          blogCache,
	}
}

func (s *ListService) CreateList(ctx context.Context, workspaceID string, list *domain.List) error {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for writing lists
	if !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeWrite) {
		return domain.NewPermissionError(
			domain.PermissionResourceLists,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to lists required",
		)
	}

	now := time.Now().UTC()
	list.CreatedAt = now
	list.UpdatedAt = now

	if err := list.Validate(); err != nil {
		return fmt.Errorf("invalid list: %w", err)
	}

	if err := s.repo.CreateList(ctx, workspaceID, list); err != nil {
		s.logger.WithField("list_id", list.ID).Error(fmt.Sprintf("Failed to create list: %v", err))
		return fmt.Errorf("failed to create list: %w", err)
	}

	// Clear blog cache since public lists may be displayed on blog pages
	s.blogCache.Clear()

	return nil
}

func (s *ListService) GetListByID(ctx context.Context, workspaceID string, id string) (*domain.List, error) {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for reading lists
	if !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceLists,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to lists required",
		)
	}

	list, err := s.repo.GetListByID(ctx, workspaceID, id)
	if err != nil {
		if _, ok := err.(*domain.ErrListNotFound); ok {
			return nil, err
		}
		s.logger.WithField("list_id", id).Error(fmt.Sprintf("Failed to get list: %v", err))
		return nil, fmt.Errorf("failed to get list: %w", err)
	}

	return list, nil
}

// GetListNameByID reads a list's id and name through the repository, with no
// workspace user authenticated: its caller is a public surface reached through a
// signed link (the notification center naming the private list an unsubscribe
// link is about), where there is no console session to authenticate. Only the id
// and name are returned - nothing else about a private list is the link holder's
// to see.
func (s *ListService) GetListNameByID(ctx context.Context, workspaceID string, id string) (*domain.List, error) {
	list, err := s.repo.GetListByID(ctx, workspaceID, id)
	if err != nil {
		if _, ok := err.(*domain.ErrListNotFound); ok {
			return nil, err
		}
		s.logger.WithField("list_id", id).Error(fmt.Sprintf("Failed to get list: %v", err))
		return nil, fmt.Errorf("failed to get list: %w", err)
	}
	return &domain.List{ID: list.ID, Name: list.Name}, nil
}

func (s *ListService) GetLists(ctx context.Context, workspaceID string) ([]*domain.List, error) {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for reading lists
	if !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceLists,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to lists required",
		)
	}

	lists, err := s.repo.GetLists(ctx, workspaceID)
	if err != nil {
		s.logger.Error(fmt.Sprintf("Failed to get lists: %v", err))
		return nil, fmt.Errorf("failed to get lists: %w", err)
	}

	return lists, nil
}

func (s *ListService) UpdateList(ctx context.Context, workspaceID string, list *domain.List) error {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for writing lists
	if !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeWrite) {
		return domain.NewPermissionError(
			domain.PermissionResourceLists,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to lists required",
		)
	}

	list.UpdatedAt = time.Now().UTC()

	// The category and the tags are patch keys: an update body that named neither keeps
	// what is stored, so a console edit of is_public (or an API client that never heard
	// of them) cannot wipe the list's grouping. The stored row is only read when one of
	// them was left out.
	if !list.CategorySpecified() || !list.TagsSpecified() {
		stored, err := s.repo.GetListByID(ctx, workspaceID, list.ID)
		if err != nil {
			if _, ok := err.(*domain.ErrListNotFound); ok {
				return err
			}
			s.logger.WithField("list_id", list.ID).Error(fmt.Sprintf("Failed to get list: %v", err))
			return fmt.Errorf("failed to get list: %w", err)
		}
		if !list.CategorySpecified() {
			list.Category = stored.Category
		}
		if !list.TagsSpecified() {
			list.Tags = stored.Tags
		}
	}

	if err := list.Validate(); err != nil {
		return fmt.Errorf("invalid list: %w", err)
	}

	if err := s.repo.UpdateList(ctx, workspaceID, list); err != nil {
		s.logger.WithField("list_id", list.ID).Error(fmt.Sprintf("Failed to update list: %v", err))
		return fmt.Errorf("failed to update list: %w", err)
	}

	// Clear blog cache since public lists may be displayed on blog pages
	s.blogCache.Clear()

	return nil
}

func (s *ListService) DeleteList(ctx context.Context, workspaceID string, id string) error {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for writing lists
	if !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeWrite) {
		return domain.NewPermissionError(
			domain.PermissionResourceLists,
			domain.PermissionTypeWrite,
			"Insufficient permissions: write access to lists required",
		)
	}

	if err := s.repo.DeleteList(ctx, workspaceID, id); err != nil {
		// Live automations use the list: a refusal, not a failure, so it is not logged as one.
		var inUse *domain.ErrListInUse
		if errors.As(err, &inUse) {
			// Write access to lists does not let the caller see automations, so only one who
			// may read them is told which: anyone else is told how many.
			if !userWorkspace.HasPermission(domain.PermissionResourceAutomations, domain.PermissionTypeRead) {
				err = inUse.WithoutAutomations()
			}
			return fmt.Errorf("failed to delete list: %w", err)
		}
		s.logger.WithField("list_id", id).Error(fmt.Sprintf("Failed to delete list: %v", err))
		return fmt.Errorf("failed to delete list: %w", err)
	}

	// Clear blog cache since public lists may be displayed on blog pages
	s.blogCache.Clear()

	return nil
}

func (s *ListService) GetListStats(ctx context.Context, workspaceID string, id string) (*domain.ListStats, error) {
	var err error
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}

	// Check permission for reading lists
	if !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeRead) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceLists,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to lists required",
		)
	}

	stats, err := s.repo.GetListStats(ctx, workspaceID, id)
	if err != nil {
		return nil, fmt.Errorf("failed to get list stats: %w", err)
	}

	return stats, nil
}

// SubscribeToLists satisfies domain.ListService for the callers that only need to
// know whether the subscription succeeded — workspace onboarding and the demo seeder
// discard the memberships. It runs no address check (see SubscribeToListsWithResults).
func (s *ListService) SubscribeToLists(ctx context.Context, payload *domain.SubscribeToListsRequest, hasBearerToken bool) error {
	_, err := s.SubscribeToListsWithResults(ctx, payload, hasBearerToken)
	return err
}

// membershipResult copies a membership row for the subscribe response. A copy
// because the rows reported come from two places — the struct just written and the
// row read before it — and neither should be aliased into a slice that outlives the
// loop iteration. list_name is filled from the list being processed: contact_lists
// has no name column, so a stored row read by (email, list_id) carries none.
func membershipResult(contactList *domain.ContactList, listName string) *domain.ContactList {
	result := *contactList
	result.ListName = listName
	return &result
}

// SubscribeToListsWithResults subscribes a contact to lists and reports the
// membership each request left behind.
//
// The resulting status is the part a caller cannot predict: a list in double
// opt-in lands an unauthenticated subscriber on 'pending', a contact who had
// unsubscribed is forced back through double opt-in whatever the list's setting,
// and a bounced or complained address is refused outright, both even once the
// contact was removed from the list. A caller told only
// that the request succeeded cannot tell any of those apart from a contact who is
// now reachable.
//
// Every requested list gets exactly one entry, including the paths that write
// nothing — being already active, or bounced, is an outcome the caller has to be
// able to read.
//
// request can come from 3 different sources:
// 1. API
// 2. Frontend (authenticated with email and email_hmac)
// 3. Frontend (unauthenticated with email)
//
// It runs no address check: workspace onboarding and the demo seeder call it, and neither
// should be held up by DNS or refused an address the operator typed into their own workspace.
// The authenticated lists.subscribe endpoint and the public subscribe form call
// SubscribeToListsChecked.
func (s *ListService) SubscribeToListsWithResults(ctx context.Context, payload *domain.SubscribeToListsRequest, hasBearerToken bool) ([]*domain.ContactList, error) {
	result, err := s.subscribe(ctx, payload, hasBearerToken, false, domain.EmailCheckEnforce)
	if err != nil {
		return nil, err
	}
	return result.ContactLists, nil
}

// SubscribeToListsChecked is SubscribeToListsWithResults behind the address check, for the
// authenticated lists.subscribe endpoint and the public subscribe form (which refuses the
// address with one generic sentence and never passes a mode). An address the check calls invalid subscribes to
// nothing and comes back as one rejected row (the request is still a success: the caller reads
// the answer), unless the mode is EmailCheckMarkOnly, which stores the contact marked invalid and
// subscribes it to nothing. Nothing is written for a rejected address: no contact, no
// membership, no double opt-in email.
//
// A disposable address used to be dropped in SubscribeToListsWithResults by looking up the whole
// address in a list of domains, which never matched; the check's disposable rule, which looks up
// the domain, replaces that.
func (s *ListService) SubscribeToListsChecked(ctx context.Context, payload *domain.SubscribeToListsRequest, hasBearerToken bool, mode ...domain.EmailCheckMode) (*domain.SubscribeToListsResult, error) {
	return s.subscribe(ctx, payload, hasBearerToken, true, firstEmailCheckMode(mode))
}

// subscribe is the subscription flow of both entry points; withCheck says whether the address
// check runs.
func (s *ListService) subscribe(ctx context.Context, payload *domain.SubscribeToListsRequest, hasBearerToken bool, withCheck bool, checkMode domain.EmailCheckMode) (*domain.SubscribeToListsResult, error) {
	var err error

	workspace, err := s.workspaceRepo.GetByID(ctx, payload.WorkspaceID)
	if err != nil {
		s.logger.Error(fmt.Sprintf("Failed to get workspace: %v", err))
		return nil, fmt.Errorf("failed to get workspace: %w", err)
	}

	isAuthenticated := false

	var userWorkspace *domain.UserWorkspace

	if hasBearerToken {
		var user *domain.User
		ctx, user, userWorkspace, err = s.authService.AuthenticateUserForWorkspace(ctx, workspace.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to authenticate user: %w", err)
		}

		// Check permission for writing lists
		if !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeWrite) {
			return nil, domain.NewPermissionError(
				domain.PermissionResourceLists,
				domain.PermissionTypeWrite,
				"Insufficient permissions: write access to lists required",
			)
		}

		isAuthenticated = true

		// An authenticated caller's tracking consent is recorded with its own
		// source and date when it gives them.
		payload.Contact.DefaultTrackingConsentSource(domain.TrackingConsentSourceForUser(user))
	} else {
		// A public form or a signed link: the server labels the consent change and
		// dates it now, so the caller can neither name another source nor backdate it.
		payload.Contact.ImposeTrackingConsentSource(domain.TrackingConsentSourceSubscribeForm)
	}

	if !hasBearerToken && payload.Contact.EmailHMAC != "" {

		secretKey := workspace.Settings.SecretKey
		if !domain.VerifyEmailHMAC(payload.Contact.Email, payload.Contact.EmailHMAC, secretKey) {
			return nil, fmt.Errorf("invalid email verification")
		}

		isAuthenticated = true
	}

	// The address check, once the caller is known to be allowed and before anything is written.
	var check *addresscheck.Result
	// The request type lets an address that is not an address through to here, so that the check
	// names it (reason `syntax`). With no check wired, or should the check let it through, it is
	// refused here as a malformed request is.
	var formatErr error
	if withCheck {
		formatErr = payload.Contact.Validate()
		if formatErr != nil && !(s.addressCheck != nil && errors.Is(formatErr, domain.ErrInvalidEmailFormat)) {
			return nil, fmt.Errorf("invalid contact: %w", formatErr)
		}
	}
	if withCheck && s.addressCheck != nil {
		results, checkErr := s.addressCheck.CheckEmails(ctx, workspace.ID, []string{payload.Contact.Email})
		if checkErr != nil {
			s.logger.Error(fmt.Sprintf("Address check failed: %v", checkErr))
			return nil, fmt.Errorf("failed to check the email address: %w", checkErr)
		}
		check = &results[0]
		if check.Invalid() && (checkMode == domain.EmailCheckEnforce || check.ReasonCode == addresscheck.ReasonSyntax) {
			return &domain.SubscribeToListsResult{
				ContactLists: []*domain.ContactList{},
				Rejected:     []domain.RejectedContact{rejectedContact(1, *check)},
			}, nil
		}
		if formatErr != nil {
			return nil, fmt.Errorf("invalid contact: %w", formatErr)
		}
	}

	// if the contact is not authenticated we only allow inserting the contact to avoid public frontend injections
	canUpsert := true
	if !isAuthenticated {
		// check if the contact already exists
		if existingContact, _ := s.contactRepo.GetContactByEmail(ctx, workspace.ID, payload.Contact.Email); existingContact != nil {
			canUpsert = false
		}
	}

	if canUpsert {
		// upsert the contact; its check result is written in the same transaction
		if check != nil {
			_, err = s.contactRepo.UpsertContactChecked(ctx, workspace.ID, &payload.Contact, emailCheckWrite(*check, time.Now()))
		} else {
			_, err = s.contactRepo.UpsertContact(ctx, workspace.ID, &payload.Contact)
		}
		if err != nil {
			s.logger.WithField("email", payload.Contact.Email).Error(fmt.Sprintf("Failed to upsert contact: %v", err))
			return nil, fmt.Errorf("failed to upsert contact: %w", err)
		}
	}

	// An address imported as invalid (mark_only) is stored, marked, and subscribed to nothing.
	if check != nil && check.Invalid() {
		return &domain.SubscribeToListsResult{
			ContactLists: []*domain.ContactList{},
			Rejected:     []domain.RejectedContact{},
		}, nil
	}

	// get the lists
	lists, err := s.repo.GetLists(ctx, workspace.ID)
	if err != nil {
		s.logger.WithField("list_ids", payload.ListIDs).Error(fmt.Sprintf("Failed to get lists: %v", err))
		return nil, fmt.Errorf("failed to get lists: %w", err)
	}

	// One entry per requested list, in the order they were asked for.
	results := make([]*domain.ContactList, 0, len(payload.ListIDs))

	// get the list
	for _, listID := range payload.ListIDs {

		var list *domain.List
		for _, l := range lists {
			if l.ID == listID {
				list = l
				break
			}
		}

		if list == nil {
			s.logger.WithField("list_id", listID).Error("List not found")
			// Typed, so the handler can answer 404 and name the list. A Zap or a
			// script outliving the list it points at is the ordinary way here, and
			// an untyped error made that an unexplained 500.
			return nil, &domain.ErrListNotFound{Message: fmt.Sprintf("list %s not found", listID)}
		}

		// reject if the list is not public and the request is not authenticated
		// (authenticated = bearer token OR valid HMAC from notification center)
		if !list.IsPublic && !isAuthenticated {
			return nil, fmt.Errorf("list is not public")
		}

		// Check existing subscription status to prevent overwriting. A contact removed from
		// the list is read too: the removal ends their membership, not the opt-out, bounce or
		// complaint on their row, which the guards below must still see.
		existingCL, err := s.contactListRepo.GetContactListIncludingRemoved(ctx, workspace.ID, payload.Contact.Email, listID)
		if err != nil {
			if _, ok := err.(*domain.ErrContactListNotFound); !ok {
				return nil, fmt.Errorf("failed to check existing subscription: %w", err)
			}
			// Not found — proceed as new subscription
		}
		// Removed while active or pending: not on the list, and nothing on the row to keep,
		// so this is a new subscription
		if existingCL != nil && existingCL.DeletedAt != nil &&
			(existingCL.Status == domain.ContactListStatusActive || existingCL.Status == domain.ContactListStatusPending) {
			existingCL = nil
		}

		// The workspace decides who is on a private list. A link's signature lets its contact
		// confirm a double opt-in the workspace started, but never join a private list,
		// nor rejoin one they left.
		if !list.IsPublic && !hasBearerToken &&
			(existingCL == nil || existingCL.Status == domain.ContactListStatusUnsubscribed) {
			return nil, fmt.Errorf("list is not public")
		}

		skipDBWrite := false
		forceDoubleOptin := false

		if existingCL != nil {
			switch existingCL.Status {
			case domain.ContactListStatusActive:
				// Idempotent no-op — already subscribed. Still reported: "already
				// active" is the outcome of this subscribe, and a caller that only
				// saw success would have no way to tell it apart from a new one.
				results = append(results, membershipResult(existingCL, list.Name))
				continue
			case domain.ContactListStatusPending:
				if !isAuthenticated {
					// Anonymous re-submit of the subscribe form:
					// skip DB write and resend DOI email below.
					skipDBWrite = true
				}
				// Authenticated request (valid email_hmac) is the confirmation-link click:
				// fall through so the upsert below transitions Pending → Active and the
				// DOI email logic is NOT re-triggered. (Issue #313)
			case domain.ContactListStatusBounced, domain.ContactListStatusComplained:
				// Hard block — do not send email to bounced/complained addresses.
				// Reported too, so the refusal is visible rather than silent: this
				// is the one path where a "successful" subscribe leaves the contact
				// permanently unmailable on that list.
				results = append(results, membershipResult(existingCL, list.Name))
				continue
			case domain.ContactListStatusUnsubscribed:
				// Allow re-subscribe — force double opt-in for compliance
				forceDoubleOptin = true
			}
		}

		contactList := &domain.ContactList{
			Email:     payload.Contact.Email,
			ListID:    listID,
			ListName:  list.Name,
			Status:    domain.ContactListStatusActive,
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		}

		// if the list is double optin and the contact is not authenticated, set the status to pending
		// also force double optin for re-subscribing contacts (compliance requirement)
		if (list.IsDoubleOptin && !isAuthenticated) || forceDoubleOptin {
			contactList.Status = domain.ContactListStatusPending
		}

		if !skipDBWrite {
			// Subscribe to the list
			err = s.contactListRepo.AddContactToList(ctx, workspace.ID, contactList)
			if err != nil {
				// codecov:ignore:start
				s.logger.WithField("email", contactList.Email).
					WithField("list_id", contactList.ListID).
					Error(fmt.Sprintf("Failed to subscribe to list: %v", err))
				// codecov:ignore:end
				return nil, fmt.Errorf("failed to subscribe to list: %w", err)
			}
		}

		// For pending resend: ensure status is pending so DOI email logic fires
		if skipDBWrite {
			contactList.Status = domain.ContactListStatusPending
		}

		// A pending resend wrote nothing, so the stored row — not the struct
		// assembled above, whose timestamps are this instant — is what the caller
		// should be told about.
		stored := contactList
		if skipDBWrite {
			stored = existingCL
		}
		results = append(results, membershipResult(stored, list.Name))

		marketingEmailProvider, integrationID, err := workspace.GetEmailProviderWithIntegrationID(true)
		if err != nil {
			s.logger.WithField("workspace_id", workspace.ID).Error(fmt.Sprintf("Failed to get marketing email provider: %v", err))
			return nil, fmt.Errorf("failed to get marketing email provider: %w", err)
		}

		// if the marketing email provider is not set, we don't need to send the welcome email
		if marketingEmailProvider == nil {
			continue
		}

		// get contact
		contact, err := s.contactRepo.GetContactByEmail(ctx, workspace.ID, contactList.Email)
		if err != nil {
			s.logger.WithField("email", contactList.Email).Error(fmt.Sprintf("Failed to get contact: %v", err))
			return nil, fmt.Errorf("failed to get contact: %w", err)
		}

		messageID := uuid.New().String()

		// Resolve the tracking/base endpoint: custom endpoint if set, else the API endpoint.
		endpoint := workspace.Settings.ResolveEndpoint(s.apiEndpoint)

		// The recipient's consent applies here like on any marketing send.
		// utm_content carries the message ID, an identifier of this recipient on
		// the landing page, so it is left empty (the template ID is used then)
		// when their clicks are not tracked.
		decision := domain.ResolveEmailTracking(workspace.Settings.TrackingPolicy(), contact, "")
		utmContent := messageID
		if !decision.Clicks {
			utmContent = ""
		}
		trackingSettings := notifuse_mjml.TrackingSettings{
			Endpoint:    endpoint,
			UTMSource:   workspace.Settings.WebsiteURL,
			UTMMedium:   "email",
			UTMCampaign: list.Name,
			UTMContent:  utmContent,
			WorkspaceID: workspace.ID,
			MessageID:   messageID,
		}
		decision.Apply(&trackingSettings)

		req := domain.TemplateDataRequest{
			WorkspaceID:         workspace.ID,
			WorkspaceSecretKey:  workspace.Settings.SecretKey,
			WorkspaceWebsiteURL: workspace.Settings.WebsiteURL,
			ContactWithList: domain.ContactWithList{
				Contact:  contact,
				ListID:   listID,
				ListName: list.Name,
			},
			MessageID:        messageID,
			TrackingSettings: trackingSettings,
			Broadcast:        nil,
		}
		templateData, err := domain.BuildTemplateData(req)

		if err != nil {
			s.logger.WithField("email", contactList.Email).Error(fmt.Sprintf("Failed to build template data: %v", err))
			return nil, fmt.Errorf("failed to build template data: %w", err)
		}

		// double optin
		if contactList.Status == domain.ContactListStatusPending && list.DoubleOptInTemplate != nil {

			// The marketing integration is switched off: nothing leaves through it, the
			// confirmation email included. The membership stays pending, so subscribing again
			// once it is back on sends the email. The switch's reason is the team's and is
			// logged, not answered: this route is called by the sign-up forms.
			if integration := workspace.GetIntegrationByID(integrationID); integration != nil && !integration.SendingEnabled() {
				s.logger.WithField("workspace_id", workspace.ID).WithField("integration_id", integrationID).
					Warn("Sign-up confirmation email not sent: " + integration.SwitchedOffMessage())
				return nil, fmt.Errorf("failed to send double optin email: the email integration is switched off")
			}

			request := domain.SendEmailRequest{
				WorkspaceID:      workspace.ID,
				IntegrationID:    integrationID,
				MessageID:        messageID,
				ExternalID:       nil,
				Contact:          contact,
				TemplateConfig:   domain.ChannelTemplate{TemplateID: list.DoubleOptInTemplate.ID},
				MessageData:      domain.MessageData{Data: templateData},
				TrackingSettings: trackingSettings,
				EmailProvider:    marketingEmailProvider,
				EmailOptions:     domain.EmailOptions{},
			}
			err = s.emailService.SendEmailForTemplate(ctx, request)

			if err != nil {
				s.logger.WithField("email", contactList.Email).Error(fmt.Sprintf("Failed to send double optin email: %v", err))
				return nil, fmt.Errorf("failed to send double optin email: %w", err)
			}
		}
	}

	return &domain.SubscribeToListsResult{ContactLists: results, Rejected: []domain.RejectedContact{}}, nil
}

// this method is used to unsubscribe a contact from a list
// request can come from 2 different sources:
// 1. API
// 2. Frontend (authenticated with email and email_hmac)
func (s *ListService) UnsubscribeFromLists(ctx context.Context, payload *domain.UnsubscribeFromListsRequest, hasBearerToken bool) error {
	var err error

	workspace, err := s.workspaceRepo.GetByID(ctx, payload.WorkspaceID)
	if err != nil {
		s.logger.Error(fmt.Sprintf("Failed to get workspace: %v", err))
		return fmt.Errorf("failed to get workspace: %w", err)
	}

	var userWorkspace *domain.UserWorkspace
	if hasBearerToken {
		ctx, _, userWorkspace, err = s.authService.AuthenticateUserForWorkspace(ctx, workspace.ID)
		if err != nil {
			return fmt.Errorf("failed to authenticate user: %w", err)
		}

		// Check permission for writing lists
		if !userWorkspace.HasPermission(domain.PermissionResourceLists, domain.PermissionTypeWrite) {
			return domain.NewPermissionError(
				domain.PermissionResourceLists,
				domain.PermissionTypeWrite,
				"Insufficient permissions: write access to lists required",
			)
		}
	} else if payload.UnsubscribeToken != "" {
		// New unsubscribe links carry the list-scoped token instead of the email
		// HMAC. It authorizes exactly one list - the one it signs - so anything
		// wider is refused outright rather than narrowed: a token must never end
		// every subscription, nor reach a second list.
		if payload.EmailHMAC != "" {
			return fmt.Errorf("invalid unsubscribe token")
		}
		if payload.All {
			return fmt.Errorf("invalid unsubscribe token")
		}
		if len(payload.ListIDs) != 1 {
			return fmt.Errorf("invalid unsubscribe token")
		}

		secretKey := workspace.Settings.SecretKey
		if !domain.VerifyUnsubscribeToken(secretKey, payload.Email, payload.ListIDs[0], payload.UnsubscribeToken) {
			return fmt.Errorf("invalid unsubscribe token")
		}
	} else {
		// verify contact hmac
		if payload.EmailHMAC == "" {
			return fmt.Errorf("email_hmac is required")
		}

		secretKey := workspace.Settings.SecretKey
		if !domain.VerifyEmailHMAC(payload.Email, payload.EmailHMAC, secretKey) {
			return fmt.Errorf("invalid email verification")
		}
	}

	// get the lists
	lists, err := s.repo.GetLists(ctx, workspace.ID)
	if err != nil {
		s.logger.WithField("list_ids", payload.ListIDs).Error(fmt.Sprintf("Failed to get lists: %v", err))
		return fmt.Errorf("failed to get lists: %w", err)
	}

	// An unsubscribe-all link names no list: the server finds the contact's own
	// subscriptions, so the request never has to carry - never learns - their ids.
	listIDs := payload.ListIDs
	if payload.All {
		listIDs, err = s.subscribedListIDs(ctx, workspace.ID, payload.Email)
		if err != nil {
			return err
		}
	}

	// Process each list for unsubscription
	recorded := false
	for _, listID := range listIDs {
		var list *domain.List
		for _, l := range lists {
			if l.ID == listID {
				list = l
				break
			}
		}

		// A list that doesn't exist, such as one deleted after its email went out, has no
		// subscription left to end. Answering with an error would only make the recipient's
		// mail provider retry.
		if list == nil {
			s.logger.WithField("list_id", listID).Warn("Unsubscribe skipped: list not found or deleted")
			continue
		}

		var listRecorded bool
		listRecorded, err = s.unsubscribeFromList(ctx, workspace.ID, payload.Email, listID, payload.MessageID)
		if err != nil {
			s.logger.WithField("email", payload.Email).
				WithField("list_id", listID).
				Error(fmt.Sprintf("Failed to unsubscribe from list: %v", err))
			return fmt.Errorf("failed to unsubscribe from list: %w", err)
		}
		recorded = recorded || listRecorded
	}

	// Update message history with unsubscribe event if MessageID is provided
	// This enables broadcast statistics to track unsubscribes via notification center.
	// Only once one of the lists holds the opt-out, or kept a complaint in its
	// place: a link that recorded nothing, such as one for a deleted list, or for a list the
	// contact has no row on and the email was not sent for, leaves the email as it was. A
	// message whose address an erasure redacted is left unmarked by SetStatusesIfNotSet
	// itself, as marking it would fire an email.unsubscribed webhook with the redacted
	// address.
	if payload.MessageID != "" && recorded {
		now := time.Now()
		updates := []domain.MessageEventUpdate{
			{
				ID:        payload.MessageID,
				Event:     domain.MessageEventUnsubscribed,
				Timestamp: now,
			},
		}
		if err := s.messageHistoryRepo.SetStatusesIfNotSet(ctx, workspace.ID, updates); err != nil {
			// Log but don't fail - the contact is already unsubscribed
			// Message history update is for analytics only
			s.logger.WithField("message_id", payload.MessageID).
				Warn(fmt.Sprintf("Failed to update message history for unsubscribe: %v", err))
		}
	}

	return nil
}

// UnsubscribeFromMessageList records an opt-out an email provider reported for an email,
// such as Mailjet's "unsub" event, on listID, the list the caller found for the email. The
// rules are those of the email's own unsubscribe link: nothing is recorded for a deleted
// list, and the rest is unsubscribeFromList. Marking the email unsubscribed is left to the
// caller.
func (s *ListService) UnsubscribeFromMessageList(ctx context.Context, workspaceID, email, listID, messageID string) error {
	if _, err := s.repo.GetListByID(ctx, workspaceID, listID); err != nil {
		var notFound *domain.ErrListNotFound
		if errors.As(err, &notFound) {
			s.logger.WithField("list_id", listID).Warn("List opt-out skipped: list not found or deleted")
			return nil
		}
		return fmt.Errorf("failed to get list: %w", err)
	}
	_, err := s.unsubscribeFromList(ctx, workspaceID, email, listID, messageID)
	return err
}

// subscribedListIDs names the lists a contact currently has a row on, for an
// unsubscribe request that names none of them (UnsubscribeFromListsRequest.All).
// Rows removed from a list are skipped: removal already ended that membership, so
// there is nothing left to opt out of. A link that outlived its contact - deleted on
// request, for instance - has nothing to end either, and answers empty rather than
// storing the address again.
func (s *ListService) subscribedListIDs(ctx context.Context, workspaceID, email string) ([]string, error) {
	contact, err := s.contactRepo.GetContactByEmail(ctx, workspaceID, email)
	if err != nil {
		if errors.Is(err, domain.ErrContactNotFound) {
			s.logger.WithField("email", email).Info("Unsubscribe all skipped: contact no longer exists")
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get contact: %w", err)
	}

	listIDs := make([]string, 0, len(contact.ContactLists))
	for _, row := range contact.ContactLists {
		if row.DeletedAt == nil {
			listIDs = append(listIDs, row.ListID)
		}
	}
	return listIDs, nil
}

// unsubscribeFromList records a contact's opt-out from one list and reports whether it
// recorded anything. messageID is the email the request came from.
func (s *ListService) unsubscribeFromList(ctx context.Context, workspaceID, email, listID, messageID string) (bool, error) {
	// A complained row is kept: its status says more than an opt-out. People who report spam
	// often unsubscribe too, and overwriting would turn the complaint into a plain
	// "unsubscribed", which a broadcast set to include unsubscribed contacts mails again. A
	// bounced row takes the opt-out: the bounce says the address did not work, not that the
	// person wants the mail, and an opt-out that was not kept is one a later lift of the block
	// would undo. The address stays blocked (email_suppressions is not touched), so nothing is
	// mailed to it either way. The update keeps a complaint in its own WHERE, so one saved
	// while this request runs is kept too. A contact removed from the list stays removed: an
	// unsubscribe link from an email sent before the removal must not put them back on the list.
	updated, err := s.contactListRepo.MarkContactListUnsubscribed(ctx, workspaceID, email, listID)
	if err != nil || updated {
		return updated, err
	}

	// Nothing updated: either the row is complained and was kept, or the contact has no row on
	// the list. A row in any other status was written after the update ran, by a subscribe or
	// an import, by a bounce or by clearing one, and takes the opt-out.
	row, err := s.contactListRepo.GetContactListIncludingRemoved(ctx, workspaceID, email, listID)
	if err == nil {
		if row.Status == domain.ContactListStatusComplained {
			return true, nil
		}
		return s.contactListRepo.MarkContactListUnsubscribed(ctx, workspaceID, email, listID)
	}
	var notOnList *domain.ErrContactListNotFound
	if !errors.As(err, &notOnList) {
		return false, err
	}

	// No row on the list: automations email contacts who aren't on their list, and those
	// emails carry the list's unsubscribe links. Nothing is written for a contact that no
	// longer exists, so a link from before an erasure can't store the address again.
	if _, err := s.contactRepo.GetContactByEmail(ctx, workspaceID, email); err != nil {
		if errors.Is(err, domain.ErrContactNotFound) {
			s.logger.WithField("list_id", listID).Info("Unsubscribe skipped: contact no longer exists")
			return false, nil
		}
		return false, fmt.Errorf("failed to get contact: %w", err)
	}

	// The link's signature covers the address, not the list, so the list must be the one
	// the email was sent for. Otherwise any link could put its contact on any list,
	// private ones included, which the preferences page would then show by name.
	sent := false
	if messageID != "" {
		sent, err = s.messageHistoryRepo.WasSentForList(ctx, workspaceID, messageID, email, listID)
		if err != nil {
			return false, err
		}
	}
	if !sent {
		s.logger.WithField("list_id", listID).WithField("message_id", messageID).
			Warn("Unsubscribe skipped: the email was not sent for this list")
		return false, nil
	}

	// AddContactToList never overwrites a bounced or complained row, and a bounce can create
	// that row between the read above and this insert (it adds one for a non-member). So the
	// opt-out is written once more: it takes a bounced row and leaves a complained one.
	err = s.contactListRepo.AddContactToList(ctx, workspaceID, &domain.ContactList{
		Email:  email,
		ListID: listID,
		Status: domain.ContactListStatusUnsubscribed,
	})
	if err != nil {
		return false, err
	}
	if _, err := s.contactListRepo.MarkContactListUnsubscribed(ctx, workspaceID, email, listID); err != nil {
		return false, err
	}
	return true, nil
}
