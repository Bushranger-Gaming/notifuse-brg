package domain

import (
	"fmt"
	"regexp"
	"strings"
)

// Bounce classification, the one home of the TEXT of a bounce.
//
// Two questions are asked of a bounce, and both are answered in this package and nowhere else:
//
//   - How permanent is it? bounce_classification.go reads the provider's own fields (type,
//     subtype, SMTP diagnostic) and answers Hard, SoftCount or SoftIgnore: ClassifyBounce.
//   - Whose fault is it, and what does it do to the player and their journey? This file reads
//     the reason text the message stores ("<type> <subtype> <diagnostic>") and sorts it into a
//     class with a behaviour: ClassifyBounceReason. A bad-address bounce (the mailbox does not
//     exist, is disabled, is full, ...) is about the recipient: the contact is suppressed and
//     the flow moves on. A sender-side rejection — the recipient refused the mail because of
//     who sent it — follows the sender: the player is not given up on, and the email is worth
//     one retry from another sender of its pool. A content rejection judged the mail itself,
//     which the owner's ruling (kp1's Gmail 5.7.1 "unsolicited" and Microsoft HM08 are
//     domain-driven; the SAME template lands in the inbox from kp2) reads as "our sending
//     domain, not their mailbox": the address is fine (no suppression) and the email gets the
//     same one retry, sent from a sender on ANOTHER sender domain when the pool has one — but
//     never a hold: once that retry is spent, the flow advances.
//
// ClassifyBounceEvent answers both for one event in one call, with the stored reason built in
// one place (BounceInput.StoredReason), so the ingest and the flow's delay, which reads the
// stored text later, cannot disagree about a bounce. The patterns below are the only list of
// bounce text signatures in the code base; the retry-exhausted check of the structural
// classifier lives here too.

// senderRejectionPattern is one signature of a sender-side rejection: a name for
// the delay node's output, and the pattern a bounce reason is matched with
// (case-insensitively, on the whole status_info the message stored).
type senderRejectionPattern struct {
	name    string
	pattern *regexp.Regexp
}

// recipientSideBouncePatterns is the first look of the classification: a reason
// that carries one of these codes, phrases or UniOne prefixes is about the
// RECIPIENT — its mailbox, its routing or its own rules — and is never read as a
// sender-side rejection, whatever else it mentions. This is what keeps a
// diagnostic that merely appends SPF/DKIM results to a 5.1.1 bounce, or a Domino
// "recipient not listed in public Name & Address Book", on the recipient's side.
var recipientSideBouncePatterns = []*regexp.Regexp{
	// Enhanced status codes that name the recipient's mailbox or its routing:
	// 5.1.x addressing, 5.2.1 disabled, 5.2.2 and 4.2.2 mailbox full, 5.4.4 no
	// route. (5.5.0 counts only with "user unknown", which the phrase pattern
	// below carries.)
	regexp.MustCompile(`\b5\.1\.(?:0|1|2|6|10)\b|\b5\.2\.[12]\b|\b4\.2\.2\b|\b5\.4\.4\b`),
	// Phrases a recipient-side bounce says, whatever the code: a dead or closed
	// mailbox, an address the recipient's own rules refuse, a quota, a domain
	// without mail hosts. "not listed in" is Domino's "recipient not listed in
	// public Name & Address Book" — user unknown, despite the word "listed".
	regexp.MustCompile(`(?i)\b(?:user unknown|does not exist|no such user|mailbox unavailable|mailbox not found|not listed in|account disabled|mailbox is disabled|inactive email address|recipient address rejected|no longer on system|recipient is invalid|over quota|out of storage|no such domain|no mail hosts)\b`),
	// More ways the same refusal is worded: the recipient does not exist, said
	// the other way round ("unknown recipient", "recipient unknown", "unknown
	// user", "user not found", "recipient not found", "no such recipient"), a
	// mailbox that is not there ("no mailbox", "invalid mailbox"), an address the
	// server refuses ("invalid recipient", "invalid address").
	regexp.MustCompile(`(?i)\b(?:unknown recipient|recipient unknown|unknown user|user not found|recipient not found|no such recipient|no mailbox|invalid mailbox|invalid recipient|invalid address)\b`),
	// A bare "address rejected" is a bad recipient address too ("550 <addr>:
	// address rejected"), but not Postfix's "Sender address rejected: ...", which
	// is about the sender; the phrase is read on the text with that one removed
	// (see senderAddressRejectedPhrase in classifyBounceReason).
	regexp.MustCompile(`(?i)\baddress rejected\b`),
	// UniOne's own classification prefixes for the recipient-side classes.
	regexp.MustCompile(`\berr_user_unknown\b|\berr_user_inactive\b|\berr_mailbox_full\b|\berr_domain_inactive\b`),
}

