package broadcast

import (
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"math/big"
	mrand "math/rand/v2"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/google/uuid"
)

// queueMessageSender implements the MessageSender interface by enqueueing to the email queue
// instead of sending directly. This allows rate limiting to be handled by the queue workers
// and provides a unified queue for both broadcasts and automations.
type queueMessageSender struct {
	queueRepo          domain.EmailQueueRepository
	broadcastRepo      domain.BroadcastRepository
	messageHistoryRepo domain.MessageHistoryRepository
	templateRepo       domain.TemplateRepository
	dataFeedFetcher    DataFeedFetcher
	logger             logger.Logger
	config             *Config
	apiEndpoint        string

	// senderDomainRepo is optional; when set, a sender pool leaves out the senders whose sender
	// domain is held (domain.SenderDomainHeld) and shares their volume among the rest, the way
	// the pool pick of an automation does. Without it a pool is what it always was. Injected by
	// the factory (SetSenderDomainRepo).
	senderDomainRepo domain.SenderDomainRepository

	// sendDecisionShadow is optional; when set, and the workspace's comparison of the send decision is on, a sender pool tells it
	// which senders it found free and which not (poolShadow). It changes nothing the pool does. Injected by the factory.
	sendDecisionShadow domain.SendDecisionPoolShadow

	// blockedSenderWarned keeps the warning about a sender that cannot send marketing email to
	// once per broadcast, template and sender instead of once per recipient
	blockedSenderWarned logger.Once

	// randIntn returns a random number from 0 to n-1, for the random mode of a sender pool
	randIntn func(n int) int

	// positionRetryDelay is how long a batch waits before it reads the position of a sequential
	// sender pool again after a failed read; it triples after each failure
	positionRetryDelay time.Duration
}

// NewQueueMessageSender creates a new message sender that enqueues to the email queue
func NewQueueMessageSender(
	queueRepo domain.EmailQueueRepository,
	broadcastRepo domain.BroadcastRepository,
	messageHistoryRepo domain.MessageHistoryRepository,
	templateRepo domain.TemplateRepository,
	dataFeedFetcher DataFeedFetcher,
	logger logger.Logger,
	config *Config,
	apiEndpoint string,
) MessageSender {
	if config == nil {
		config = DefaultConfig()
	}

	return &queueMessageSender{
		queueRepo:          queueRepo,
		broadcastRepo:      broadcastRepo,
		messageHistoryRepo: messageHistoryRepo,
		templateRepo:       templateRepo,
		dataFeedFetcher:    dataFeedFetcher,
		logger:             logger,
		config:             config,
		apiEndpoint:        apiEndpoint,
		randIntn:           mrand.IntN,
		positionRetryDelay: senderPoolPositionRetryDelay,
	}
}

// singleSendAttempts is how many times SendToRecipient builds an email again when another writer
// took turns from its sender pool in between: it takes its turn from the position it read, and the
// turn is stored with the email, so a pool that has moved on is read again.
const singleSendAttempts = 3

