package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

const ingestWorkspaceID = "ws-ingest"

// ingestFixture wires the service with the repositories the ingest touches and a
// member allowed to write lists and contacts.
type ingestFixture struct {
	service        *InboundWebhookEventService
	repo           *mocks.MockInboundWebhookEventRepository
	messageHistory *mocks.MockMessageHistoryRepository
	contactRepo    *mocks.MockContactRepository
	authService    *mocks.MockAuthService
	workspaceRepo  *mocks.MockWorkspaceRepository
	automationRepo *mocks.MockAutomationRepository
	log            *pkgmocks.MockLogger
	userWorkspace  *domain.UserWorkspace
	now            time.Time
}

func newIngestFixture(t *testing.T, userWorkspace *domain.UserWorkspace) *ingestFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	f := &ingestFixture{
		repo:           mocks.NewMockInboundWebhookEventRepository(ctrl),
		messageHistory: mocks.NewMockMessageHistoryRepository(ctrl),
		contactRepo:    mocks.NewMockContactRepository(ctrl),
		authService:    mocks.NewMockAuthService(ctrl),
		workspaceRepo:  mocks.NewMockWorkspaceRepository(ctrl),
		automationRepo: mocks.NewMockAutomationRepository(ctrl),
		log:            pkgmocks.NewMockLogger(ctrl),
		userWorkspace:  userWorkspace,
		now:            time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
	}

	f.log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(f.log).AnyTimes()
	f.log.EXPECT().WithFields(gomock.Any()).Return(f.log).AnyTimes()
	f.log.EXPECT().Info(gomock.Any()).AnyTimes()
	f.log.EXPECT().Warn(gomock.Any()).AnyTimes()
	f.log.EXPECT().Debug(gomock.Any()).AnyTimes()
	f.log.EXPECT().Error(gomock.Any()).AnyTimes()

	f.authService.EXPECT().
		AuthenticateUserForWorkspace(gomock.Any(), ingestWorkspaceID).
		DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return ctx, &domain.User{ID: "u1"}, f.userWorkspace, nil
		}).
		AnyTimes()

	f.service = NewInboundWebhookEventService(
		f.repo,
		f.authService,
		f.log,
		f.workspaceRepo,
		f.messageHistory,
		f.contactRepo,
		f.automationRepo,
		nil,
	)
	return f
}

func ingestMember() *domain.UserWorkspace {
	return &domain.UserWorkspace{
		UserID:      "u1",
		WorkspaceID: ingestWorkspaceID,
		Role:        "member",
		Permissions: domain.UserPermissions{
			domain.PermissionResourceLists:    {Read: true, Write: true},
			domain.PermissionResourceContacts: {Read: true, Write: true},
		},
	}
}

// noStoredEvents answers the dedup lookup with nothing stored.
func (f *ingestFixture) noStoredEvents() {
	f.repo.EXPECT().
		GetEventsByIDs(gomock.Any(), ingestWorkspaceID, gomock.Any()).
		Return(map[string]*domain.InboundWebhookEvent{}, nil)
}

// storeEventsReturning expects the insert and reports every event of the batch
// as newly inserted — the outcome when no concurrent request races this one.
// assert, when given, inspects the events about to be stored.
func (f *ingestFixture) storeEventsReturning(assert func(events []*domain.InboundWebhookEvent)) {
	f.repo.EXPECT().
		StoreEventsReturningInserted(gomock.Any(), ingestWorkspaceID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, events []*domain.InboundWebhookEvent) (map[string]bool, error) {
			if assert != nil {
				assert(events)
			}
			inserted := map[string]bool{}
			for _, event := range events {
				inserted[event.ID] = true
			}
			return inserted, nil
		})
}

// markEffectsApplied expects the post-effects marker write.
func (f *ingestFixture) markEffectsApplied() {
	f.repo.EXPECT().
		MarkDeliveryEventEffectsApplied(gomock.Any(), ingestWorkspaceID, gomock.Any()).
		Return(nil)
}

// event is a valid delivered/bounced/complained event for the address.
func event(eventType domain.DeliveryEventType, email string, at time.Time) domain.DeliveryEventIngest {
	return domain.DeliveryEventIngest{
		ContactEmail:    email,
		EventTime:       at,
		Type:            eventType,
		Provider:        "unione",
		ProviderEventID: "evt-" + string(eventType) + "-" + email,
	}
}

// TestIngestDeliveryEvents_MatchesByMessageID covers the exact-id path: an event
// that names a message matches it, and one that names a message sent to another
// address does not match at all.
func TestIngestDeliveryEvents_MatchesByMessageID(t *testing.T) {
	f := newIngestFixture(t, ingestMember())
	f.noStoredEvents()

	eventTime := f.now
	e := event(domain.DeliveryEventDelivered, "player@example.com", eventTime)
	e.MessageID = "msg-1"

	f.messageHistory.EXPECT().
		GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
		Return(map[string]string{"msg-1": "player@example.com"}, nil)

	var stored []*domain.InboundWebhookEvent
	f.storeEventsReturning(func(events []*domain.InboundWebhookEvent) { stored = events })
	f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
			require.Len(t, updates, 1)
			assert.Equal(t, "msg-1", updates[0].ID)
			assert.Equal(t, domain.MessageEventDelivered, updates[0].Event)
			return nil
		})
	f.markEffectsApplied()

	counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1}, counts)
	require.Len(t, stored, 1)
	assert.Equal(t, domain.EmailEventDelivered, stored[0].Type)
	assert.Equal(t, "msg-1", *stored[0].MessageID)
	assert.Equal(t, domain.WebhookSource("unione"), stored[0].Source)
}