// BounceAnswer is the short answer a bounce gives the rest of the system, whatever the words
// of its text: dead (the address does not take mail: block it), full (the mailbox is full:
// block it, as before), spam (the recipient judged the mail: no block, one try from another
// sender domain), ours (the recipient refused us, the sender: no block, try another sender,
// else wait), later (a deferral: nothing) or unknown (a text nobody knows: it blocks when the
// provider says final, as before, and is counted).
type BounceAnswer string

const (
	BounceAnswerDead    BounceAnswer = "dead"
	BounceAnswerFull    BounceAnswer = "full"
	BounceAnswerSpam    BounceAnswer = "spam"
	BounceAnswerOurs    BounceAnswer = "ours"
	BounceAnswerLater   BounceAnswer = "later"
	BounceAnswerUnknown BounceAnswer = "unknown"
)

// bounceClassRuling is one row of the table: the answer a class gives and the behaviour it has.
// The answer of recipient_side (dead or full) and of unknown (unknown or later) is refined from
// the text by BounceAnswerOf; the row holds the default.
type bounceClassRuling struct {
	Answer    BounceAnswer
	Behaviour BounceClassBehaviour
}

// BounceClassBehaviour is what a bounce of a class does: whether the contact is
// suppressed, whether the email is worth one retry from another sender of its
// pool, and whether the flow advances past it once that retry is spent (or when
// there is no pool to pick another sender from) instead of being held.
// LogAsContent names the content class explicitly — the retry it gets prefers a
// sender on another sender domain, and the passes that judge it carry the
// content mark — rather than inferring it from the other fields.
type BounceClassBehaviour struct {
	Suppress     bool
	Retry        bool
	Advance      bool
	LogAsContent bool
}

// bounceClassBehaviours is the one table of what each class answers and does. The
// sender-side classes (authentication_failed, microsoft_banned_sender,
// sender_blocklisted, sender_domain_unresolvable) retry the email and, once that
// one retry is spent, hold the journey for an hourly re-check; recipient_side
// and unknown — a reason nobody recognises is treated as recipient-side, because
// the alternative, retrying and not suppressing on a guess, is what a false
// positive would do — suppress the contact and advance; content_rejected follows
// the owner's ruling (kp1's Gmail "unsolicited" and Microsoft HM08 rejections
// are domain-driven; the same template lands from kp2): no suppression (the
// filter judged the mail, not the address), one retry from another sender — a
// sender on a different sender domain when the pool has one — and then ADVANCE:
// the journey is never held for content. deferral_only carries no effect of its
// own, and never reaches the delay's judgement anyway — a deferral alone sets no
// bounced_at, which is the only place the delay classifies.
var bounceClassBehaviours = map[string]bounceClassRuling{
	"recipient_side":             {Answer: BounceAnswerDead, Behaviour: BounceClassBehaviour{Suppress: true, Advance: true}},
	"unknown":                    {Answer: BounceAnswerUnknown, Behaviour: BounceClassBehaviour{Suppress: true, Advance: true}},
	"authentication_failed":      {Answer: BounceAnswerOurs, Behaviour: BounceClassBehaviour{Retry: true}},
	"microsoft_banned_sender":    {Answer: BounceAnswerOurs, Behaviour: BounceClassBehaviour{Retry: true}},
	"sender_blocklisted":         {Answer: BounceAnswerOurs, Behaviour: BounceClassBehaviour{Retry: true}},
	"sender_domain_unresolvable": {Answer: BounceAnswerOurs, Behaviour: BounceClassBehaviour{Retry: true}},
	"content_rejected":           {Answer: BounceAnswerSpam, Behaviour: BounceClassBehaviour{Retry: true, Advance: true, LogAsContent: true}},
	"deferral_only":              {Answer: BounceAnswerLater, Behaviour: BounceClassBehaviour{}},
}