// SendToRecipient enqueues a message for a single recipient. A turn taken from a sequential sender
// pool is stored in the transaction that queues the email, so an email that is not queued takes no turn.
func (s *queueMessageSender) SendToRecipient(
	ctx context.Context,
	workspaceID string,
	integrationID string,
	workspaceSecretKey string,
	endpoint string,
	decision domain.EmailTrackingDecision,
	webAnalytics *domain.WebAnalyticsSettings,
	broadcast *domain.Broadcast,
	messageID string,
	email string,
	template *domain.Template,
	data map[string]interface{},
	emailProvider *domain.EmailProvider,
	timeoutAt time.Time,
	contactLanguage string,
	workspaceDefaultLanguage string,
	senderRouter domain.SenderRouter,
) error {
	for attempt := 1; ; attempt++ {
		// The sender override is the one of the variation that carries the template, or the one its
		// sender pool picks for this recipient, with the turn that pick took
		var senderID string
		var turn *domain.SenderPoolMove
		if template != nil {
			var err error
			senderID, turn, err = s.poolSenderFor(ctx, workspaceID, integrationID, emailProvider, senderRouter, broadcast, template.ID, email)
			if err != nil {
				return NewBroadcastError(ErrCodeSendFailed, "failed to pick the sender of the sender pool", true, err)
			}
		}

		// Build the email payload
		entry, err := s.buildQueueEntry(ctx, workspaceID, integrationID, workspaceSecretKey, endpoint, decision, webAnalytics, broadcast, messageID, email, template, data, emailProvider, contactLanguage, workspaceDefaultLanguage, senderID, senderRouter)
		if err != nil {
			return err
		}

		// Enqueue the email, with its turn in the same transaction
		if turn != nil {
			err = s.queueRepo.EnqueueAdvancingSenderPools(ctx, workspaceID, []*domain.EmailQueueEntry{entry}, []domain.SenderPoolMove{*turn})
			if errors.Is(err, domain.ErrSenderPoolPositionMoved) && attempt < singleSendAttempts {
				continue
			}
		} else {
			err = s.queueRepo.Enqueue(ctx, workspaceID, []*domain.EmailQueueEntry{entry})
		}
		if err != nil {
			s.logger.WithFields(map[string]interface{}{
				"broadcast_id": broadcast.ID,
				"workspace_id": workspaceID,
				"recipient":    email,
				"error":        err.Error(),
			}).Error("Failed to enqueue email")
			return NewBroadcastError(ErrCodeSendFailed, "failed to enqueue email", true, err)
		}

		return nil
	}
}