func TestIngestDeliveryEvents_MessageIDForAnotherAddressIsUnmatched(t *testing.T) {
	f := newIngestFixture(t, ingestMember())
	f.noStoredEvents()

	e := event(domain.DeliveryEventDelivered, "other@example.com", f.now)
	e.MessageID = "msg-1"

	f.messageHistory.EXPECT().
		GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
		Return(map[string]string{"msg-1": "player@example.com"}, nil)

	counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Unmatched: 1}, counts)
}

// TestIngestDeliveryEvents_MatchesByEmailWindow covers the address fallback:
// it is allowed only with an exact, case-insensitive sender-address match.
func TestIngestDeliveryEvents_MatchesByEmailWindow(t *testing.T) {
	t.Run("the latest message from the exact sender wins", func(t *testing.T) {
		f := newIngestFixture(t, ingestMember())
		f.noStoredEvents()
		fromOther := &domain.MessageHistory{
			ID: "msg-new", ContactEmail: "player@example.com", SentAt: sentAgo(time.Hour),
			ChannelOptions: &domain.ChannelOptions{FromAddress: "other@kangapokies1.com"},
		}
		fromOurs := &domain.MessageHistory{
			ID: "msg-ours", ContactEmail: "player@example.com", SentAt: sentAgo(2 * time.Hour),
			ChannelOptions: &domain.ChannelOptions{FromAddress: "NEWS@KangaPokies1.com"},
		}
		f.messageHistory.EXPECT().
			FindRecentMessagesSentToBatch(gomock.Any(), ingestWorkspaceID,
				[]domain.MessageWindowLookup{{Email: "player@example.com", NotAfter: f.now.Add(deliveryEventClockSkew), SentFrom: "news@kangapokies1.com"}}, 72*time.Hour, 50).
			Return([][]*domain.MessageHistory{{fromOther, fromOurs}}, nil)
		f.storeEventsReturning(nil)
		f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
				require.Len(t, updates, 1)
				assert.Equal(t, "msg-ours", updates[0].ID)
				return nil
			})
		f.markEffectsApplied()

		e := event(domain.DeliveryEventDelivered, "player@example.com", f.now)
		e.SentFrom = "news@kangapokies1.com"
		counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
		require.NoError(t, err)
		assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1}, counts)
	})

	t.Run("a sender's message past the first 50 of the window is still found", func(t *testing.T) {
		// The repository's cap of 50 messages per address must count only the
		// sender's own messages: 50 newer sends from another sender must not push
		// this one out of the window the event is matched in. The stand-in below
		// keeps the repository's contract (filter by SentFrom, then cap, newest
		// first), so the service has to hand the sender down to get the match.
		f := newIngestFixture(t, ingestMember())
		f.noStoredEvents()
		var window []*domain.MessageHistory
		for i := 0; i < 50; i++ {
			window = append(window, &domain.MessageHistory{
				ID: fmt.Sprintf("msg-b-%02d", i), ContactEmail: "player@example.com",
				SentAt:         sentAgo(time.Duration(i+1) * time.Minute),
				ChannelOptions: &domain.ChannelOptions{FromAddress: "b@other.example"},
			})
		}
		window = append(window, &domain.MessageHistory{
			ID: "msg-a", ContactEmail: "player@example.com", SentAt: sentAgo(2 * time.Hour),
			ChannelOptions: &domain.ChannelOptions{FromAddress: "A@Example.com"},
		})
		f.messageHistory.EXPECT().
			FindRecentMessagesSentToBatch(gomock.Any(), ingestWorkspaceID, gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, lookups []domain.MessageWindowLookup, _ time.Duration, limit int) ([][]*domain.MessageHistory, error) {
				out := make([][]*domain.MessageHistory, len(lookups))
				for i, lookup := range lookups {
					for _, m := range window {
						if lookup.SentFrom != "" && !strings.EqualFold(m.ChannelOptions.FromAddress, lookup.SentFrom) {
							continue
						}
						if len(out[i]) < limit {
							out[i] = append(out[i], m)
						}
					}
				}
				return out, nil
			})
		f.storeEventsReturning(nil)
		f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
				require.Len(t, updates, 1)
				assert.Equal(t, "msg-a", updates[0].ID)
				return nil
			})
		f.markEffectsApplied()

		e := event(domain.DeliveryEventDelivered, "player@example.com", f.now)
		e.SentFrom = "a@example.com"
		counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
		require.NoError(t, err)
		assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1}, counts)
	})

	t.Run("a different local part on the same domain is unmatched", func(t *testing.T) {
		f := newIngestFixture(t, ingestMember())
		f.noStoredEvents()
		candidate := &domain.MessageHistory{
			ID: "msg-1", ContactEmail: "player@example.com", SentAt: sentAgo(time.Hour),
			ChannelOptions: &domain.ChannelOptions{FromAddress: "offers@example.com"},
		}
		f.messageHistory.EXPECT().
			FindRecentMessagesSentToBatch(gomock.Any(), ingestWorkspaceID, gomock.Any(), gomock.Any(), gomock.Any()).
			Return([][]*domain.MessageHistory{{candidate}}, nil)

		e := event(domain.DeliveryEventDelivered, "player@example.com", f.now)
		e.SentFrom = "news@example.com"
		counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
		require.NoError(t, err)
		assert.Equal(t, &domain.DeliveryEventCounts{Unmatched: 1}, counts)
	})

	t.Run("without message_id or sent_from the event is unmatched without a query", func(t *testing.T) {
		f := newIngestFixture(t, ingestMember())
		f.noStoredEvents()

		e := event(domain.DeliveryEventDelivered, "player@example.com", f.now)
		counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
		require.NoError(t, err)
		assert.Equal(t, &domain.DeliveryEventCounts{Unmatched: 1}, counts)
	})

	t.Run("all fallback events use one batch query and keep their positions", func(t *testing.T) {
		f := newIngestFixture(t, ingestMember())
		f.noStoredEvents()

		withoutSender := event(domain.DeliveryEventDelivered, "first@example.com", f.now)
		one := event(domain.DeliveryEventDelivered, "one@example.com", f.now.Add(time.Minute))
		one.SentFrom = "one@sender.example"
		two := event(domain.DeliveryEventDelivered, "two@example.com", f.now.Add(2*time.Minute))
		two.SentFrom = "two@sender.example"

		f.messageHistory.EXPECT().FindRecentMessagesSentToBatch(gomock.Any(), ingestWorkspaceID,
			[]domain.MessageWindowLookup{
				{Email: "one@example.com", NotAfter: one.EventTime.Add(deliveryEventClockSkew), SentFrom: "one@sender.example"},
				{Email: "two@example.com", NotAfter: two.EventTime.Add(deliveryEventClockSkew), SentFrom: "two@sender.example"},
			}, deliveryEventWindow, deliveryEventCandidates).
			Return([][]*domain.MessageHistory{
				{{ID: "msg-one", ContactEmail: one.ContactEmail, ChannelOptions: &domain.ChannelOptions{FromAddress: one.SentFrom}}},
				{{ID: "msg-two", ContactEmail: two.ContactEmail, ChannelOptions: &domain.ChannelOptions{FromAddress: two.SentFrom}}},
			}, nil)
		f.storeEventsReturning(nil)
		f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
				require.Len(t, updates, 2)
				assert.Equal(t, "msg-one", updates[0].ID)
				assert.Equal(t, "msg-two", updates[1].ID)
				return nil
			})
		f.markEffectsApplied()

		counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID,
			[]domain.DeliveryEventIngest{withoutSender, one, two})
		require.NoError(t, err)
		assert.Equal(t, &domain.DeliveryEventCounts{Matched: 2, Unmatched: 1}, counts)
	})
}