// contentRejectionPatterns is the spam-content class: rejections that judged the
// MAIL, not the sender's identity and not the mailbox — Gmail's unsolicited-mail
// block, rspamd and generic spam filters, Microsoft's HCM2 and HM08 content
// verdicts. Matched after the recipient-side look and the sender-side stems: a
// blocklist mention stays sender-side even inside a 5.7.1 line, and Gmail's own
// "... likely unsolicited mail ... this message has been blocked" is content
// because the stems need a blocked SENDER or IP, not a blocked message.
var contentRejectionPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)likely unsolicited mail`),
	regexp.MustCompile(`(?i)rejected by (?:rspamd|spam) filter`),
	regexp.MustCompile(`(?i)\[(?:HCM2|HM08)\].*rejected`),
}

// uniOneContentPattern is UniOne's own spam verdict prefix, read only after the
// recipient-side look and the sender-side stems: a reason that carries a
// bad-address code or phrase stays recipient-side whatever the prefix says
// ("err_spam_rejected: 550 5.1.1 user does not exist" is a suppressed
// recipient), and a blocklist mention inside the same line stays sender-side.
// A bare err_spam_rejected with neither is the provider calling the mail spam:
// the content class.
var uniOneContentPattern = regexp.MustCompile(`(?i)\berr_spam_rejected\b`)

// policyWordPattern and mailboxUnavailablePhrase carry the CRM lead's late
// ruling on one case. UniOne labels the line "err_spam_rejected" and the
// provider's text is "550 Requested action not taken: mailbox unavailable
// Reject due to policy restrictions": the label says spam, the text says policy,
// and "mailbox unavailable" is the generic words of a policy refusal, not a dead
// mailbox. So when the label is err_spam_rejected AND the text names a policy,
// that one phrase does not make the reason recipient-side — the line is the
// content class. Every other recipient signal (a 5.1.1 or other 5.1.x/5.2.x
// code, "user unknown", "does not exist", "no such user", the err_user_*
// prefixes, ...) still wins, with or without the label, and the same text under
// any other label ("err_user_unknown: ... mailbox unavailable ... policy
// restrictions") stays recipient-side.
var (
	policyWordPattern        = regexp.MustCompile(`(?i)\bpolicy\b`)
	mailboxUnavailablePhrase = regexp.MustCompile(`(?i)\bmailbox unavailable\b`)
	// senderAddressRejectedPhrase is Postfix's "Sender address rejected: Domain
	// not found" with the short explanation that follows it ("... : User unknown in
	// virtual mailbox table" is about the sender's address too): the SENDER's
	// address is what was refused, so none of it counts as a recipient phrase, the
	// bare "address rejected" included. Only that explanation goes: it ends at the
	// first comma, semicolon, full stop or end of line, so a recipient failure the
	// same line names next to it is still read ("..., Recipient address
	// rejected: User unknown").
	senderAddressRejectedPhrase = regexp.MustCompile(`(?i)\bsender address rejected\b[^.;,\n]*`)
	// explicitRecipientPattern is the recipient evidence that says so in its own
	// words. It is looked for in the whole text BEFORE the sender address clause is
	// cut out, so no clause can swallow it ("Sender address rejected: Domain not
	// found: Recipient address rejected: User unknown").
	explicitRecipientPattern = regexp.MustCompile(`(?i)\brecipient address rejected\b|\b(?:unknown recipient|recipient unknown|invalid recipient|no such recipient|recipient not found|recipient is invalid)\b`)
)

// authFooterPattern finds the authentication results many MTAs append to every
// bounce, a dead address's included: "dmarc=pass", "spf=pass", "dkim=none",
// "(p=none sp=none dis=none)", "DMARC policy=none" / "policy: pass". They say
// what the checks found on a message that may well have been refused for
// another reason, so they are taken out of the text the sender-side stems read:
// a footer that says the checks passed must not look like a rejection for them.
// Only the neutral values go (pass, none, neutral — and p=/sp=/dis= whatever
// their value, which describe the sender's published policy, never a verdict): a
// failing value stays, and stays unmatched by the stems below unless the words
// around it say the message was refused for it.
var authFooterPattern = regexp.MustCompile(`(?i)\b(?:dmarc|spf|dkim|arc|policy|compauth)\s*[=:]\s*(?:pass|none|neutral)\b|\b(?:p|sp|dis)\s*=\s*\w+`)

// ourDomainListedCasePattern is the case link of mail.com, GMX and web.de (one company, 1&1 Mail & Media)
// for "your MailFrom domain was listed on a Spamhaus.org blocklist": their refusal of US, worded
// "Requested action not taken: mailbox unavailable / Reject due to policy restrictions", which UniOne
// files under err_user_unknown. The words are theirs for other refusals too, so the case code decides:
// https://postmaster.mail.com/en/case?c=r1102 is this one, c=r1601 says that the recipient does not exist
// and stays recipient-side, and any other code, or none, is read by its words as before.
var ourDomainListedCasePattern = regexp.MustCompile(`(?i)\bpostmaster\.(?:mail\.com|gmx\.[a-z]{2,3}|web\.de)/\S*[?&]c=r1102\b`)

// deferralOnlyPattern names the deferral carrier: the sync's err_will_retry
// lines, which say the provider will try again and never set bounced_at. Such a
// reason sorts as deferral_only, a class with no effect — the delay node judges
// only messages with bounced_at set, so this is what ClassifyBounce answers to
// the delivery-event code for a deferral that is still only a deferral.
var deferralOnlyPattern = regexp.MustCompile(`(?i)^err_will_retry\b`)

// dnsblNames is the set of block-list names a sender-side line may name: the
// public DNSBL brands and zones (SpamCop, Spamhaus and its zen/SBL/XBL/PBL/DBL
// zones, Barracuda, SORBS, UCEPROTECT, PSBL, Invaluement, CBL/abuseat, SpamRats,
// Mailspike, the generic dnsbl/rbl) and a generic "block list"/"black list". A
// name alone is not read as a rejection of the sender: the stems below pair it
// with a listing verb or with a literal IP.
const dnsblNames = `(?:spamcop|spamhaus|zen|sbl|xbl|pbl|dbl|cbl|barracuda(?:central)?|sorbs|uceprotect|psbl|invaluement|abuseat|spamrats|mailspike|dnsbl|rbl|(?:black|block)(?:ing)?\s?list)`

// ownerWord is a word that says the IP, host or network that follows is the
// SENDER's own: the sender, the client or connecting host, the source, "your",
// "from [ip]". The IP rules need one, because an IP in a bounce is not always the
// sender's — it can be the recipient's MX or relay.
const ownerWord = `\b(?:client|sender|sending|source|connecting|originating|your|from|our|my|their)\b`

// ipLiteral is a literal IPv4 address (as it is written in a bounce, bare or in
// brackets) or the redacted <ip> the sampled texts carry.
const ipLiteral = `(?:\[?\d{1,3}(?:\.\d{1,3}){3}\]?|<ip>)`

// senderRejectionPatterns is the one list of sender-side rejection signatures:
// each entry is matched against a bounced message's status_info (as the delivery
// events and provider webhooks store it: "hardbounce <provider> <reason>") only
// after the recipient-side and content looks above, and the first match wins.
// The stems are deliberately tight — a false positive here would stop
// suppressing a dead address — so they name the refusal of the SENDER, not any
// mention of a blocklist word or an authentication word: many MTAs append
// SPF/DKIM results to every bounce, and Gmail's 4.7.28 rate deferral names
// "your SPF domain" while saying nothing about authentication failing.
var senderRejectionPatterns = []senderRejectionPattern{
	{
		// Microsoft/Office 365: banned sending IP (5.7.606) and their
		// blocklist/reverse-DNS service unavailable code (4.7.650). Both are 4xx/5xx
		// deferral-flavoured codes, so they count only on a message whose final
		// outcome is the hard bounce carrying them — which is the only place this
		// list is consulted (the delay node judges a message with bounced_at set; a
		// deferral alone, the err_will_retry lines, does nothing).
		name:    "microsoft_banned_sender",
		pattern: regexp.MustCompile(`\b(?:5\.7\.606|4\.7\.650)\b`),
	},
	{
		// Authentication refused: the DMARC/unauthenticated codes (5.7.26, 5.7.27),
		// a DMARC policy named WITH a refusal — "not accepted due to ... DMARC
		// policy", "DMARC policy of reject", "rejected by DMARC policy" — a failed
		// SPF/DKIM/DMARC check, "unauthenticated email". The words "DMARC policy" on
		// their own do not match: bounces carry them in appended results
		// ("DMARC policy=none"), which the footer pattern has already taken out, and
		// in prose that says the policy was satisfied. A mere mention of SPF/DKIM
		// ("your SPF domain", an appended auth footer) does not match either.
		name: "authentication_failed",
		pattern: regexp.MustCompile(`(?is)\b5\.7\.2[67]\b` +
			`|(?:reject\w*|fail\w*|not accepted|unauthenticated|violat\w*|refus\w*|den(?:y|ied)|not pass\w*|(?:does not|doesn't|did not) pass).{0,60}?\bdmarc policy` +
			`|\bdmarc policy.{0,60}?\b(?:reject\w*|fail\w*|not accepted|unauthenticated|violat\w*|refus\w*|den(?:y|ied))` +
			`|failed (?:spf|dkim|dmarc)|(?:spf|dkim|dmarc) (?:fail|failed|check failed)|unauthenticated email`),
	},
	{
		// Blocklists and blocks of the sender or its IP, always about the sender's
		// side: "blocklisted"/"blacklisted", "spamhaus", "listed in/on/by <some
		// dnsbl>", a sender/sending/client/source or "your IP/host/server/network/
		// domain" listed, blocked or banned, an IP/host/network the words OWN as the
		// sender's (client, source, connecting, your, "from") listed, blocked or
		// banned, one of those parties "on our block list", a banned sending IP, a
		// listing verb with a named list, an IP tied to a named list by a listing
		// phrase or the list's own lookup URL. Not the nouns "blocklist"/"blacklist"
		// alone, not "blocked" alone, not an IP that merely "is blocked" (it can be
		// the recipient's relay or MX), not an IP and a list name merely near each
		// other, and not "your message was blocked": a blocked mailbox, a recipient's
		// own rule blocking the mail or "listed in our spam policy page" is the
		// recipient's side (and the recipient-side look above has already run).
		name: "sender_blocklisted",
		pattern: regexp.MustCompile(`(?i)\b(?:block|black)\s?listed\b` +
			`|spamhaus` +
			`|\blisted (?:in|on|at|by)\s+[a-z0-9._-]*(?:spamhaus|blocklist|blacklist|bl)\b` +
			`|\b(?:sender|sending|client|source|originating)\b(?:\s+\S+){0,4}?\s+(?:listed|blocked|banned)\b` +
			`|\byour\s+(?:\w+\s+)?(?:ip|host|server|network|domain)\b(?:\s+\S+){0,3}?\s+(?:(?:is|are|was|has been)\s+)?(?:listed|blocked|banned)\b` +
			// The sender's own IP, host or network, owned in words (client, sender,
			// source, connecting, originating, sending, your, "from [ip]"), listed,
			// blocked or banned: "Client host [192.0.2.1] blocked using ...", "your IP
			// 192.0.2.1 is listed", "mail from IP 192.0.2.7 was blocked". A bare
			// "relay 192.0.2.9 is blocked" is not: it can be the recipient's MX.
			`|` + ownerWord + `\s+(?:(?:ip|ip address|host|server|mta|mail server|network|address)\s+){0,2}` + ipLiteral + `(?:\s+\S+){0,2}?\s+(?:(?:is|are|was|were|has been|have been)\s+)?(?:listed|blocked|banned|blacklisted|blocklisted)\b` +
			`|` + ownerWord + `\s+(?:\S+\s+){0,2}?(?:ip|host|network)\b(?:\s+\S+){0,3}?\s+(?:(?:is|are|was|has been)\s+)?(?:listed|blocked|banned)\b` +
			`|\b(?:sender|sending|client|source|your|their|ip|host|network|domain|server)\b(?:\s+\S+){0,6}?\s+(?:on|in|by)\s+(?:our|the|a|their|my)\s+(?:block|black)\s?list\b` +
			`|\bbanned sending ip\b` +
			// A listing verb, a preposition and a named list: "listed in
			// zen.spamhaus.org", "listed on the SpamCop Blocking List", "blocked using
			// Barracuda Reputation", "blocked using dnsbl.sorbs.net", "listed at
			// bl.spamcop.net". The list has to be named (or be a block/black list), so
			// "blocked by a policy of the recipient's server" and "blocked by the
			// recipient's block list" do not match.
			`|\b(?:listed|blocked|blacklisted|blocklisted|banned)\b(?:\s+\S+){0,4}?\s+(?:in|on|at|by|using|via|with)\s+(?:the\s+|a\s+)?(?:[a-z0-9-]+\.)*` + dnsblNames + `\b` +
			// A literal IP bound to a NAMED list by a listing phrase: "192.0.2.1 is
			// listed on the SpamCop Blocking List", "rejected because 192.0.2.1 is in
			// a black list at dnsbl.sorbs.net". An IP, never a hostname ("user@
			// example.com is blocked" is a mailbox), and never an IP that merely "is
			// blocked" without the list.
			`|` + ipLiteral + `(?:\s+\S+){0,2}?\s+(?:is|are|was|were|has been|have been)\s+(?:listed|blocked|blacklisted|blocklisted|banned|in\s+(?:a|the|our)\s+(?:black|block)\s?list)\s+(?:in|on|at|by|using|via|with)\s+(?:the\s+|a\s+)?(?:[a-z0-9-]+\.)*` + dnsblNames + `\b` +
			// A lookup or info URL of a named list that names the IP: "Blocked - see
			// https://psbl.org/listing?ip=192.0.2.1", "https://www.spamcop.net/bl.shtml?
			// 192.0.2.1". A list name and an IP merely near each other do not bind.
			`|\bhttps?://[^\s/]*(?:spamcop|sorbs|psbl|barracuda|spamhaus|uceprotect|abuseat|invaluement|spamrats|mailspike)[^\s]*?[=/?]` + ipLiteral),
	},
	{
		// The sender's address or domain was refused, not the mailbox: iCloud's
		// "550 4.1.8 <sender> sender rejected / domain of sender address does not
		// resolve", the enhanced codes 5.1.7 (bad sender mailbox address syntax) and
		// 5.1.8 (bad sender system address) in either 4.x.x or 5.x.x form, and
		// Postfix's "Sender address rejected: Domain not found / not owned by user /
		// User unknown in ...". A recipient failure named on the same line still
		// wins (the recipient-side look runs first, on the text without the sender
		// address clause).
		name:    "sender_domain_unresolvable",
		pattern: regexp.MustCompile(`(?i)\b[45]\.1\.[78]\b|\bsender address rejected\b`),
	},
}

