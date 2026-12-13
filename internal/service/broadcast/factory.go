package broadcast

import (
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Factory creates and wires together all the broadcast components
type Factory struct {
	broadcastRepo      domain.BroadcastRepository
	messageHistoryRepo domain.MessageHistoryRepository
	templateRepo       domain.TemplateRepository
	emailService       domain.EmailServiceInterface
	contactRepo        domain.ContactRepository
	taskRepo           domain.TaskRepository
	workspaceRepo      domain.WorkspaceRepository
	emailQueueRepo     domain.EmailQueueRepository
	dataFeedFetcher    DataFeedFetcher
	logger             logger.Logger
	config             *Config
	apiEndpoint        string
	eventBus           domain.EventBus
	useQueueSender     bool
	senderDomainRepo   domain.SenderDomainRepository
	sendDecisionShadow domain.SendDecisionPoolShadow
}

// SetSendDecisionShadow gives the queue sender the comparison of the send decision, which its sender pools tell what they found
// free. Without it, or while the workspace's rule is off, nothing is called beyond its Enabled.
func (f *Factory) SetSendDecisionShadow(shadow domain.SendDecisionPoolShadow) {
	f.sendDecisionShadow = shadow
}

// SetSenderDomainRepo gives the queue sender the sender domain records: the senders of a broadcast's
// pools whose domain is held are left out of the pick. Without it the pools are what they always
// were.
func (f *Factory) SetSenderDomainRepo(repo domain.SenderDomainRepository) {
	f.senderDomainRepo = repo
}

// NewFactory creates a new factory for broadcast components
func NewFactory(
	broadcastRepo domain.BroadcastRepository,
	messageHistoryRepo domain.MessageHistoryRepository,
	templateRepo domain.TemplateRepository,
	emailService domain.EmailServiceInterface,
	contactRepo domain.ContactRepository,
	taskRepo domain.TaskRepository,
	workspaceRepo domain.WorkspaceRepository,
	emailQueueRepo domain.EmailQueueRepository,
	dataFeedFetcher DataFeedFetcher,
	logger logger.Logger,
	config *Config,
	apiEndpoint string,
	eventBus domain.EventBus,
	useQueueSender bool,
) *Factory {
	if config == nil {
		config = DefaultConfig()
	}

	return &Factory{
		broadcastRepo:      broadcastRepo,
		messageHistoryRepo: messageHistoryRepo,
		templateRepo:       templateRepo,
		emailService:       emailService,
		contactRepo:        contactRepo,
		taskRepo:           taskRepo,
		workspaceRepo:      workspaceRepo,
		emailQueueRepo:     emailQueueRepo,
		dataFeedFetcher:    dataFeedFetcher,
		logger:             logger,
		config:             config,
		apiEndpoint:        apiEndpoint,
		eventBus:           eventBus,
		useQueueSender:     useQueueSender,
	}
}

// CreateMessageSender creates a new message sender
// If useQueueSender is true, it creates a queue-based sender that enqueues emails
// for processing by the queue worker. Otherwise, it creates a direct sender.
func (f *Factory) CreateMessageSender() MessageSender {
	if f.useQueueSender && f.emailQueueRepo != nil {
		sender := NewQueueMessageSender(
			f.emailQueueRepo,
			f.broadcastRepo,
			f.messageHistoryRepo,
			f.templateRepo,
			f.dataFeedFetcher,
			f.logger,
			f.config,
			f.apiEndpoint,
		)
		if queued, ok := sender.(*queueMessageSender); ok {
			queued.senderDomainRepo = f.senderDomainRepo
			queued.sendDecisionShadow = f.sendDecisionShadow
		}
		return sender
	}

	return NewMessageSender(
		f.broadcastRepo,
		f.messageHistoryRepo,
		f.templateRepo,
		f.emailService,
		f.dataFeedFetcher,
		f.logger,
		f.config,
		f.apiEndpoint,
	)
}

// CreateOrchestrator creates a new broadcast orchestrator
func (f *Factory) CreateOrchestrator() BroadcastOrchestratorInterface {
	messageSender := f.CreateMessageSender()
	timeProvider := NewRealTimeProvider()

	// Create AB test evaluator
	abTestEvaluator := NewABTestEvaluator(
		f.messageHistoryRepo,
		f.broadcastRepo,
		f.logger,
	)

	return NewBroadcastOrchestrator(
		messageSender,
		f.broadcastRepo,
		f.templateRepo,
		f.contactRepo,
		f.taskRepo,
		f.workspaceRepo,
		f.emailQueueRepo,
		abTestEvaluator,
		f.logger,
		f.config,
		timeProvider,
		f.apiEndpoint,
		f.eventBus,
	)
}

// RegisterWithTaskService registers the orchestrator with the task service
func (f *Factory) RegisterWithTaskService(taskService domain.TaskService) {
	orchestrator := f.CreateOrchestrator()
	taskService.RegisterProcessor(orchestrator)

	f.logger.Info("Broadcast orchestrator registered with task service")
}