// f_sentAt builds a SentAt relative to a fixed now, so window arithmetic reads in hours.
var windowNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

func sentAgo(ago time.Duration) time.Time {
	return windowNow.Add(-ago)
}

// TestIngestDeliveryEvents_IdempotentOnProviderEventID covers the replay: an
// event whose derived id is already stored counts as a duplicate and changes
// nothing — no store, no effects.
func TestIngestDeliveryEvents_IdempotentOnProviderEventID(t *testing.T) {
	f := newIngestFixture(t, ingestMember())

	e := event(domain.DeliveryEventBounceHard, "player@example.com", f.now)
	e.MessageID = "msg-1"
	id := deliveryEventID(e.Provider, e.ProviderEventID)
	// A stored event whose effects were applied: a pure duplicate.
	stored := deliveryEventToStored(e, id, &domain.MessageHistory{ID: "msg-1", ContactEmail: "player@example.com"})
	stored.RawPayload = `{"effects_applied": true}`
	f.repo.EXPECT().
		GetEventsByIDs(gomock.Any(), ingestWorkspaceID, []string{id}).
		Return(map[string]*domain.InboundWebhookEvent{id: stored}, nil)

	counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Duplicate: 1}, counts)

	// The same event twice in one batch is a duplicate too.
	f.noStoredEvents()
	f.messageHistory.EXPECT().
		GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
		Return(map[string]string{"msg-1": "player@example.com"}, nil)
	f.storeEventsReturning(func(events []*domain.InboundWebhookEvent) {
		require.Len(t, events, 1)
	})
	f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).Return(nil)
	f.contactRepo.EXPECT().MarkEmailsAsBounced(gomock.Any(), ingestWorkspaceID, []string{"player@example.com"}, gomock.Any()).Return(nil)
	f.markEffectsApplied()

	counts, err = f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e, e})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1, Duplicate: 1}, counts)
}

