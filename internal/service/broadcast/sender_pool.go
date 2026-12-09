package broadcast

import (
	"context"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"sort"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// senderPoolPositionReadAttempts is how many times a batch reads the position of a sequential sender
// pool before it gives up and pauses the broadcast; senderPoolPositionRetryDelay is the wait after
// the first failure, tripled after each next one.
const (
	senderPoolPositionReadAttempts = 3
	senderPoolPositionRetryDelay   = 100 * time.Millisecond
)

// batchSenderPools picks the sender of each recipient of one batch for the variations that have a
// sender pool, and hands the turns the batch took back to the database in the transaction that
// queues the batch. It is built for a batch and used by one goroutine.
//
// A pool is resolved once per batch (which of its senders still exist and can send marketing email),
// and a pick is only a sender id: the row is then built as if the variation had that sender as its
// override, so its integration, From, rate limit and throttle lane follow the sender exactly as
// they do for a single sender.
//
// A sequential pool reads its position once, on its first pick of the batch, and numbers the turns
// of the batch from there in memory. A turn belongs to a row that is queued: a recipient whose row
// cannot be built gives its turn back (the next recipient takes it), so the turns of the batch are
// the rows of the batch, no more. The turns are stored by EnqueueAdvancingSenderPools in the
// transaction that inserts the rows, and only while the pool is still where the batch read it, which
// is what makes it correct whoever else takes turns from the same pool: the batch is refused whole,
// before anything is written, and built again from the new position. A batch that fails for any
// reason therefore leaves the position where it was and the batch, which the orchestrator sends
// again, takes the same turns; the sequence never has a gap. The broadcast's own batches are the
// only writers of the broadcast's pools: the test sends of broadcasts.sendToIndividual take their
// turns from a scope of their own (domain.BroadcastTestSenderPoolScope).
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
	// first needed it and how many turns the batch has taken from it since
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

// randomIntn is the generator of the random mode: the one the sender holds, math/rand by default.
func (s *queueMessageSender) randomIntn() func(n int) int {
	if s.randIntn != nil {
		return s.randIntn
	}
	return mrand.IntN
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

// noTurnTaken is what a pick that took no turn gives back.
func noTurnTaken() {}

// senderFor returns the sender override a recipient's row is built with: the one the pool picks, or,
// for a variation without a pool, its own override. A variation whose pool has no sender left that
// can send builds its rows with its template's sender: the override a pool replaced is not looked at.
// When the pick took a turn from a sequential pool, giveBackTurn returns it: the caller calls it when
// the recipient's row cannot be built, so that the turn goes to the next row.
func (b *batchSenderPools) senderFor(ctx context.Context, templateID, email string) (senderID string, giveBackTurn func(), err error) {
	pool := b.pool(templateID)
	if pool == nil {
		return b.broadcast.SenderIDForTemplate(templateID), noTurnTaken, nil
	}
	tookTurn := false
	picked, err := pool.resolved.Choose(b.workspaceID, email, func() (int64, error) {
		if !pool.loaded {
			start, err := b.sender.readPosition(ctx, b.workspaceID, pool.scope)
			if err != nil {
				return 0, err
			}
			pool.start, pool.loaded = start, true
		}
		position := pool.start + pool.used
		pool.used++
		tookTurn = true
		return position, nil
	}, b.sender.randomIntn())
	if err != nil {
		if errors.Is(err, ErrSenderPoolPositionUnavailable) {
			return "", noTurnTaken, fmt.Errorf("sender pool of template %s: %w", templateID, err)
		}
		return "", noTurnTaken, fmt.Errorf("%w: sender pool of template %s: %w", ErrSenderPoolInvalid, templateID, err)
	}
	giveBack := noTurnTaken
	if tookTurn {
		giveBack = func() { pool.used-- }
	}
	return picked, giveBack, nil
}

// moves lists the turns the batch took from each sequential pool, to be stored with the rows. They are
// ordered by scope, so that two writers updating several pools never wait for each other in a circle.
func (b *batchSenderPools) moves() []domain.SenderPoolMove {
	var moves []domain.SenderPoolMove
	for _, pool := range b.pools {
		if pool != nil && pool.used > 0 {
			moves = append(moves, domain.SenderPoolMove{Scope: pool.scope, From: pool.start, By: pool.used})
		}
	}
	sort.Slice(moves, func(i, j int) bool { return moves[i].Scope < moves[j].Scope })
	return moves
}

// readPosition reads the position of a sequential pool, trying again after a failed read: the
// database is asked up to senderPoolPositionReadAttempts times, a little longer apart each time,
// within the context of the run. When it still does not answer the error says so, for the broadcast
// to pause with that reason.
func (s *queueMessageSender) readPosition(ctx context.Context, workspaceID, scope string) (int64, error) {
	delay := s.positionRetryDelay
	var lastErr error
	for attempt := 1; attempt <= senderPoolPositionReadAttempts; attempt++ {
		position, err := s.queueRepo.GetSenderPoolPosition(ctx, workspaceID, scope)
		if err == nil {
			return position, nil
		}
		lastErr = err
		if attempt == senderPoolPositionReadAttempts {
			break
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return 0, fmt.Errorf("%w: %w", ErrSenderPoolPositionUnavailable, ctx.Err())
		}
		delay *= 3
	}
	return 0, fmt.Errorf("%w: %v", ErrSenderPoolPositionUnavailable, lastErr)
}

// poolSenderFor is batchSenderPools.senderFor for a single recipient. A sequential pool's turn is
// not taken here: it is returned, as a move from the position the pool was read at, for the caller to
// store in the transaction that queues the email, so an email that is not queued takes no turn. It is
// nil for a pick that took none.
func (s *queueMessageSender) poolSenderFor(ctx context.Context, workspaceID, integrationID string, emailProvider *domain.EmailProvider, router domain.SenderRouter, broadcast *domain.Broadcast, templateID, email string) (string, *domain.SenderPoolMove, error) {
	config := broadcast.SenderPoolForTemplate(templateID)
	if config == nil {
		return broadcast.SenderIDForTemplate(templateID), nil, nil
	}
	resolved := domain.ResolveSenderPoolRoutes(config, router, emailProvider, integrationID)
	warnSenderPool(s.logger, &s.blockedSenderWarned, workspaceID, broadcast.ID, templateID, resolved)
	scope := domain.BroadcastSenderPoolScope(broadcast.ID, templateID)
	var turn *domain.SenderPoolMove
	picked, err := resolved.Choose(workspaceID, email, func() (int64, error) {
		position, err := s.readPosition(ctx, workspaceID, scope)
		if err != nil {
			return 0, err
		}
		turn = &domain.SenderPoolMove{Scope: scope, From: position, By: 1}
		return position, nil
	}, s.randomIntn())
	if err != nil {
		return "", nil, fmt.Errorf("sender pool of template %s: %w", templateID, err)
	}
	return picked, turn, nil
}

// warnSenderPool says what is wrong with a pool at send time: a sender that is gone, or that only
// an integration too transactional for marketing owns, is skipped and the weights of the others
// carry on in proportion; with no sender left the variation sends with its template's sender.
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
		}).Warn("No sender of the sender pool can send marketing email, sending with the template's sender")
	}
}