// classifyBounceReason sorts a bounce reason into exactly one class, in this
// order: the one case link that says our domain was blocklisted ("sender_blocklisted",
// ourDomainListedCasePattern); then a recipient-side code, phrase or UniOne prefix wins outright
// ("recipient_side") — except the one late-ruled case, an err_spam_rejected line
// whose only recipient signal is "mailbox unavailable" next to the word policy;
// then the first sender-side signature that matches (its name), so a blocklist
// mention inside a 5.7.1 line, or inside an err_spam_rejected one, stays
// sender-side; then a spam-content rejection ("content_rejected"), by its text or
// by UniOne's err_spam_rejected prefix; then the deferral carrier
// ("deferral_only"); anything else is "unknown" — a reason nobody recognises is
// treated as recipient-side by the caller, because the alternative (retrying and
// not suppressing on a guess) is what a false positive would do.
func classifyBounceReason(reason string) string {
	if reason == "" {
		return "unknown"
	}
	// The provider names the case itself: before the words, which say "mailbox unavailable".
	if ourDomainListedCasePattern.MatchString(reason) {
		return "sender_blocklisted"
	}
	uniOneSpam := uniOneContentPattern.MatchString(reason)
	// Recipient evidence that names the recipient outright — a recipient code, or
	// "recipient address rejected", "unknown recipient" and the like — wins before
	// anything is cut out of the text.
	if explicitRecipientPattern.MatchString(reason) || recipientSideBouncePatterns[0].MatchString(reason) {
		return "recipient_side"
	}
	recipientView := senderAddressRejectedPhrase.ReplaceAllString(reason, " ")
	if uniOneSpam && policyWordPattern.MatchString(reason) {
		recipientView = mailboxUnavailablePhrase.ReplaceAllString(recipientView, " ")
	}
	stemView := authFooterPattern.ReplaceAllString(reason, " ")
	for _, pattern := range recipientSideBouncePatterns {
		if pattern.MatchString(recipientView) {
			return "recipient_side"
		}
	}
	for _, rejection := range senderRejectionPatterns {
		if rejection.pattern.MatchString(stemView) {
			return rejection.name
		}
	}
	for _, pattern := range contentRejectionPatterns {
		if pattern.MatchString(reason) {
			return "content_rejected"
		}
	}
	if uniOneSpam {
		return "content_rejected"
	}
	if deferralOnlyPattern.MatchString(reason) {
		return "deferral_only"
	}
	return "unknown"
}

