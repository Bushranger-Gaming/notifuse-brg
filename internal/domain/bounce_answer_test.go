package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The five answers (dead, full, spam, ours, later) and the one nobody can give (unknown) are
// read from the class of a bounce text, with two refinements from the text itself: a
// recipient_side text is dead or full, and an unknown text can be later. The class and the
// behaviour never change with the answer.

// TestBounceAnswerOf_ClassTable pins the answer of every class in the table.
func TestBounceAnswerOf_ClassTable(t *testing.T) {
	tests := []struct {
		reason string
		class  string
		answer BounceAnswer
	}{
		{"hardbounce unione err_user_unknown: 550 5.1.1 user does not exist", "recipient_side", BounceAnswerDead},
		{"hardbounce unione err_unknown: 554 5.7.1 rejected by rspamd filter", "content_rejected", BounceAnswerSpam},
		{"hardbounce unione err_spam_rejected: 550 5.7.0 Rejected by spam filter", "content_rejected", BounceAnswerSpam},
		{"hardbounce bird 550 5.7.26 Unauthenticated email from domain example.com. This message does not pass our DMARC requirements", "authentication_failed", BounceAnswerOurs},
		{"hardbounce bird 550 5.7.606 Access denied, banned sending IP", "microsoft_banned_sender", BounceAnswerOurs},
		{"hardbounce unione err_delivery_failed: 550 5.7.1 Message rejected: sender domain is blocklisted", "sender_blocklisted", BounceAnswerOurs},
		{"hardbounce bird 550 4.1.8 <promo@sender.example>: sender rejected, domain of sender address does not resolve", "sender_domain_unresolvable", BounceAnswerOurs},
		{"err_will_retry: 421 4.7.0 [TSS04] Messages from 192.0.2.1 temporarily deferred", "deferral_only", BounceAnswerLater},
		{"hardbounce unione <tok>", "unknown", BounceAnswerUnknown},
		{"", "unknown", BounceAnswerUnknown},
		{"550 mailbox blocked", "unknown", BounceAnswerUnknown},
		// A text nobody knows keeps being unknown, whatever else the provider says.
		{"softbounce unione skip_dup_unreachable", "unknown", BounceAnswerUnknown},
		{"hardbounce unione err_delivery_failed: bounce-queue;reply:554 5.7.1 <<addr>>: Relay access denied", "unknown", BounceAnswerUnknown},
		{"hardbounce unione 4.4.7 delivery time expired", "unknown", BounceAnswerUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			assert.Equal(t, tt.class, classifyBounceReason(tt.reason))
			assert.Equal(t, tt.answer, BounceAnswerOf(tt.reason))
		})
	}
}

// TestBounceAnswerOf_DeadOrFull pins the short pattern list that tells a full mailbox from a
// dead one inside the class recipient_side: a full word makes it full, a no-such-user word
// beside it makes it dead, and the one text that says "inactive" and is full anyway stays full.
func TestBounceAnswerOf_DeadOrFull(t *testing.T) {
	tests := []struct {
		name   string
		reason string
		answer BounceAnswer
	}{
		// Each way a full mailbox is worded, in a text the class reads as recipient-side.
		{"5.2.2", "hardbounce unione err_unknown: 552 5.2.2 mailbox rejected the message", BounceAnswerFull},
		{"4.2.2", "hardbounce unione err_unknown: 452 4.2.2 try later", BounceAnswerFull},
		{"err_mailbox_full", "hardbounce unione err_mailbox_full: 552 mailbox", BounceAnswerFull},
		{"over quota", "hardbounce unione 552 user is over quota", BounceAnswerFull},
		{"quota exceeded", "hardbounce unione 552 5.2.2 Recipient mailbox quota exceeded", BounceAnswerFull},
		{"mailbox full", "hardbounce unione 552 5.2.2 mailbox full", BounceAnswerFull},
		{"mailbox is full", "hardbounce unione 552 5.2.2 the mailbox is full", BounceAnswerFull},
		{"out of storage", "hardbounce unione 452 the recipient's inbox is out of storage space", BounceAnswerFull},
		{"live: full with the recipient address rejected prefix",
			"hardbounce unione err_mailbox_full: 552 5.2.2 <<addr>>: Recipient address rejected: Recipient mailbox quota exceeded", BounceAnswerFull},
		// A no-such-user word, with or without a full word beside it, is dead.
		{"user unknown", "hardbounce unione err_user_unknown: 550 5.1.1 user unknown", BounceAnswerDead},
		{"both words: dead wins", "hardbounce unione 552 5.2.2 over quota, and 550 5.1.1 user unknown", BounceAnswerDead},
		{"full prefix, address does not exist", "hardbounce unione err_mailbox_full: 550 5.1.1 the address does not exist", BounceAnswerDead},
		{"quota word, mailbox disabled", "hardbounce unione 552 5.2.2 over quota, this mailbox is disabled", BounceAnswerDead},
		{"quota word, inactive email address", "hardbounce unione 552 5.2.2 over quota: inactive email address", BounceAnswerDead},
		{"quota word, err_user_inactive", "hardbounce unione err_user_inactive: 552 5.2.2 over quota", BounceAnswerDead},
		{"5.2.1 is a disabled mailbox, not a full one", "hardbounce unione 550 5.2.1 mailbox disabled", BounceAnswerDead},
		// The one exception: "out of storage space and inactive" is a full mailbox.
		{"out of storage space and inactive",
			"hardbounce unione err_mailbox_full: 552 5.2.2 The recipient's inbox is out of storage space and inactive. Please direct the recipient to <url> <id>-<tok>.17 - gsmtp", BounceAnswerFull},
		// The exception is that phrase and no more: another inactive is a dead mailbox.
		{"inactive elsewhere", "hardbounce unione err_mailbox_full: 552 5.2.2 out of storage space and inactive. The mailbox is inactive", BounceAnswerDead},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			class, behaviour := ClassifyBounceReason(tt.reason)
			assert.Equal(t, "recipient_side", class, "dead and full are one class")
			assert.True(t, behaviour.Suppress, "dead and full both block the person, as before")
			assert.True(t, behaviour.Advance)
			assert.Equal(t, tt.answer, BounceAnswerOf(tt.reason))
		})
	}
}

