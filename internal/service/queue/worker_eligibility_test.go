package queue

import (
	"errors"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// eligibilityRules is the casino's send-time rule set: self-excluded and account-disabled
// block, marketing-allowed is required, and both queued sources are checked.
func eligibilityRules(enabled bool) *domain.SendingRules {
	return &domain.SendingRules{
		SendTimeEligibility: domain.SendTimeEligibilityRule{
			Enabled: enabled,
			Sources: []domain.EmailQueueSourceType{
				domain.EmailQueueSourceBroadcast, domain.EmailQueueSourceAutomation,
			},
			Rules: []domain.SendTimeEligibilityCheck{
				{Field: "custom_string_3", BlockIfEquals: []string{"true"}},
				{Field: "custom_string_5", BlockIfEquals: []string{"true"}},
				{Field: "custom_string_4", RequireEquals: []string{"true"}},
			},
		},
	}
}

// eligibilityWorkspace is a one-integration workspace whose sending rules carry the
// eligibility block, switched on or off.
func eligibilityWorkspace(rules *domain.SendingRules) *domain.Workspace {
	return &domain.Workspace{
		ID: "ws-1",
		Settings: domain.WorkspaceSettings{
			SendingRules: rules,
		},
		Integrations: []domain.Integration{
			emailIntegration("ses-1", domain.EmailProviderKindSES, 6000),
		},
	}
}

// eligibilityContact answers the contact row the worker should read for a queued email,
// with the three flags the rule set reads set as given (nil means unset).
func eligibilityContact(selfExcluded, marketingAllowed, accountDisabled *string) *domain.Contact {
	toNullable := func(v *string) *domain.NullableString {
		if v == nil {
			return nil
		}
		return &domain.NullableString{String: *v}
	}
	return &domain.Contact{
		CustomString3: toNullable(selfExcluded),
		CustomString4: toNullable(marketingAllowed),
		CustomString5: toNullable(accountDisabled),
	}
}

func str(v string) *string { return &v }

// expectContactRead wires the one contact read a checked row performs.
func expectContactRead(lt *laneTest, contact *domain.Contact, err error) *gomock.Call {
	return lt.contacts.EXPECT().
		GetContactByEmail(gomock.Any(), "ws-1", "ses-1-row-000@example.com").
		Return(contact, err)
}

// assertSkippedAtSendTime holds what every settled skip looks like: no provider call (a
// gomock test fails on one that was not expected), no retry, no provider failure, and one
// message_history row carrying the reason.
func assertSkippedAtSendTime(t *testing.T, lt *laneTest, reasonPart string) {
	t.Helper()

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"), "the row is removed from the queue as not sent")
	assert.Equal(t, 0, lt.queue.failedCount("ses-1"), "a skip is not a failure of the provider or the row")
	assert.Equal(t, 0, lt.queue.claimReleasedCount("ses-1"), "a skip is not retried")
	assert.Equal(t, 0, lt.queue.pending(), "nothing is left waiting")

	messages := lt.historyMessages()
	require.Len(t, messages, 1, "one message_history row records the skip")
	require.NotNil(t, messages[0].StatusInfo)
	assert.Contains(t, *messages[0].StatusInfo, reasonPart)
	assert.NotNil(t, messages[0].FailedAt, "the skip reads as a not-sent outcome, not as a sent one")
	assert.False(t, lt.w.GetCircuitBreakerStats()["ses-1"].IsOpen, "the breaker never hears of a skip")
}

// A self-excluded player is not mailed, even though the row was queued when they were
// eligible: the send-time check reads the contact's current row and settles the row as
// skipped, without a provider call, a retry, or anything counted against the provider.
func TestEmailQueueWorker_SendTimeEligibility_BlocksAtSendTime(t *testing.T) {
	cases := []struct {
		name    string
		contact *domain.Contact
		reason  string
	}{
		{
			name:    "self-excluded after queueing",
			contact: eligibilityContact(str("true"), str("true"), str("false")),
			reason:  "skipped: not eligible at send time (custom_string_3)",
		},
		{
			name:    "account disabled after queueing",
			contact: eligibilityContact(str("false"), str("true"), str("true")),
			reason:  "skipped: not eligible at send time (custom_string_5)",
		},
		{
			name:    "marketing no longer allowed",
			contact: eligibilityContact(str("false"), str("false"), str("false")),
			reason:  "skipped: not eligible at send time (custom_string_4)",
		},
		{
			name:    "marketing allowed never set: fail closed",
			contact: eligibilityContact(str("false"), nil, str("false")),
			reason:  "skipped: not eligible at send time (custom_string_4)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
			lt.w.SetContactRepo(lt.contacts)
			expectContactRead(lt, tc.contact, nil).Times(1)

			within(t, 5*time.Second, func() {
				lt.w.processWorkspace(eligibilityWorkspace(eligibilityRules(true)))
			})

			assertSkippedAtSendTime(t, lt, tc.reason)
		})
	}
}