// ClassifyBounceReason sorts a bounce reason into exactly one class and returns the
// behaviour that class carries, from bounceClassBehaviours. It is the one answer to
// "whose fault was this bounce, and what does it do to the player": the delivery-event
// ingest reads the suppress ruling (through ClassifyBounceEvent), the flow's delay node
// reads the retry and advance rulings, and the database's status function is told the
// suppress ruling by the writer. A class missing from the table is answered with the
// recipient-side behaviour — the safest reading, and what a bounce did before any of
// this.
func ClassifyBounceReason(reason string) (string, BounceClassBehaviour) {
	class := classifyBounceReason(reason)
	if ruling, ok := bounceClassBehaviours[class]; ok {
		return class, ruling.Behaviour
	}
	return class, bounceClassBehaviours["recipient_side"].Behaviour
}

// fullMailboxPattern names a full mailbox inside a recipient-side text: the quota codes (5.2.2,
// 4.2.2), UniOne's err_mailbox_full prefix and the words quotas are worded with.
var fullMailboxPattern = regexp.MustCompile(`(?i)\b5\.2\.2\b|\b4\.2\.2\b|\berr_mailbox_full\b|\bover quota\b|\bquota exceeded\b|\bmailbox full\b|\bmailbox is full\b|\bout of storage\b`)