// TestIngestDeliveryEvents_HardBounceUpdatesContactStatus covers the hard-bounce
// effects: the message is marked bounced with the reason, and the contact's
// addresses are marked bounced on their lists — the same writes the built-in
// webhook path makes.
func TestIngestDeliveryEvents_HardBounceUpdatesContactStatus(t *testing.T) {
	f := newIngestFixture(t, ingestMember())
	f.noStoredEvents()

	e := event(domain.DeliveryEventBounceHard, "player@example.com", f.now)
	e.MessageID = "msg-1"
	e.Reason = "5.1.1 mailbox not found"

	f.messageHistory.EXPECT().
		GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
		Return(map[string]string{"msg-1": "player@example.com"}, nil)
	f.storeEventsReturning(func(events []*domain.InboundWebhookEvent) {
		require.Len(t, events, 1)
		assert.Equal(t, "hardbounce", events[0].BounceType)
		assert.Equal(t, "unione", events[0].BounceCategory)
		assert.Equal(t, e.Reason, events[0].BounceDiagnostic)
	})
	f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
			require.Len(t, updates, 1)
			assert.Equal(t, domain.MessageEventBounced, updates[0].Event)
			require.NotNil(t, updates[0].StatusInfo)
			assert.Contains(t, *updates[0].StatusInfo, e.Reason)
			return nil
		})
	f.contactRepo.EXPECT().
		MarkEmailsAsBounced(gomock.Any(), ingestWorkspaceID, []string{"player@example.com"}, gomock.Any()).
		Return(nil)
	f.markEffectsApplied()

	counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1}, counts)
}

// TestIngestDeliveryEvents_RejectionThatFollowsTheSenderDoesNotSuppress: a hard
// bounce whose reason the flow's classifier reads as following the sender or the
// mail's content — not the mailbox — still marks the message bounced (the delay
// behind its step judges that and answers with the retry) but never marks the
// contact bounced on its lists. gomock fails the test if MarkEmailsAsBounced is
// called: it has no EXPECT.
func TestIngestDeliveryEvents_RejectionThatFollowsTheSenderDoesNotSuppress(t *testing.T) {
	reasons := []string{
		// The owner's evidence: Gmail's unsolicited-mail block, Microsoft's HM08
		// local-policy verdict, and a DMARC refusal.
		"err_spam_rejected: 550 5.7.1 [192.0.2.13 12] Gmail has detected that this message is likely unsolicited mail. To reduce the amount of spam sent to Gmail, this message has been blocked",
		"err_spam_rejected: 554 5.7.1 [HM08] Message rejected due to local policy. Please visit <url>",
		"550 5.7.26 Unauthenticated email from domain example.com: rejected by the recipient domain's DMARC policy",
		// Round 8a: a refusal of the sender's address, and a block list as SpamCop
		// words it.
		"550 5.1.8 <promo@sender.example>: Sender address rejected: Domain not found",
		"554 5.7.1 Service unavailable; Client host [192.0.2.1] blocked using bl.spamcop.net",
	}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			f := newIngestFixture(t, ingestMember())
			f.noStoredEvents()

			e := event(domain.DeliveryEventBounceHard, "player@example.com", f.now)
			e.MessageID = "msg-1"
			e.Reason = reason

			f.messageHistory.EXPECT().
				GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
				Return(map[string]string{"msg-1": "player@example.com"}, nil)
			f.storeEventsReturning(nil)
			f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
					require.Len(t, updates, 1)
					assert.Equal(t, domain.MessageEventBounced, updates[0].Event,
						"the message is still marked bounced, so the delay judges it")
					return nil
				})
			f.markEffectsApplied()

			counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
			require.NoError(t, err)
			assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1}, counts)
		})
	}
}

// TestIngestDeliveryEvents_SoftBounceIsRecordedOnly: a soft bounce stores the
// event, but never marks the message bounced nor the contact's list status, and
// never even runs the consecutive-soft-bounce counter — the sync job that reports
// these events runs its own soft-bounce rule, so the threshold the built-in
// providers' webhooks count (pinned by TestProcessWebhook_SES_TransientGeneral_
// AtThreshold) must not fire under it. gomock fails the test if either the
// counter or the escalation is called: neither has an EXPECT.
func TestIngestDeliveryEvents_SoftBounceIsRecordedOnly(t *testing.T) {
	f := newIngestFixture(t, ingestMember())
	f.noStoredEvents()

	e := event(domain.DeliveryEventBounceSoft, "player@example.com", f.now)
	e.MessageID = "msg-1"
	e.Reason = "4.2.2 mailbox full"

	f.messageHistory.EXPECT().
		GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
		Return(map[string]string{"msg-1": "player@example.com"}, nil)
	f.storeEventsReturning(func(events []*domain.InboundWebhookEvent) {
		assert.Equal(t, "softbounce", events[0].BounceType)
	})
	f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
			// A soft bounce writes no message status at all.
			assert.Empty(t, updates)
			return nil
		})
	f.markEffectsApplied()

	counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1}, counts)
}

// TestIngestDeliveryEvents_Complaint: a complaint marks the message complained
// with the reason — the write whose database trigger sets the contact's list
// status to complained, the same write the built-in path makes.
func TestIngestDeliveryEvents_Complaint(t *testing.T) {
	f := newIngestFixture(t, ingestMember())
	f.noStoredEvents()

	e := event(domain.DeliveryEventComplaint, "player@example.com", f.now)
	e.MessageID = "msg-1"
	e.Reason = "spam report"

	f.messageHistory.EXPECT().
		GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
		Return(map[string]string{"msg-1": "player@example.com"}, nil)
	f.storeEventsReturning(nil)
	f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
			require.Len(t, updates, 1)
			assert.Equal(t, domain.MessageEventComplained, updates[0].Event)
			require.NotNil(t, updates[0].StatusInfo)
			assert.Equal(t, "spam report", *updates[0].StatusInfo)
			return nil
		})
	f.markEffectsApplied()

	counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1}, counts)
}