// A full word is read only inside the class recipient_side: a text the class does not know as
// recipient-side stays unknown, with the behaviour it has today.
func TestBounceAnswerOf_FullWordAloneIsNoRecipientSide(t *testing.T) {
	for _, reason := range []string{
		"hardbounce unione 552 mailbox full",
		"hardbounce unione 552 the mailbox is full",
		"hardbounce unione 552 quota exceeded",
	} {
		class, behaviour := ClassifyBounceReason(reason)
		assert.Equal(t, "unknown", class, reason)
		assert.True(t, behaviour.Suppress, reason)
		assert.Equal(t, BounceAnswerUnknown, BounceAnswerOf(reason), reason)
	}
}

// TestBounceAnswerOf_LaterForUnknown pins rule 3: a text of the class unknown that carries
// err_will_retry anywhere, a 421 or a 4.7.x code answers "later", and one that carries none of
// the three does not. Its class and behaviour stay what they were: only the answer is new.
func TestBounceAnswerOf_LaterForUnknown(t *testing.T) {
	later := []struct {
		name   string
		reason string
	}{
		// err_will_retry never matched the stored text: it starts with "softbounce unione".
		{"err_will_retry in the stored text", "softbounce unione err_will_retry: 451 please come back later"},
		{"err_will_retry, nothing else", "softbounce unione err_will_retry: the provider will try again"},
		{"a 421 reply", "softbounce unione 421 service not available, closing channel"},
		{"a 421 reply with a hyphen", "softbounce unione 421-service not available"},
		{"a 421 at the end", "softbounce unione reply 421"},
		{"a 4.7.0 code", "softbounce unione 451 4.7.0 temporary system problem"},
		{"a 4.7.1 code", "softbounce unione 450 4.7.1 greylisted, try again later"},
		{"a 4.7.28 code", "softbounce unione 450 4.7.28 rate limited"},
	}
	for _, tt := range later {
		t.Run(tt.name, func(t *testing.T) {
			class, behaviour := ClassifyBounceReason(tt.reason)
			assert.Equal(t, "unknown", class, "the class of such a text does not change")
			assert.Equal(t, BounceClassBehaviour{Suppress: true, Advance: true}, behaviour, "nor does its behaviour")
			assert.Equal(t, BounceAnswerLater, BounceAnswerOf(tt.reason))
		})
	}

	notLater := []struct {
		name   string
		reason string
	}{
		{"no code", "softbounce unione temporary local problem"},
		{"a 4.4.7 delivery time expired stays unknown until step 4", "softbounce unione 4.4.7 delivery time expired"},
		{"a 5.7.1 is not a 4.7.x", "hardbounce unione 550 5.7.1 relay access denied"},
		{"a 421 inside another number", "softbounce unione ref 14217 failed"},
		{"a 421 inside an id", "softbounce unione id a421b failed"},
		{"a 4.7 with no third part", "softbounce unione release 4.7 failed"},
		{"skip_dup_temp_unreachable", "softbounce unione skip_dup_temp_unreachable"},
		{"skip_dup_unreachable", "softbounce unione skip_dup_unreachable"},
		{"turn on SMTP Authentication", "hardbounce unione 530 Please turn on SMTP Authentication in your mail client"},
	}
	for _, tt := range notLater {
		t.Run(tt.name, func(t *testing.T) {
			class, _ := ClassifyBounceReason(tt.reason)
			assert.Equal(t, "unknown", class)
			assert.Equal(t, BounceAnswerUnknown, BounceAnswerOf(tt.reason))
		})
	}
}