// SendBatch enqueues messages for a batch of recipients
func (s *queueMessageSender) SendBatch(
	ctx context.Context,
	workspaceID string,
	integrationID string,
	workspaceSecretKey string,
	endpoint string,
	websiteURL string,
	trackingPolicy domain.EmailTrackingPolicy,
	webAnalytics *domain.WebAnalyticsSettings,
	broadcastID string,
	recipients []*domain.ContactWithList,
	templates map[string]*domain.Template,
	emailProvider *domain.EmailProvider,
	timeoutAt time.Time,
	workspaceDefaultLanguage string,
	senderRouter domain.SenderRouter,
) (sent int, failed int, err error) {
	if len(recipients) == 0 {
		return 0, 0, nil
	}

	// Get broadcast for context
	broadcast, err := s.broadcastRepo.GetBroadcast(ctx, workspaceID, broadcastID)
	if err != nil {
		return 0, len(recipients), fmt.Errorf("failed to get broadcast: %w", err)
	}

	// A variation whose sender is gone pauses the broadcast before anything is built or enqueued
	if err := checkVariationSenders(broadcast, emailProvider, integrationID, senderRouter); err != nil {
		s.logger.WithFields(map[string]interface{}{
			"broadcast_id": broadcastID,
			"workspace_id": workspaceID,
			"error":        err.Error(),
		}).Error("Variation sender not found, pausing broadcast")
		return 0, 0, err
	}

	// Build queue entries
	var entries []*domain.EmailQueueEntry
	var buildErrors int
	senderPools := s.newBatchSenderPools(workspaceID, integrationID, emailProvider, senderRouter, broadcast)

	for _, recipient := range recipients {
		// Check timeout
		if time.Now().After(timeoutAt) {
			s.logger.WithFields(map[string]interface{}{
				"broadcast_id": broadcastID,
				"workspace_id": workspaceID,
			}).Debug("Timeout reached during batch build")
			break
		}

		// Select template (for A/B testing, use first template or random selection)
		template := s.selectTemplate(templates, broadcast)
		if template == nil {
			buildErrors++
			continue
		}

		// The sender override is the one of the variation that carries the template, or the one its
		// sender pool picks for this recipient
		senderID, giveBackTurn, err := senderPools.senderFor(ctx, template.ID, recipient.Contact.Email)
		if err != nil {
			s.logger.WithFields(map[string]interface{}{
				"broadcast_id": broadcastID,
				"workspace_id": workspaceID,
				"error":        err.Error(),
			}).Error("Failed to pick the sender of the sender pool, pausing broadcast")
			// Nothing was enqueued (batch Enqueue happens after loop): the batch is re-processed on resume
			return 0, 0, fmt.Errorf("%w: %w", ErrBroadcastShouldPause, err)
		}

		// Generate message ID
		messageID := fmt.Sprintf("%s_%s", workspaceID, uuid.New().String())

		// Default utm_content on a per-recipient copy: the broadcast is shared
		// across recipients and A/B variants differ per recipient, so the shared
		// UTM parameters must never be mutated.
		var utmParams domain.UTMParameters
		if broadcast.UTMParameters != nil {
			utmParams = *broadcast.UTMParameters
		}
		if utmParams.Content == "" {
			utmParams.Content = template.ID
		}

		// Build tracking settings for BuildTemplateData. Deliberately no identity
		// token: BuildTemplateData reads the endpoint and the UTM fields and never
		// looks at IdentifyToken, and the settings the link rewriter sees are built
		// in buildQueueEntry below, which mints this recipient's own token there.
		// Minting a second one here would encrypt a live per-recipient credential
		// once more per contact in the batch loop and park it in a struct nothing
		// reads.
		//
		// The tracking decision is applied here, before BuildTemplateData (which
		// leaves tracking_opens_url empty when opens are not tracked), and the
		// same decision goes to the compiler in buildQueueEntry.
		decision := domain.ResolveEmailTracking(trackingPolicy, recipient.Contact, broadcast.TrackingMode)
		trackingSettings := notifuse_mjml.TrackingSettings{
			Endpoint:    endpoint,
			UTMSource:   utmParams.Source,
			UTMMedium:   utmParams.Medium,
			UTMCampaign: utmParams.Campaign,
			UTMContent:  utmParams.Content,
			UTMTerm:     utmParams.Term,
			WorkspaceID: workspaceID,
			MessageID:   messageID,
		}
		decision.Apply(&trackingSettings)

		// Build template data with all system variables (unsubscribe_url, notification_center_url, etc.)
		req := domain.TemplateDataRequest{
			WorkspaceID:         workspaceID,
			WorkspaceSecretKey:  workspaceSecretKey,
			WorkspaceWebsiteURL: websiteURL,
			ContactWithList:     *recipient,
			MessageID:           messageID,
			TrackingSettings:    trackingSettings,
			Broadcast:           broadcast,
		}
		data, err := domain.BuildTemplateData(req)
		if err != nil {
			s.logger.WithFields(map[string]interface{}{
				"broadcast_id": broadcastID,
				"workspace_id": workspaceID,
				"recipient":    recipient.Contact.Email,
				"error":        err.Error(),
			}).Warn("Failed to build template data")
			giveBackTurn()
			buildErrors++
			continue
		}

		// Fetch recipient feed if configured and enabled
		if broadcast.DataFeed != nil && broadcast.DataFeed.RecipientFeed != nil &&
			broadcast.DataFeed.RecipientFeed.Enabled && s.dataFeedFetcher != nil {

			payload := &domain.RecipientFeedRequestPayload{
				Contact:   domain.BuildRecipientFeedContact(recipient.Contact),
				List:      domain.RecipientFeedList{ID: recipient.ListID, Name: recipient.ListName},
				Broadcast: domain.RecipientFeedBroadcast{ID: broadcast.ID, Name: broadcast.Name},
				Workspace: domain.RecipientFeedWorkspace{ID: workspaceID},
			}

			feedData, feedErr := s.dataFeedFetcher.FetchRecipient(ctx, broadcast.DataFeed.RecipientFeed, payload)
			if feedErr != nil {
				s.logger.WithFields(map[string]interface{}{
					"broadcast_id": broadcastID,
					"workspace_id": workspaceID,
					"recipient":    recipient.Contact.Email,
					"error":        feedErr.Error(),
				}).Error("Recipient feed fetch failed, pausing broadcast")
				// Return 0,0 — no entries were enqueued (batch Enqueue happens after loop)
				// The broadcast will be paused and the entire batch re-processed on resume
				return 0, 0, fmt.Errorf("%w: recipient feed failed for %s: %v",
					ErrBroadcastShouldPause, recipient.Contact.Email, feedErr)
			}

			data["recipient_feed"] = feedData
		}

		// Extract contact language for variant resolution
		contactLanguage := ""
		if recipient.Contact.Language != nil && !recipient.Contact.Language.IsNull {
			contactLanguage = recipient.Contact.Language.String
		}

		// Build queue entry
		entry, err := s.buildQueueEntry(ctx, workspaceID, integrationID, workspaceSecretKey, endpoint, decision, webAnalytics, broadcast, messageID, recipient.Contact.Email, template, data, emailProvider, contactLanguage, workspaceDefaultLanguage, senderID, senderRouter)
		if errors.Is(err, ErrBroadcastShouldPause) {
			s.logger.WithFields(map[string]interface{}{
				"broadcast_id": broadcastID,
				"workspace_id": workspaceID,
				"error":        err.Error(),
			}).Error("The sender the sender pool picked can no longer send marketing email, pausing broadcast")
			// Nothing was enqueued (batch Enqueue happens after loop): the batch is re-processed on resume
			return 0, 0, err
		}
		if err != nil {
			s.logger.WithFields(map[string]interface{}{
				"broadcast_id": broadcastID,
				"workspace_id": workspaceID,
				"recipient":    recipient.Contact.Email,
				"error":        err.Error(),
			}).Warn("Failed to build queue entry")
			giveBackTurn()
			buildErrors++
			continue
		}

		entries = append(entries, entry)
	}

	if len(entries) == 0 {
		return 0, buildErrors, nil
	}

	// Enqueue all entries in batch. The turns the batch took from its sequential sender pools are
	// stored in the same transaction, so the rows are queued exactly when their turns are taken.
	var enqueueErr error
	if moves := senderPools.moves(); len(moves) > 0 {
		enqueueErr = s.queueRepo.EnqueueAdvancingSenderPools(ctx, workspaceID, entries, moves)
	} else {
		enqueueErr = s.queueRepo.Enqueue(ctx, workspaceID, entries)
	}
	if err := enqueueErr; err != nil {
		s.logger.WithFields(map[string]interface{}{
			"broadcast_id": broadcastID,
			"workspace_id": workspaceID,
			"batch_size":   len(entries),
			"error":        err.Error(),
		}).Error("Failed to enqueue batch")
		// Nothing was written: the enqueue is a single transaction. Reporting
		// the batch as processed (sent+failed) made the orchestrator advance
		// its offset and keyset cursor past recipients that were never
		// enqueued, so they were skipped for good while the broadcast still
		// declared itself processed.
		if errors.Is(err, domain.ErrSenderPoolPositionMoved) {
			// Another writer took turns from a pool while this batch was built: the batch is built
			// again from the pool's new position when the run is retried
			return 0, 0, NewBroadcastError(ErrCodeSendFailed, "sender pool position moved while the batch was built", true, err)
		}
		return 0, 0, NewBroadcastError(ErrCodeSendFailed, "failed to enqueue batch", true, err)
	}

	s.logger.WithFields(map[string]interface{}{
		"broadcast_id": broadcastID,
		"workspace_id": workspaceID,
		"enqueued":     len(entries),
		"build_errors": buildErrors,
	}).Debug("Batch enqueued successfully")

	// Return enqueued as "sent" since from the orchestrator's perspective, the job is done
	return len(entries), buildErrors, nil
}