// TestIngestDeliveryEvents_ReasonsAreStorable: a reason is free text from a provider,
// and one the database refuses must not fail the batch for good, the event is
// stored before its effects run, so a retry meets the same reason again. A long
// reason is cut at a character boundary (a cut character is not UTF-8, which
// PostgreSQL refuses in text), and a NUL byte (which PostgreSQL refuses in text
// and in jsonb, where the payload's marker update reads it) is dropped.
func TestIngestDeliveryEvents_ReasonsAreStorable(t *testing.T) {
	type outcome struct {
		stored     *domain.InboundWebhookEvent
		statusInfo *string
	}
	run := func(t *testing.T, eventType domain.DeliveryEventType, reason string) outcome {
		t.Helper()
		f := newIngestFixture(t, ingestMember())
		f.noStoredEvents()
		e := event(eventType, "player@example.com", f.now)
		e.MessageID = "msg-1"
		e.Reason = reason
		var got outcome

		f.messageHistory.EXPECT().
			GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
			Return(map[string]string{"msg-1": "player@example.com"}, nil)
		f.storeEventsReturning(func(events []*domain.InboundWebhookEvent) {
			require.Len(t, events, 1)
			got.stored = events[0]
		})
		f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
				if len(updates) == 1 {
					got.statusInfo = updates[0].StatusInfo
				}
				return nil
			})
		if eventType == domain.DeliveryEventBounceHard {
			f.contactRepo.EXPECT().MarkEmailsAsBounced(gomock.Any(), ingestWorkspaceID, gomock.Any(), gomock.Any()).Return(nil)
		}
		f.markEffectsApplied()

		counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
		require.NoError(t, err)
		require.Equal(t, &domain.DeliveryEventCounts{Matched: 1}, counts)
		require.NotNil(t, got.stored)
		return got
	}
	payloadReason := func(t *testing.T, event *domain.InboundWebhookEvent) string {
		t.Helper()
		var payload struct {
			Reason string `json:"reason"`
		}
		require.NoError(t, json.Unmarshal([]byte(event.RawPayload), &payload))
		return payload.Reason
	}

	t.Run("a 300-byte multi-byte reason is cut at a character and fits the columns", func(t *testing.T) {
		reason := strings.Repeat("\u00e9", 150) // 300 bytes, each character two
		require.Len(t, reason, 300)

		got := run(t, domain.DeliveryEventBounceHard, reason)

		assert.True(t, utf8.ValidString(got.stored.BounceDiagnostic), "the diagnostic must be valid UTF-8")
		assert.LessOrEqual(t, len(got.stored.BounceDiagnostic), 255)
		assert.NotEmpty(t, got.stored.BounceDiagnostic)
		assert.True(t, strings.HasPrefix(reason, got.stored.BounceDiagnostic), "cut, not rewritten")
		assert.Equal(t, got.stored.BounceDiagnostic, payloadReason(t, got.stored))
		require.NotNil(t, got.statusInfo)
		assert.True(t, utf8.ValidString(*got.statusInfo), "status_info must be valid UTF-8")
		assert.LessOrEqual(t, len(*got.statusInfo), 255)
		assert.True(t, strings.HasPrefix(*got.statusInfo, "hardbounce unione "))
	})

	t.Run("a long complaint reason is cut at a character too", func(t *testing.T) {
		got := run(t, domain.DeliveryEventComplaint, strings.Repeat("\u00e9", 150))

		assert.True(t, utf8.ValidString(got.stored.ComplaintFeedbackType))
		assert.LessOrEqual(t, len(got.stored.ComplaintFeedbackType), 100)
		require.NotNil(t, got.statusInfo)
		assert.True(t, utf8.ValidString(*got.statusInfo))
		assert.True(t, utf8.ValidString(payloadReason(t, got.stored)))
		assert.LessOrEqual(t, len(payloadReason(t, got.stored)), 255)
	})

	for _, eventType := range []domain.DeliveryEventType{
		domain.DeliveryEventBounceHard, domain.DeliveryEventBounceSoft, domain.DeliveryEventComplaint,
	} {
		t.Run("a NUL byte is dropped from a "+string(eventType)+" reason", func(t *testing.T) {
			got := run(t, eventType, "mailbox\x00 full")

			assert.NotContains(t, got.stored.BounceDiagnostic, "\x00")
			assert.NotContains(t, got.stored.ComplaintFeedbackType, "\x00")
			// The payload is what the marker update casts to jsonb, which has no
			// NUL, not even escaped as \u0000.
			assert.NotContains(t, got.stored.RawPayload, "\\u0000")
			assert.Equal(t, "mailbox full", payloadReason(t, got.stored))
			if got.statusInfo != nil {
				assert.NotContains(t, *got.statusInfo, "\x00")
			}
			if eventType == domain.DeliveryEventBounceHard {
				assert.Equal(t, "mailbox full", got.stored.BounceDiagnostic)
			}
		})
	}
}

