package broadcast

import (
	"context"
	"fmt"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// batchSenderPools picks the sender of each recipient of one batch for the variations that have a
// sender pool, and hands the sequential pools' positions back to the database once the batch is
// queued. It is built for a batch and used by one goroutine.
//
// A pool is resolved once per batch (which of its senders still exist and can send marketing email),
// and a pick is only a sender id: the row is then built as if the variation had that sender as its
// override, so its integration, From, rate limit and throttle lane follow the sender exactly as
// they do for a single sender.
//
// A sequential pool reads its position once, on its first pick of the batch, and counts the picks
// of the batch in memory; commit adds them to the stored position after the batch is enqueued. A
// batch that fails before that leaves the position where it was, so the batch, which the
// orchestrator sends again, takes the same turns the second time instead of skipping them.
type batchSenderPools struct {
	sender        *queueMessageSender
	workspaceID   string
	integrationID string
	emailProvider *domain.EmailProvider
	router        domain.SenderRouter
	broadcast     *domain.Broadcast
	pools         map[string]*batchPool
}

// batchPool is one variation's pool as the batch uses it.
type batchPool struct {
	resolved *domain.ResolvedSenderPool
	scope    string
	// loaded, start and used keep the position of a sequential pool: where it stood when the batch
	// first needed it and how many picks the batch has made from it since
	loaded bool
	start  int64
	used   int64
}

func (s *queueMessageSender) newBatchSenderPools(workspaceID, integrationID string, emailProvider *domain.EmailProvider, router domain.SenderRouter, broadcast *domain.Broadcast) *batchSenderPools {
	return &batchSenderPools{
		sender:        s,
		workspaceID:   workspaceID,
		integrationID: integrationID,
		emailProvider: emailProvider,
		router:        router,
		broadcast:     broadcast,
		pools:         map[string]*batchPool{},
	}
}

// pool returns the resolved pool of the variation that sends templateID, or nil when it has none.
func (b *batchSenderPools) pool(templateID string) *batchPool {
	if existing, ok := b.pools[templateID]; ok {
		return existing
	}
	config := b.broadcast.SenderPoolForTemplate(templateID)
	if config == nil {
		b.pools[templateID] = nil
		return nil
	}
	resolved := domain.ResolveSenderPoolRoutes(config, b.router, b.emailProvider, b.integrationID)
	pool := &batchPool{resolved: resolved, scope: domain.BroadcastSenderPoolScope(b.broadcast.ID, templateID)}
	b.pools[templateID] = pool
	warnSenderPool(b.sender.logger, &b.sender.blockedSenderWarned, b.workspaceID, b.broadcast.ID, templateID, resolved)
	return pool
}

// senderFor returns the sender override a recipient's row is built with: the one the pool picks,
// or the variation's own override when it has no pool or none of the pool's senders can send.
func (b *batchSenderPools) senderFor(ctx context.Context, templateID, email string) (string, error) {
	own := b.broadcast.SenderIDForTemplate(templateID)
	pool := b.pool(templateID)
	if pool == nil {
		return own, nil
	}
	picked, err := pool.resolved.Choose(b.workspaceID, email, func() (int64, error) {
		if !pool.loaded {
			start, err := b.sender.queueRepo.GetSenderPoolPosition(ctx, b.workspaceID, pool.scope)
			if err != nil {
				return 0, err
			}
			pool.start, pool.loaded = start, true
		}
		position := pool.start + pool.used
		pool.used++
		return position, nil
	}, b.sender.randIntn)
	if err != nil {
		return "", fmt.Errorf("sender pool of template %s: %w", templateID, err)
	}
	if picked == "" {
		return own, nil
	}
	return picked, nil
}

// commit stores the picks the batch made from each sequential pool. The batch is already queued
// when it runs, so a failure is logged and not returned: the next batch would then start from the
// old position and repeat a few turns, which costs a little accuracy of the split and no email.
func (b *batchSenderPools) commit(ctx context.Context) {
	for templateID, pool := range b.pools {
		if pool == nil || pool.used == 0 {
			continue
		}
		if _, err := b.sender.queueRepo.AdvanceSenderPoolPosition(ctx, b.workspaceID, pool.scope, pool.used); err != nil {
			b.sender.logger.WithFields(map[string]interface{}{
				"broadcast_id": b.broadcast.ID,
				"workspace_id": b.workspaceID,
				"template_id":  templateID,
				"error":        err.Error(),
			}).Warn("Failed to store the position of the sender pool, its next turns may repeat")
		}
		pool.start += pool.used
		pool.used = 0
	}
}

// poolSenderFor is batchSenderPools.senderFor for a single recipient: a sequential pool takes its
// position from the database in one atomic step, so that sends from other workers never hold the same one.
func (s *queueMessageSender) poolSenderFor(ctx context.Context, workspaceID, integrationID string, emailProvider *domain.EmailProvider, router domain.SenderRouter, broadcast *domain.Broadcast, templateID, email string) (string, error) {
	own := broadcast.SenderIDForTemplate(templateID)
	config := broadcast.SenderPoolForTemplate(templateID)
	if config == nil {
		return own, nil
	}
	resolved := domain.ResolveSenderPoolRoutes(config, router, emailProvider, integrationID)
	warnSenderPool(s.logger, &s.blockedSenderWarned, workspaceID, broadcast.ID, templateID, resolved)
	scope := domain.BroadcastSenderPoolScope(broadcast.ID, templateID)
	picked, err := resolved.Choose(workspaceID, email, func() (int64, error) {
		return s.queueRepo.AdvanceSenderPoolPosition(ctx, workspaceID, scope, 1)
	}, s.randIntn)
	if err != nil {
		return "", fmt.Errorf("sender pool of template %s: %w", templateID, err)
	}
	if picked == "" {
		return own, nil
	}
	return picked, nil
}

// warnSenderPool says what is wrong with a pool at send time: a sender that is gone, or that only
// an integration too transactional for marketing owns, is skipped and the weights of the others
// carry on in proportion; with no sender left the variation sends as it would without a pool.
// A batch sees the same pool for every recipient, so each is said once for each workspace,
// broadcast, template and sender instead of once per batch.
func warnSenderPool(log logger.Logger, warned *logger.Once, workspaceID, broadcastID, templateID string, resolved *domain.ResolvedSenderPool) {
	for _, senderID := range resolved.Skipped() {
		if !warned.First(workspaceID + "/" + broadcastID + "/" + templateID + "/pool-skipped/" + senderID) {
			continue
		}
		log.WithFields(map[string]interface{}{
			"broadcast_id": broadcastID,
			"workspace_id": workspaceID,
			"template_id":  templateID,
			"sender_id":    senderID,
		}).Warn("Sender of the sender pool cannot send marketing email, skipping it and sharing its volume among the others")
	}
	if resolved.LiveCount() == 0 && warned.First(workspaceID+"/"+broadcastID+"/"+templateID+"/pool-empty") {
		log.WithFields(map[string]interface{}{
			"broadcast_id": broadcastID,
			"workspace_id": workspaceID,
			"template_id":  templateID,
		}).Warn("No sender of the sender pool can send marketing email, sending with the variation's own sender")
	}
}