// deadMailboxPattern names a mailbox that is not there, inside a recipient-side text: any
// recipient-side signal that says the address is not there. A text that carries both this and a
// full word is dead: an address that does not exist cannot be full. "Recipient address
// rejected" alone is left out: a quota refusal is worded with it ("Recipient address rejected:
// Recipient mailbox quota exceeded").
var deadMailboxPattern = regexp.MustCompile(`(?i)\b5\.1\.(?:0|1|2|6|10)\b|\b5\.2\.1\b|\b5\.4\.4\b` +
	`|\b(?:user unknown|does not exist|no such user|mailbox unavailable|mailbox not found|not listed in|account disabled|mailbox is disabled|disabled|inactive|inactive email address|no longer on system|recipient is invalid|no such domain|no mail hosts)\b` +
	`|\b(?:unknown recipient|recipient unknown|unknown user|user not found|recipient not found|no such recipient|no mailbox|invalid mailbox|invalid recipient|invalid address)\b` +
	`|\berr_user_unknown\b|\berr_user_inactive\b|\berr_domain_inactive\b`)

// fullAndInactivePhrase is Gmail's "out of storage space and inactive": the word inactive is
// there, but the mailbox is full, not dead.
var fullAndInactivePhrase = regexp.MustCompile(`(?i)\bout of storage space and inactive\b`)