// buildQueueEntry creates an EmailQueueEntry for a recipient
func (s *queueMessageSender) buildQueueEntry(
	ctx context.Context,
	workspaceID string,
	integrationID string,
	workspaceSecretKey string,
	endpoint string,
	decision domain.EmailTrackingDecision,
	webAnalytics *domain.WebAnalyticsSettings,
	broadcast *domain.Broadcast,
	messageID string,
	email string,
	template *domain.Template,
	data map[string]interface{},
	emailProvider *domain.EmailProvider,
	contactLanguage string,
	workspaceDefaultLanguage string,
	senderID string,
	senderRouter domain.SenderRouter,
) (*domain.EmailQueueEntry, error) {
	// Default utm_content on a per-recipient copy: the broadcast is shared
	// across recipients and A/B variants differ per recipient, so the shared
	// UTM parameters must never be mutated.
	var utmParams domain.UTMParameters
	if broadcast.UTMParameters != nil {
		utmParams = *broadcast.UTMParameters
	}
	if utmParams.Content == "" {
		utmParams.Content = template.ID
	}

	// This function builds one entry for one recipient, so the token minted
	// here is that recipient's own. A mint failure is logged and the entry is
	// built without it: an unidentified visit costs analytics precision, a
	// dropped entry costs the email. No token is minted when the recipient's
	// click consent does not allow it.
	var identifyToken string
	var identifyAllowedHosts []string
	if decision.Identify {
		var identifyErr error
		identifyToken, identifyAllowedHosts, identifyErr = mintIdentifyToken(email, workspaceSecretKey, webAnalytics)
		if identifyErr != nil {
			s.logger.WithFields(map[string]interface{}{
				"broadcast_id": broadcast.ID,
				"workspace_id": workspaceID,
				"recipient":    email,
				"error":        identifyErr.Error(),
			}).Warn("Failed to mint web analytics identity token, enqueueing without it")
		}
	}

	// Build tracking settings
	trackingSettings := notifuse_mjml.TrackingSettings{
		Endpoint:             endpoint,
		UTMSource:            utmParams.Source,
		UTMMedium:            utmParams.Medium,
		UTMCampaign:          utmParams.Campaign,
		UTMContent:           utmParams.Content,
		UTMTerm:              utmParams.Term,
		WorkspaceID:          workspaceID,
		MessageID:            messageID,
		IdentifyToken:        identifyToken,
		IdentifyAllowedHosts: identifyAllowedHosts,
		SigningKey:           domain.TrackingSigningKey(workspaceSecretKey),
	}
	decision.Apply(&trackingSettings)

	// Resolve language variant
	emailContent := template.ResolveEmailContent(contactLanguage, workspaceDefaultLanguage)
	if emailContent == nil {
		return nil, fmt.Errorf("email content not available after language resolution")
	}

	// Get sender (the variation's sender if set, else the template's sender ID, else the
	// default), through the integration that owns the sender the send resolves to: a
	// sender may live in another email integration of the workspace, with its own
	// rate limit, and the row is queued on that integration so its lane, connection
	// and circuit breaker serve it.
	route, err := senderRouter.ResolveSenderRoute(emailProvider, integrationID, senderID, emailContent.SenderID)
	if err != nil {
		return nil, err
	}
	if route.Blocked && broadcast.SenderPoolForTemplate(template.ID) != nil {
		// The pool leaves out every sender whose route is blocked, so this is a sender that
		// turned blocked between the pick and here. A variation with a pool sends from its pool
		// or the broadcast pauses: the default sender of the integration is no answer, as it is
		// none for a pool nobody of which can send (ErrSenderPoolNoneCanSend).
		return nil, fmt.Errorf("%w: sender pool of template %s: %w", ErrBroadcastShouldPause, template.ID, ErrSenderPoolNoneCanSend)
	}
	if route.Blocked {
		// The chosen sender lives only on an integration that cannot send marketing
		// email: the row carries the default sender of the integration the send
		// resolved to, exactly as a send without a chosen sender would.
		warnBlockedSender(s.logger, &s.blockedSenderWarned, workspaceID, broadcast, template.ID, senderID, emailContent.SenderID)
		senderID = ""
	}
	sender := route.Sender
	emailProvider, integrationID = route.Provider, route.IntegrationID

	// Compile template with the provided data
	compileReq := notifuse_mjml.CompileTemplateRequest{
		WorkspaceID:      workspaceID,
		MessageID:        messageID,
		TemplateData:     data,
		TrackingSettings: trackingSettings,
	}
	// Wires the resolved variant's tree/source + its inbox-preview override.
	emailContent.ApplyToCompileRequest(&compileReq, nil)
	compiledTemplate, err := notifuse_mjml.CompileTemplate(compileReq)
	if err != nil {
		return nil, fmt.Errorf("failed to compile template: %w", err)
	}
	if !compiledTemplate.Success || compiledTemplate.HTML == nil {
		errMsg := "template compilation failed"
		if compiledTemplate.Error != nil {
			errMsg = compiledTemplate.Error.Message
		}
		return nil, fmt.Errorf("%s", errMsg)
	}
	htmlContent := *compiledTemplate.HTML

	// Process subject line through Liquid templating
	subject, err := notifuse_mjml.ProcessLiquidTemplate(
		emailContent.Subject,
		data,
		"email_subject",
	)
	if err != nil {
		return nil, fmt.Errorf("failed to process subject: %w", err)
	}

	// Build the queue entry.
	//
	// Note what this stores: htmlContent carries this recipient's nf_id on every
	// allowed link, and Payload is persisted as JSONB in the workspace's
	// email_queue table. The row is deleted when the entry is sent
	// (MarkAsSent) and when the worker gives up on it, but for as long as it
	// waits — a long queue, or a broadcast paused mid-send, whose entries keep
	// status 'paused' until it is resumed or deleted — a credential that stays
	// valid for domain.WebIdentifyTokenTTL sits in the database. Only the
	// TrackingSettings struct itself stays out of storage; the HTML it produced
	// does not.
	entry := &domain.EmailQueueEntry{
		ID:            uuid.New().String(),
		Status:        domain.EmailQueueStatusPending,
		Priority:      domain.EmailQueuePriorityMarketing,
		SourceType:    domain.EmailQueueSourceBroadcast,
		SourceID:      broadcast.ID,
		IntegrationID: integrationID,
		ProviderKind:  emailProvider.Kind,
		ContactEmail:  email,
		MessageID:     messageID,
		TemplateID:    template.ID,
		Payload: domain.EmailQueuePayload{
			FromAddress:        sender.Email,
			FromName:           sender.Name,
			SenderID:           senderID,
			ResolvedSenderID:   sender.ID,
			Subject:            subject,
			HTMLContent:        htmlContent,
			RateLimitPerMinute: emailProvider.RateLimitPerMinute,
			EmailOptions: domain.EmailOptions{
				ReplyTo: emailContent.ReplyTo,
			},
			TemplateVersion: int(template.Version),
			ListID:          broadcast.Audience.List,
			TemplateData:    data, // Store template data for message history
			// A notice that keeps the list's unsubscribed contacts is meant for them; the
			// worker's last look at the list leaves it alone.
			IgnoresOptOut: !broadcast.Audience.ExcludeUnsubscribed,
		},
		// The queue writes the mark of the unchecked share when it takes the batch: a broadcast has
		// no category, so none is left out.
		AskUncheckedFirst: true,
		MaxAttempts:       3,
		CreatedAt:         time.Now().UTC(),
		UpdatedAt:         time.Now().UTC(),
	}

	entry.Payload.OpensTracked, entry.Payload.ClicksTracked = decision.TrackedFlags()

	// Extract List-Unsubscribe URL from template data for RFC-8058 compliance (broadcast emails
	// only), unless the broadcast is a notice that also goes to unsubscribed contacts.
	if broadcast.SendsListUnsubscribeHeader() {
		if unsubscribeURL, ok := data["oneclick_unsubscribe_url"].(string); ok && unsubscribeURL != "" {
			entry.Payload.EmailOptions.ListUnsubscribeURL = unsubscribeURL
		}
	}

	return entry, nil
}

// selectTemplate selects a template for sending
// For A/B testing, this uses random selection; for normal sends, uses the first template
func (s *queueMessageSender) selectTemplate(templates map[string]*domain.Template, broadcast *domain.Broadcast) *domain.Template {
	if len(templates) == 0 {
		return nil
	}

	// Once a winner is selected every recipient gets it, whichever other templates are held
	if broadcast != nil && broadcast.WinningTemplate != nil {
		if winner, ok := templates[*broadcast.WinningTemplate]; ok {
			return winner
		}
	}

	// If only one template, use it
	if len(templates) == 1 {
		for _, t := range templates {
			return t
		}
	}

	// For A/B testing, randomly select a template
	// Get template IDs in a consistent order
	var templateIDs []string
	for id := range templates {
		templateIDs = append(templateIDs, id)
	}

	// Secure random selection
	n, err := crand.Int(crand.Reader, big.NewInt(int64(len(templateIDs))))
	if err != nil {
		// Fallback to first template if random fails
		return templates[templateIDs[0]]
	}

	return templates[templateIDs[n.Int64()]]
}