// An eligible contact is sent, and the send itself is exactly the send it always was.
func TestEmailQueueWorker_SendTimeEligibility_EligibleIsSent(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	lt.w.SetContactRepo(lt.contacts)
	expectContactRead(lt, eligibilityContact(str("false"), str("true"), str("false")), nil).Times(1)
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(eligibilityRules(true)))
	})

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
	messages := lt.historyMessages()
	require.Len(t, messages, 1)
	assert.Nil(t, messages[0].StatusInfo, "a sent email records no failure")
}

// A workspace that never switched the rules on keeps the behaviour it always had: the
// flags say excluded and the email goes out, and the contact is not even read.
func TestEmailQueueWorker_SendTimeEligibility_DisabledSendsAsBefore(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	lt.w.SetContactRepo(lt.contacts)
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(eligibilityRules(false)))
	})

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"), "the old behaviour: queued and filtered at queue time is enough")
}

// Mail of a source the rule set does not name is never checked. Transactional mail cannot
// sit in this queue at all, so the same guarantee is proven with a source the rule set
// leaves out: the contact is not read and the email is sent.
func TestEmailQueueWorker_SendTimeEligibility_UnnamedSourceIsNeverChecked(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	lt.w.SetContactRepo(lt.contacts)
	lt.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).Return(nil)

	rules := eligibilityRules(true)
	rules.SendTimeEligibility.Sources = []domain.EmailQueueSourceType{domain.EmailQueueSourceBroadcast}
	entry := queuedRows("ses-1", 1)[0]
	entry.SourceType = "transactional"
	lt.queue.rows = []*domain.EmailQueueEntry{entry}

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(rules))
	})

	assert.Equal(t, 1, lt.queue.sentCount("ses-1"))
}

// A contact that cannot be read is not sent — but a database error is temporary, so the
// row is released with its attempt returned and retried later, not settled and not failed.
func TestEmailQueueWorker_SendTimeEligibility_ContactReadErrorIsRetried(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	lt.w.SetContactRepo(lt.contacts)
	expectContactRead(lt, nil, errors.New("database is restarting"))

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(eligibilityRules(true)))
	})

	assert.Equal(t, 0, lt.queue.sentCount("ses-1"), "fail closed: nothing was sent")
	assert.Equal(t, 1, lt.queue.claimReleasedCount("ses-1"), "the claim is given back for a later round")
	assert.Equal(t, 1, lt.queue.pending(), "the row is still waiting to be sent")
	assert.Equal(t, 0, lt.queue.failedCount("ses-1"))
	assert.Empty(t, lt.historyMessages(), "a temporary failure records no outcome")
}

// A contact that no longer exists is settled as skipped, like a rule that blocks: not
// retried, with the reason on the message_history row.
func TestEmailQueueWorker_SendTimeEligibility_MissingContactIsSettled(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	lt.w.SetContactRepo(lt.contacts)
	expectContactRead(lt, nil, domain.ErrContactNotFound)

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(eligibilityRules(true)))
	})

	assertSkippedAtSendTime(t, lt, "skipped: contact not found at send time")
}

// A blocked automation email settles the way any other not-sent automation email does: the
// journey owes nothing further (its email node completed when the row was enqueued), the
// row is removed without a retry, and no failure callback fires. The worker here has no
// automation repository at all, so a journey interaction would fail the test outright.
func TestEmailQueueWorker_SendTimeEligibility_AutomationBlockedSettlesLikeNotSent(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)
	lt.w.SetContactRepo(lt.contacts)
	expectContactRead(lt, eligibilityContact(str("true"), str("true"), str("false")), nil).Times(1)

	entry := queuedRows("ses-1", 1)[0]
	entry.SourceType = domain.EmailQueueSourceAutomation
	lt.queue.rows = []*domain.EmailQueueEntry{entry}

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(eligibilityRules(true)))
	})

	assertSkippedAtSendTime(t, lt, "skipped: not eligible at send time (custom_string_3)")
}

// The rules on with no contact repository wired must not quietly send unchecked: the row
// is held (released for retry) and the misconfiguration is said loudly.
func TestEmailQueueWorker_SendTimeEligibility_NoContactRepoFailsClosed(t *testing.T) {
	lt := newLaneTest(t, DefaultWorkerConfig(), queuedRows("ses-1", 1)...)

	within(t, 5*time.Second, func() {
		lt.w.processWorkspace(eligibilityWorkspace(eligibilityRules(true)))
	})

	assert.Equal(t, 0, lt.queue.sentCount("ses-1"), "fail closed: nothing was sent unchecked")
	assert.Equal(t, 1, lt.queue.claimReleasedCount("ses-1"))
	assert.Equal(t, 1, lt.queue.pending())
}