// laterHintPattern is what makes a text of the class unknown a deferral in the answer: the
// sync's err_will_retry anywhere in it (the stored text starts with "softbounce unione", so the
// class pattern anchored at the start never sees it), a 421 reply code, or a 4.7.x status.
var laterHintPattern = regexp.MustCompile(`(?i)\berr_will_retry\b|(?:^|\s)421(?:[\s-]|$)|\b4\.7\.\d{1,3}\b`)

// BounceAnswerOf gives the answer of a bounce reason alone: the answer of its class, refined for
// two classes from the text. A recipient_side text is full when it says the mailbox is full and
// nothing says the address is dead, else dead; an unknown text that carries err_will_retry, a 421
// or a 4.7.x code is later. Only the answer is refined: the class and the behaviour of such a
// text stay what ClassifyBounceReason says.
func BounceAnswerOf(reason string) BounceAnswer {
	class := classifyBounceReason(reason)
	ruling, ok := bounceClassBehaviours[class]
	if !ok {
		return BounceAnswerUnknown
	}
	switch class {
	case "recipient_side":
		if fullMailboxPattern.MatchString(reason) {
			deadView := fullAndInactivePhrase.ReplaceAllString(reason, " ")
			if !deadMailboxPattern.MatchString(deadView) {
				return BounceAnswerFull
			}
		}
		return BounceAnswerDead
	case "unknown":
		if laterHintPattern.MatchString(reason) {
			return BounceAnswerLater
		}
	}
	return ruling.Answer
}

// retryExhaustedRe matches the SMTP enhanced status code SES emits after it
// has retried for 840 minutes and given up.
var retryExhaustedRe = regexp.MustCompile(`\b4\.4\.7\b`)

// isRetryExhaustedDiagnostic reports whether the SMTP diagnostic indicates
// SES retry exhaustion (effectively undeliverable).
func isRetryExhaustedDiagnostic(diagnostic string) bool {
	if diagnostic == "" {
		return false
	}
	lower := strings.ToLower(diagnostic)
	if strings.Contains(lower, "message expired") {
		return true
	}
	return retryExhaustedRe.MatchString(lower)
}

// StoredReason is the text a bounced message stores as its status_info: the provider's type,
// subtype and diagnostic, cut at a character (half of one is not UTF-8, which PostgreSQL
// refuses, and that fails the whole batch update) to the 255 the column keeps. The flow's
// delay classifies this very text later, so the ingest classifies it too.
func (in BounceInput) StoredReason() string {
	return TruncateUTF8(fmt.Sprintf("%s %s %s", in.Type, in.Subtype, in.Diagnostic), 255)
}