// TestIngestDeliveryEvents_MalformedSentFromDoesNotSinkAnEventWithAMessageID: the
// sender is read only when an event has no message id. An event that names its
// message matches it exactly, so a sender that is not an address must not cost it
// the bounce; it is dropped, not stored as unvalidated text. Without a message id
// the same sender makes the event invalid.
func TestIngestDeliveryEvents_MalformedSentFromDoesNotSinkAnEventWithAMessageID(t *testing.T) {
	t.Run("an event with a message id is matched and applied", func(t *testing.T) {
		f := newIngestFixture(t, ingestMember())
		f.noStoredEvents()
		e := event(domain.DeliveryEventBounceHard, "player@example.com", f.now)
		e.MessageID = "msg-1"
		e.SentFrom = "not an address"

		f.messageHistory.EXPECT().
			GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
			Return(map[string]string{"msg-1": "player@example.com"}, nil)
		f.storeEventsReturning(func(events []*domain.InboundWebhookEvent) {
			require.Len(t, events, 1)
			var payload struct {
				SentFrom string `json:"sent_from"`
			}
			require.NoError(t, json.Unmarshal([]byte(events[0].RawPayload), &payload))
			assert.Equal(t, "", payload.SentFrom, "the malformed sender is not stored")
		})
		f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).Return(nil)
		f.contactRepo.EXPECT().MarkEmailsAsBounced(gomock.Any(), ingestWorkspaceID, []string{"player@example.com"}, gomock.Any()).Return(nil)
		f.markEffectsApplied()

		counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})

		require.NoError(t, err)
		assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1}, counts)
	})

	t.Run("an event without a message id is invalid", func(t *testing.T) {
		f := newIngestFixture(t, ingestMember())
		f.noStoredEvents()
		e := event(domain.DeliveryEventBounceHard, "player@example.com", f.now)
		e.SentFrom = "not an address"

		counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})

		require.NoError(t, err)
		assert.Equal(t, &domain.DeliveryEventCounts{Invalid: 1}, counts)
	})
}

// TestIngestDeliveryEvents_EffectsSetExactlyTheStatsEvents: what the broadcast stats
// and the per-contact message log show comes from the message's delivered_at,
// bounced_at and complained_at, which the shared effects path sets through
// SetStatusesIfNotSet for the delivered, bounced and complained message events. So
// each ingested outcome must produce exactly its own event on the message it names
// and no other: a delivered event is not a bounce, a soft bounce changes no
// message column at all, and nothing the ingest reports touches opened, clicked,
// failed or unsubscribed. Which column each event writes, and that GetBroadcastStats
// sums those same columns, is pinned against the real SQL in the repository package
// (TestIngestedOutcomesLandInTheColumnsBroadcastStatsSums).
func TestIngestDeliveryEvents_EffectsSetExactlyTheStatsEvents(t *testing.T) {
	cases := []struct {
		eventType domain.DeliveryEventType
		want      []domain.MessageEvent
	}{
		{domain.DeliveryEventDelivered, []domain.MessageEvent{domain.MessageEventDelivered}},
		{domain.DeliveryEventBounceHard, []domain.MessageEvent{domain.MessageEventBounced}},
		{domain.DeliveryEventBounceSoft, nil},
		{domain.DeliveryEventComplaint, []domain.MessageEvent{domain.MessageEventComplained}},
	}
	for _, tc := range cases {
		t.Run(string(tc.eventType), func(t *testing.T) {
			f := newIngestFixture(t, ingestMember())
			f.noStoredEvents()
			e := event(tc.eventType, "player@example.com", f.now)
			e.MessageID = "msg-1"

			f.messageHistory.EXPECT().
				GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
				Return(map[string]string{"msg-1": "player@example.com"}, nil)
			f.storeEventsReturning(nil)
			var got []domain.MessageEventUpdate
			f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
					got = updates
					return nil
				})
			if tc.eventType == domain.DeliveryEventBounceHard {
				f.contactRepo.EXPECT().MarkEmailsAsBounced(gomock.Any(), ingestWorkspaceID, []string{"player@example.com"}, gomock.Any()).Return(nil)
			}
			f.markEffectsApplied()

			counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})

			require.NoError(t, err)
			assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1}, counts)
			require.Len(t, got, len(tc.want))
			for i, update := range got {
				assert.Equal(t, tc.want[i], update.Event)
				assert.Equal(t, "msg-1", update.ID)
				assert.Equal(t, e.EventTime, update.Timestamp, "the column takes the provider's event time")
			}
		})
	}
}

// TestIngestDeliveryEvents_WorkspaceIsolation pins the workspace scoping at the
// service layer: the repository calls carry the authenticated workspace id (the
// mocks above assert it on every call), and an unexpected call for any other
// workspace fails the test outright — gomock rejects what was never expected.
func TestIngestDeliveryEvents_WorkspaceIsolation(t *testing.T) {
	f := newIngestFixture(t, ingestMember())
	f.noStoredEvents()

	e := event(domain.DeliveryEventBounceHard, "player@example.com", f.now)
	e.MessageID = "msg-1"

	f.messageHistory.EXPECT().
		GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
		Return(map[string]string{}, nil)

	counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Unmatched: 1}, counts)
}