// The "later" hint is read only for the class unknown: a text another class has already
// claimed keeps that class's answer, 421 or 4.7.x or not.
func TestBounceAnswerOf_LaterHintOnlyForUnknown(t *testing.T) {
	tests := []struct {
		reason string
		class  string
		answer BounceAnswer
	}{
		{"softbounce unione 421 4.2.2 over quota", "recipient_side", BounceAnswerFull},
		{"softbounce unione 421 4.7.1 user unknown", "recipient_side", BounceAnswerDead},
		{"softbounce unione 451 4.7.650 the mail server encountered an unexpected error", "microsoft_banned_sender", BounceAnswerOurs},
		{"softbounce unione err_spam_rejected: 421 4.7.1 rejected by spam filter", "content_rejected", BounceAnswerSpam},
		{"err_will_retry: 421 4.7.28 Gmail has detected an unusual rate of mail", "deferral_only", BounceAnswerLater},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			assert.Equal(t, tt.class, classifyBounceReason(tt.reason))
			assert.Equal(t, tt.answer, BounceAnswerOf(tt.reason))
		})
	}
}

// TestBounceAnswerOf_BehaviourDoesNotMove pins the point of the step: the answer is new and
// nothing it adds changes what a bounce does. For every text the behaviour ClassifyBounceReason
// returns is the one the class has in the table, whatever BounceAnswerOf says of it.
func TestBounceAnswerOf_BehaviourDoesNotMove(t *testing.T) {
	reasons := []string{
		"hardbounce unione err_mailbox_full: 552 5.2.2 user is over quota",
		"hardbounce unione err_user_unknown: 550 5.1.1 user does not exist",
		"softbounce unione err_will_retry: 451 try later",
		"softbounce unione 421 service not available",
		"softbounce unione 4.7.1 greylisted",
		"hardbounce unione err_spam_rejected: 550 5.7.0 Rejected by spam filter",
		"hardbounce bird 550 5.7.606 Access denied, banned sending IP",
		"err_will_retry: 421 4.7.0 temporarily deferred",
		"hardbounce unione <tok>",
		"",
	}
	for _, reason := range reasons {
		class, behaviour := ClassifyBounceReason(reason)
		assert.Equal(t, bounceClassBehaviours[class].Behaviour, behaviour, reason)
	}
}

// ClassifyBounceEvent carries the answer of the stored reason, the one BounceAnswerOf gives.
func TestClassifyBounceEvent_CarriesTheAnswer(t *testing.T) {
	events := []struct {
		in     BounceInput
		answer BounceAnswer
	}{
		{BounceInput{Provider: EmailProviderKindSMTP, Type: "hardbounce", Subtype: "unione", Diagnostic: "err_user_unknown: 550 5.1.1 user unknown"}, BounceAnswerDead},
		{BounceInput{Provider: EmailProviderKindSMTP, Type: "hardbounce", Subtype: "unione", Diagnostic: "err_mailbox_full: 552 5.2.2 user is over quota"}, BounceAnswerFull},
		{BounceInput{Provider: EmailProviderKindSMTP, Type: "hardbounce", Subtype: "unione", Diagnostic: "err_spam_rejected: 554 5.7.1 [HM08] Message rejected due to local policy"}, BounceAnswerSpam},
		{BounceInput{Provider: EmailProviderKindSMTP, Type: "hardbounce", Subtype: "unione", Diagnostic: "err_delivery_failed: 550 5.7.1 sender domain is blocklisted"}, BounceAnswerOurs},
		{BounceInput{Provider: EmailProviderKindSMTP, Type: "softbounce", Subtype: "unione", Diagnostic: "err_will_retry: 451 try later"}, BounceAnswerLater},
		{BounceInput{Provider: EmailProviderKindSMTP, Type: "hardbounce", Subtype: "unione", Diagnostic: "Relay access denied"}, BounceAnswerUnknown},
	}
	for _, tt := range events {
		verdict := ClassifyBounceEvent(tt.in)
		assert.Equal(t, tt.answer, verdict.Answer, verdict.Reason)
		assert.Equal(t, BounceAnswerOf(verdict.Reason), verdict.Answer)
	}
}