// BounceCountsTowardSuppression says whether one stored bounce counts toward the
// consecutive-soft-bounce threshold that suppresses an address: only a bounce whose class
// suppresses the contact does — a bad-address bounce, or a reason nobody recognises — while a
// sender-side rejection (a blocklist, a DMARC refusal, a refused sender address) and a content
// rejection never do, whatever their number, because they are not about the mailbox. Such a
// bounce also breaks no streak: the count's "consecutive" stays "since the last successful
// delivery", the only reset a player's address knows. The count reads this at count time from
// the stored reason, through the one classifier home, so the ingest's ruling and the count's
// cannot disagree.
func BounceCountsTowardSuppression(reason string) bool {
	_, behaviour := ClassifyBounceReason(reason)
	return behaviour.Suppress
}

// BounceInput is the classifier input of a stored bounce event: the event's own bounce
// fields under the provider kind it is judged as. It is the one construction of that input —
// the ingest classifies with it (applyStoredEvents), and the soft-bounce count classifies with
// it too, so the two can never disagree about a bounce.
func (event *InboundWebhookEvent) BounceInput(provider EmailProviderKind) BounceInput {
	return BounceInput{
		Provider:   provider,
		Type:       event.BounceType,
		Subtype:    event.BounceCategory,
		Diagnostic: event.BounceDiagnostic,
	}
}

// BounceStoredReason is the reason text of a stored bounce event: the same construction the
// message stores (BounceInput.StoredReason of the event's own fields), so the soft-bounce
// count classifies at count time exactly the text the ingest classified.
func (event *InboundWebhookEvent) BounceStoredReason() string {
	return event.BounceInput("").StoredReason()
}

// BounceProviderKind is the provider kind a stored bounce event of this source is classified
// with. A built-in provider's webhook rows carry that provider's own source, one per provider
// kind; every other source falls to SMTP. The delivery-events sync also stores its rows under
// the sync provider's own name, and one of those names is a built-in source — ses — so the
// source alone cannot tell a sync row from a webhook row: InboundWebhookEvent.BounceProviderKind
// resolves that by the event's integration_id, and is what a stored row's bounce is judged with.
func (source WebhookSource) BounceProviderKind() EmailProviderKind {
	switch source {
	case WebhookSourceSES:
		return EmailProviderKindSES
	case WebhookSourcePostmark:
		return EmailProviderKindPostmark
	case WebhookSourceMailgun:
		return EmailProviderKindMailgun
	case WebhookSourceSparkPost:
		return EmailProviderKindSparkPost
	case WebhookSourceMailjet:
		return EmailProviderKindMailjet
	case WebhookSourceSendGrid:
		return EmailProviderKindSendGrid
	default:
		return EmailProviderKindSMTP
	}
}

// BounceProviderKind is the provider kind this stored bounce event is classified with: the
// kind its source maps to (WebhookSource.BounceProviderKind), unless the event came through
// the delivery-events sync — IntegrationID carries WebhookIntegrationDeliveryEvents — in
// which case SMTP, the kind that ingest applies its effects with, whatever the source names.
// The integration_id is the only honest tell: the sync stores its rows under the provider's
// own name, and ses is both a sync provider and the built-in SES webhook's source, so the
// source alone would judge an ingested ses bounce as SES and read its ingest's
// hardbounce/softbounce typing as the webhook's Transient/Permanent — a hard bounce would
// land in the soft count.
func (event *InboundWebhookEvent) BounceProviderKind() EmailProviderKind {
	if event.IntegrationID == WebhookIntegrationDeliveryEvents {
		return EmailProviderKindSMTP
	}
	return event.Source.BounceProviderKind()
}

// BounceVerdict is everything the code learns from one bounce event.
type BounceVerdict struct {
	// Classification is how permanent the bounce is, from the provider's own fields.
	Classification BounceClassification
	// Reason is the text the message stores (BounceInput.StoredReason).
	Reason string
	// Class and Behaviour say whose fault the stored reason reads as and what it does to the
	// player: ClassifyBounceReason of Reason.
	Class     string
	Behaviour BounceClassBehaviour
	// Answer is the short answer of the same text: BounceAnswerOf of Reason.
	Answer BounceAnswer
}

// ClassifyBounceEvent classifies one bounce event both ways: how permanent it is
// (ClassifyBounce) and whose fault its stored reason reads as (ClassifyBounceReason).
func ClassifyBounceEvent(in BounceInput) BounceVerdict {
	reason := in.StoredReason()
	class, behaviour := ClassifyBounceReason(reason)
	return BounceVerdict{
		Classification: ClassifyBounce(in),
		Reason:         reason,
		Class:          class,
		Behaviour:      behaviour,
		Answer:         BounceAnswerOf(reason),
	}
}