// TestIngestDeliveryEvents_PermissionEnforcement: the ingest's effects are
// contact and list-subscription writes (a bounce or complaint marks the contact
// bounced or complained), so it is gated on exactly the permissions those
// writes need: lists write AND contacts write. Webhook-events write gates
// nothing in this API and is held by every saved permission set, so it
// must neither grant nor be required.
func TestIngestDeliveryEvents_PermissionEnforcement(t *testing.T) {
	// forceGranted is what every saved permission set carries whatever its owner
	// chose: the unenforced verbs (domain.GrantUnenforcedPermissions).
	forceGranted := func(permissions domain.UserPermissions) domain.UserPermissions {
		return domain.GrantUnenforcedPermissions(permissions)
	}
	member := func(permissions domain.UserPermissions) *domain.UserWorkspace {
		return &domain.UserWorkspace{
			UserID:      "u1",
			WorkspaceID: ingestWorkspaceID,
			Role:        "member",
			Permissions: forceGranted(permissions),
		}
	}
	ingestOne := func(f *ingestFixture) (*domain.DeliveryEventCounts, error) {
		return f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID,
			[]domain.DeliveryEventIngest{event(domain.DeliveryEventBounceHard, "player@example.com", time.Now())})
	}
	requirePermissionError := func(t *testing.T, err error, resource domain.PermissionResource) {
		t.Helper()
		require.Error(t, err)
		var permErr *domain.PermissionError
		require.True(t, errors.As(err, &permErr), "want a permission error, got %v", err)
		assert.Equal(t, resource, permErr.Resource)
		assert.Equal(t, domain.PermissionTypeWrite, permErr.Permission)
	}

	t.Run("a read-only member is refused although it holds the force-granted webhook-events write", func(t *testing.T) {
		readOnly := member(domain.NewEmptyPermissions())
		for _, resource := range domain.AllPermissionResources {
			readOnly.Permissions[resource] = domain.ResourcePermissions{Read: true}
		}
		readOnly.Permissions[domain.PermissionResourceWebhookEvents] = domain.ResourcePermissions{Read: true, Write: true}
		require.True(t, readOnly.HasPermission(domain.PermissionResourceWebhookEvents, domain.PermissionTypeWrite),
			"the premise: every saved set holds webhook-events write")
		f := newIngestFixture(t, readOnly)

		counts, err := ingestOne(f)

		assert.Nil(t, counts)
		requirePermissionError(t, err, domain.PermissionResourceLists)
	})

	t.Run("lists write without contacts write is refused", func(t *testing.T) {
		f := newIngestFixture(t, member(domain.UserPermissions{
			domain.PermissionResourceLists:    {Read: true, Write: true},
			domain.PermissionResourceContacts: {Read: true},
		}))

		counts, err := ingestOne(f)

		assert.Nil(t, counts)
		requirePermissionError(t, err, domain.PermissionResourceContacts)
	})

	t.Run("contacts write without lists write is refused", func(t *testing.T) {
		f := newIngestFixture(t, member(domain.UserPermissions{
			domain.PermissionResourceLists:    {Read: true},
			domain.PermissionResourceContacts: {Read: true, Write: true},
		}))

		counts, err := ingestOne(f)

		assert.Nil(t, counts)
		requirePermissionError(t, err, domain.PermissionResourceLists)
	})

	t.Run("lists write and contacts write ingest, with no webhook-events grant at all", func(t *testing.T) {
		writer := member(domain.UserPermissions{
			domain.PermissionResourceLists:    {Read: true, Write: true},
			domain.PermissionResourceContacts: {Read: true, Write: true},
		})
		writer.Permissions[domain.PermissionResourceWebhookEvents] = domain.ResourcePermissions{}
		f := newIngestFixture(t, writer)
		f.noStoredEvents()
		f.messageHistory.EXPECT().
			FindRecentMessagesSentToBatch(gomock.Any(), ingestWorkspaceID, gomock.Any(), gomock.Any(), gomock.Any()).
			Return([][]*domain.MessageHistory{}, nil).AnyTimes()

		counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID,
			[]domain.DeliveryEventIngest{event(domain.DeliveryEventDelivered, "player@example.com", time.Now())})

		require.NoError(t, err)
		assert.Equal(t, &domain.DeliveryEventCounts{Unmatched: 1}, counts)
	})

	t.Run("a nil membership is denied, not waved through", func(t *testing.T) {
		f := newIngestFixture(t, nil)

		counts, err := ingestOne(f)

		require.Error(t, err)
		assert.Nil(t, counts)
		assert.IsType(t, &domain.PermissionError{}, err)
	})
}

// TestIngestDeliveryEvents_CountsInvalid: an event that names no message and no
// address, or carries an unknown type or a provider outside the closed set, is
// counted invalid; the rest of the batch still goes through.
func TestIngestDeliveryEvents_CountsInvalid(t *testing.T) {
	f := newIngestFixture(t, ingestMember())
	f.noStoredEvents()

	valid := event(domain.DeliveryEventDelivered, "player@example.com", f.now)
	valid.MessageID = "msg-1"
	invalidType := domain.DeliveryEventIngest{
		ContactEmail:    "ghost@example.com",
		EventTime:       f.now,
		Type:            "opened",
		Provider:        "unione",
		ProviderEventID: "evt-bad-type",
	}
	invalidProvider := domain.DeliveryEventIngest{
		ContactEmail:    "ghost@example.com",
		EventTime:       f.now,
		Type:            domain.DeliveryEventDelivered,
		Provider:        "sendgrid",
		ProviderEventID: "evt-bad-provider",
	}

	f.messageHistory.EXPECT().
		GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
		Return(map[string]string{"msg-1": "player@example.com"}, nil)
	f.storeEventsReturning(nil)
	f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).Return(nil)
	f.markEffectsApplied()

	counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID,
		[]domain.DeliveryEventIngest{valid, invalidType, invalidProvider})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Matched: 1, Invalid: 2}, counts)
}

// TestIngestDeliveryEvents_ProviderIsNormalized: the provider is trimmed and
// lowercased before anything reads it, so a replay in a different spelling is
// the same event — a duplicate, not a second stored row.
func TestIngestDeliveryEvents_ProviderIsNormalized(t *testing.T) {
	f := newIngestFixture(t, ingestMember())

	e := event(domain.DeliveryEventDelivered, "player@example.com", f.now)
	e.MessageID = "msg-1"
	padded := e
	padded.Provider = "  UniOne  "

	id := deliveryEventID("unione", e.ProviderEventID)
	applied := deliveryEventToStored(e, id, &domain.MessageHistory{ID: "msg-1", ContactEmail: "player@example.com"})
	applied.RawPayload = `{"effects_applied": true}`
	f.repo.EXPECT().
		GetEventsByIDs(gomock.Any(), ingestWorkspaceID, []string{id}).
		Return(map[string]*domain.InboundWebhookEvent{id: applied}, nil)

	counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID,
		[]domain.DeliveryEventIngest{padded})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Duplicate: 1}, counts)
}

// TestIngestDeliveryEvents_EffectsFailureIsRetriedOnReplay pins the atomicity of
// store and effects: when the effects fail after the insert, the stored row is
// left without its marker, and the retry — a replay the counts read as a
// duplicate — applies the effects and sets it. With the round-1 flow the retry
// saw a stored id, did nothing, and the event's effects were lost forever.
func TestIngestDeliveryEvents_EffectsFailureIsRetriedOnReplay(t *testing.T) {
	e := event(domain.DeliveryEventDelivered, "player@example.com", time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	e.MessageID = "msg-1"
	id := deliveryEventID(e.Provider, e.ProviderEventID)

	// First attempt: the insert wins, the effects fail.
	f := newIngestFixture(t, ingestMember())
	f.noStoredEvents()
	f.messageHistory.EXPECT().
		GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
		Return(map[string]string{"msg-1": "player@example.com"}, nil)
	f.storeEventsReturning(nil)
	f.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
		Return(errors.New("database is down"))
	// The marker write never runs: the effects failed.

	_, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
	require.Error(t, err)

	// The retry finds the stored row with its marker unset, applies the effects
	// it never got, and marks them applied.
	retry := newIngestFixture(t, ingestMember())
	unapplied := deliveryEventToStored(e, id, &domain.MessageHistory{ID: "msg-1", ContactEmail: "player@example.com"})
	retry.repo.EXPECT().
		GetEventsByIDs(gomock.Any(), ingestWorkspaceID, []string{id}).
		Return(map[string]*domain.InboundWebhookEvent{id: unapplied}, nil)
	retry.messageHistory.EXPECT().SetStatusesIfNotSet(gomock.Any(), ingestWorkspaceID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, updates []domain.MessageEventUpdate) error {
			require.Len(t, updates, 1)
			assert.Equal(t, "msg-1", updates[0].ID)
			assert.Equal(t, domain.MessageEventDelivered, updates[0].Event)
			return nil
		})
	retry.repo.EXPECT().
		MarkDeliveryEventEffectsApplied(gomock.Any(), ingestWorkspaceID, []string{id}).
		Return(nil)

	counts, err := retry.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Duplicate: 1}, counts)
}

// TestIngestDeliveryEvents_LostInsertRaceAppliesNothing: when a concurrent
// request inserted the same event first, the insert returns nothing for this
// one, so it applies no effects at all — exactly one of the two does.
func TestIngestDeliveryEvents_LostInsertRaceAppliesNothing(t *testing.T) {
	f := newIngestFixture(t, ingestMember())
	f.noStoredEvents()

	e := event(domain.DeliveryEventBounceHard, "player@example.com", time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC))
	e.MessageID = "msg-1"

	f.messageHistory.EXPECT().
		GetRecipients(gomock.Any(), ingestWorkspaceID, []string{"msg-1"}).
		Return(map[string]string{"msg-1": "player@example.com"}, nil)
	f.repo.EXPECT().
		StoreEventsReturningInserted(gomock.Any(), ingestWorkspaceID, gomock.Any()).
		Return(map[string]bool{}, nil)
	// No SetStatusesIfNotSet, no MarkEmailsAsBounced, no marker write: gomock
	// fails the test if any of them is called.

	counts, err := f.service.IngestDeliveryEvents(context.Background(), ingestWorkspaceID, []domain.DeliveryEventIngest{e})
	require.NoError(t, err)
	assert.Equal(t, &domain.DeliveryEventCounts{Duplicate: 1}, counts)
}
