package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"unicode/utf8"

	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/asaskevich/govalidator"
	"github.com/google/uuid"
)

//go:generate mockgen -destination mocks/mock_email_service.go -package mocks github.com/Notifuse/notifuse/internal/domain EmailServiceInterface
//go:generate mockgen -destination mocks/mock_http_client.go -package mocks github.com/Notifuse/notifuse/internal/domain HTTPClient
//go:generate mockgen -destination mocks/mock_email_provider_service.go -package mocks github.com/Notifuse/notifuse/internal/domain EmailProviderService

// HTTPClient defines the interface for HTTP operations
type HTTPClient interface {
	Do(req *http.Request) (*http.Response, error)
}

// EmailProviderKind defines the type of email provider
type EmailProviderKind string

const (
	EmailProviderKindSMTP      EmailProviderKind = "smtp"
	EmailProviderKindSES       EmailProviderKind = "ses"
	EmailProviderKindSparkPost EmailProviderKind = "sparkpost"
	EmailProviderKindPostmark  EmailProviderKind = "postmark"
	EmailProviderKindMailgun   EmailProviderKind = "mailgun"
	EmailProviderKindMailjet   EmailProviderKind = "mailjet"
	EmailProviderKindSendGrid  EmailProviderKind = "sendgrid"
)

// transactionalOnlyProviderKinds lists provider kinds that may only be used for
// transactional emails (notifications, password resets, etc.) and cannot be
// assigned as a marketing provider for broadcasts or campaigns.
var transactionalOnlyProviderKinds = map[EmailProviderKind]bool{
	EmailProviderKindMailjet: true,
}

// IsTransactionalOnly reports whether the provider kind is restricted to
// transactional emails and cannot be used as a marketing email provider.
func (k EmailProviderKind) IsTransactionalOnly() bool {
	return transactionalOnlyProviderKinds[k]
}

// MaxSenderNoteLength is the most characters the free-text route and purpose of an email sender
// may hold, once trimmed.
const MaxSenderNoteLength = 200

// The mail platforms an email integration can say it sends through (EmailProvider.Platform).
// A platform is the mail infrastructure behind the integration, not the provider kind: an SMTP
// integration can hand its mail to Postal, and one word covers every provider kind that reaches
// it. Known words only, so a typo cannot quietly name a platform no rule knows.
const (
	// MailPlatformPostal is Postal, the self-hosted mail dispatcher.
	MailPlatformPostal = "postal"
	// MailPlatformUniOne is UniOne, which wraps every link again and adds its own pixel unless the
	// email says not to (ProviderTrackingOff), and gives our message id back in its events when the
	// email carries it (PlatformHeader).
	MailPlatformUniOne = "unione"
	// MailPlatformMaileroo is Maileroo, which tracks links and opens like UniOne does.
	MailPlatformMaileroo = "maileroo"
)

// KnownMailPlatforms is every mail platform an integration can name.
var KnownMailPlatforms = []string{MailPlatformPostal, MailPlatformUniOne, MailPlatformMaileroo}

// BounceStopSkippablePlatforms is every mail platform the sending rule bounce_stop_skip_platforms may
// name. A list of its own: the 5% stop is there for the cold mail that goes through UniOne and Maileroo,
// so knowing a platform must never be enough to take its mail out of the stop.
var BounceStopSkippablePlatforms = []string{MailPlatformPostal}

// ProviderTrackingOff is the one word of EmailProvider.ProviderTracking that does something: the
// email tells the platform not to track links and opens. "" leaves it as the account is set.
const ProviderTrackingOff = "off"

// UniOneMessageIDKey is the name our message id travels under in UniOne's metadata: the one the jobs
// that read UniOne's events look for.
const UniOneMessageIDKey = "notifuse_message_id"

// uniOneOptions is the JSON of the X-UNIONE header, the only place UniOne takes options and metadata
// from over SMTP (it ignores the X-Metadata header). The tracking fields are left out unless they
// are asked for: UniOne only accepts 0 after its support has allowed it for the account.
type uniOneOptions struct {
	GlobalMetadata map[string]string `json:"global_metadata,omitempty"`
	TrackLinks     *int              `json:"track_links,omitempty"`
	TrackRead      *int              `json:"track_read,omitempty"`
}

// PlatformHeader returns the one header an SMTP email carries for the mail platform of its
// integration. UniOne: always, with the message's id, which comes back in UniOne's events, and with
// its tracking switched off when provider_tracking is "off". Maileroo: only when it is "off". ok is
// false for every other combination: no header, and never an error, since a send is not refused for a
// setting.
func (e *EmailProvider) PlatformHeader(messageID string) (name, value string, ok bool) {
	if e == nil || e.Kind != EmailProviderKindSMTP || e.Platform == nil {
		return "", "", false
	}
	trackingOff := e.ProviderTracking != nil && *e.ProviderTracking == ProviderTrackingOff
	switch *e.Platform {
	case MailPlatformUniOne:
		var options uniOneOptions
		if messageID != "" {
			options.GlobalMetadata = map[string]string{UniOneMessageIDKey: messageID}
		}
		if trackingOff {
			off := 0
			options.TrackLinks, options.TrackRead = &off, &off
		}
		encoded, err := json.Marshal(options)
		if err != nil || string(encoded) == "{}" {
			return "", "", false
		}
		return "X-UNIONE", string(encoded), true
	case MailPlatformMaileroo:
		if trackingOff {
			return "X-Maileroo-Track", "no", true
		}
	}
	return "", "", false
}

// platformHasTrackingHeader says whether the platform is one that can be told not to track.
func platformHasTrackingHeader(platform *string) bool {
	return platform != nil && (*platform == MailPlatformUniOne || *platform == MailPlatformMaileroo)
}

// KnownMailPlatform reports whether the word is one of the known mail platforms.
func KnownMailPlatform(platform string) bool {
	for _, known := range KnownMailPlatforms {
		if platform == known {
			return true
		}
	}
	return false
}

// EmailSender represents an email sender with name and email address
type EmailSender struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	IsDefault bool   `json:"is_default"`
	// Route says what the mail of this sender leaves through, in the words of the people who run
	// it (for example "Postal, mail-dispatch.org"). Free text for the console to show; nothing
	// reads it to send. Absent when empty.
	Route string `json:"route,omitempty"`
	// Purpose says what this sender is for (for example "Kanga's official domain"). Free text for
	// the console to show; nothing reads it to send. Absent when empty.
	Purpose string `json:"purpose,omitempty"`
	// ReplyTo is where a reply to a flow's or a broadcast's email from this sender goes, whatever the
	// template says (EmailProvider.ReplyToOf). Nil is not named: a save that leaves it out keeps the
	// stored one of the sender with the same id; "" clears it, and the template's address counts again.
	ReplyTo *string `json:"reply_to,omitempty"`
}

// ReplyToOf is the Reply-To of a flow's or a broadcast's email from fromAddress, queued for the sender
// senderID: the address that sender has of its own, else the template's. Without that sender (an id from
// before a change of the integration) the first sender with the address answers.
func (e *EmailProvider) ReplyToOf(senderID, fromAddress, templateReplyTo string) string {
	if e == nil {
		return templateReplyTo
	}
	var found *EmailSender
	for i := range e.Senders {
		sender := &e.Senders[i]
		if !strings.EqualFold(sender.Email, fromAddress) {
			continue
		}
		if found == nil || (senderID != "" && sender.ID == senderID) {
			found = sender
		}
	}
	if found != nil && found.ReplyTo != nil && *found.ReplyTo != "" {
		return *found.ReplyTo
	}
	return templateReplyTo
}

// validReplyTo says whether an address can stand in a Reply-To header of every provider: one plain
// ASCII address, as the mail library reads it when the email is sent. One that was accepted here and
// refused there would fail every email of the sender.
func validReplyTo(address string) bool {
	if !govalidator.IsEmail(address) || !govalidator.IsPrintableASCII(address) {
		return false
	}
	parsed, err := mail.ParseAddress(address)
	return err == nil && parsed.Name == "" && parsed.Address == address
}

// KeepSenderReplyTo gives every sender whose reply_to a save left out the one it has in the stored
// provider, by its id: a form that does not know the field must not clear it.
func (e *EmailProvider) KeepSenderReplyTo(stored *EmailProvider) {
	known := make(map[string]*string, len(stored.Senders))
	for _, sender := range stored.Senders {
		if sender.ID != "" {
			known[sender.ID] = sender.ReplyTo
		}
	}
	for i := range e.Senders {
		if e.Senders[i].ReplyTo == nil {
			e.Senders[i].ReplyTo = known[e.Senders[i].ID]
		}
	}
}

// NewEmailSender creates a new sender with the given email and name
func NewEmailSender(email, name string) EmailSender {
	return EmailSender{
		ID:        uuid.New().String(),
		Email:     email,
		Name:      name,
		IsDefault: true,
	}
}

// EmailProvider contains configuration for an email service provider
// DefaultEmailRatePerMinute is the rate an email integration sends at when its limit per minute is not set (0 or missing): the queue reads the
// limit with it, and the record of changes reads "a limit added where there was none" against it.
const DefaultEmailRatePerMinute = 60

type EmailProvider struct {
	Kind               EmailProviderKind  `json:"kind"`
	SES                *AmazonSESSettings `json:"ses,omitempty"`
	SMTP               *SMTPSettings      `json:"smtp,omitempty"`
	SparkPost          *SparkPostSettings `json:"sparkpost,omitempty"`
	Postmark           *PostmarkSettings  `json:"postmark,omitempty"`
	Mailgun            *MailgunSettings   `json:"mailgun,omitempty"`
	Mailjet            *MailjetSettings   `json:"mailjet,omitempty"`
	SendGrid           *SendGridSettings  `json:"sendgrid,omitempty"`
	Senders            []EmailSender      `json:"senders"`
	RateLimitPerMinute int                `json:"rate_limit_per_minute"`
	// Platform is which mail platform the integration sends through, one of KnownMailPlatforms
	// ("postal"), so that the sending rule bounce_stop_skip_platforms can leave its mail out of
	// the 5% stop. Nil is not named — a save that leaves it out keeps the stored value; "" clears it.
	Platform *string `json:"platform,omitempty"`
	// ProviderTracking says whether the email tells the platform not to track links and opens
	// itself: "" (the default, nothing is added: the account's own setting stands) or "off" (the
	// email carries the platform's header). "off" needs an SMTP integration whose Platform is one
	// that has such a header (unione, maileroo). Nil is not named — a save that leaves it out keeps
	// the stored value; "" clears it.
	ProviderTracking *string `json:"provider_tracking,omitempty"`
	// Throttle limits sends per window, in total or per destination group, on top of
	// RateLimitPerMinute. Absent means off: the integration sends as it always did.
	Throttle *ThrottleSettings `json:"throttle,omitempty"`
	// DestinationSlowdowns are the temporary slowdowns set through the slowdown API. They
	// belong to the server: an update of the integration keeps the stored ones.
	DestinationSlowdowns []DestinationSlowdown `json:"destination_slowdowns,omitempty"`
}

// Validate validates the email provider settings
func (e *EmailProvider) Validate(passphrase string) error {
	// The platform is a word about the integration, not about its credentials, so it is checked
	// also on a provider that is not configured: an unknown word is refused wherever it appears.
	if e.Platform != nil && *e.Platform != "" && !KnownMailPlatform(*e.Platform) {
		return fmt.Errorf("platform must be one of %s, or empty to clear it", strings.Join(KnownMailPlatforms, ", "))
	}

	if err := e.ValidateProviderTracking(); err != nil {
		return err
	}

	// If Kind is empty, consider it as not configured
	if e.Kind == "" {
		return nil
	}

	// Validate rate limit
	if e.RateLimitPerMinute <= 0 {
		return fmt.Errorf("rate limit per minute is required and must be greater than 0")
	}

	if err := e.Throttle.Validate(); err != nil {
		return err
	}

	// Validate senders
	if len(e.Senders) == 0 {
		return fmt.Errorf("at least one sender is required")
	}

	for i, sender := range e.Senders {
		if sender.Email == "" {
			return fmt.Errorf("sender email is required for sender at index %d", i)
		}
		if !govalidator.IsEmail(sender.Email) {
			return fmt.Errorf("invalid sender email: %s at index %d", sender.Email, i)
		}
		if sender.Name == "" {
			return fmt.Errorf("sender name is required for sender at index %d", i)
		}
		// Route and purpose are optional notes. They are trimmed here so the stored text, and
		// any grouping on it, never differs by stray spaces.
		route := strings.TrimSpace(sender.Route)
		if utf8.RuneCountInString(route) > MaxSenderNoteLength {
			return fmt.Errorf("sender route must be at most %d characters for sender at index %d", MaxSenderNoteLength, i)
		}
		purpose := strings.TrimSpace(sender.Purpose)
		if utf8.RuneCountInString(purpose) > MaxSenderNoteLength {
			return fmt.Errorf("sender purpose must be at most %d characters for sender at index %d", MaxSenderNoteLength, i)
		}
		e.Senders[i].Route = route
		e.Senders[i].Purpose = purpose
		if sender.ReplyTo != nil {
			replyTo := strings.TrimSpace(*sender.ReplyTo)
			if replyTo != "" && !validReplyTo(replyTo) {
				return fmt.Errorf("invalid reply_to address: %s for sender at index %d", replyTo, i)
			}
			e.Senders[i].ReplyTo = &replyTo
		}
		// If ID is set but not a valid UUID, generate a new one
		if sender.ID != "" && !govalidator.IsUUID(sender.ID) {
			newUUID := uuid.New().String()
			e.Senders[i].ID = newUUID
		}
	}

	// Validate Kind value
	switch e.Kind {
	case EmailProviderKindSMTP:
		if e.SMTP == nil {
			return fmt.Errorf("SMTP settings required when email provider kind is smtp")
		}
		return e.SMTP.Validate(passphrase)
	case EmailProviderKindSES:
		if e.SES == nil {
			return fmt.Errorf("SES settings required when email provider kind is ses")
		}
		return e.SES.Validate(passphrase)
	case EmailProviderKindSparkPost:
		if e.SparkPost == nil {
			return fmt.Errorf("SparkPost settings required when email provider kind is sparkpost")
		}
		return e.SparkPost.Validate(passphrase)
	case EmailProviderKindPostmark:
		if e.Postmark == nil {
			return fmt.Errorf("postmark settings required when email provider kind is postmark")
		}
		return e.Postmark.Validate(passphrase)
	case EmailProviderKindMailgun:
		if e.Mailgun == nil {
			return fmt.Errorf("mailgun settings required when email provider kind is mailgun")
		}
		return e.Mailgun.Validate(passphrase)
	case EmailProviderKindMailjet:
		if e.Mailjet == nil {
			return fmt.Errorf("mailjet settings required when email provider kind is mailjet")
		}
		return e.Mailjet.Validate(passphrase)
	case EmailProviderKindSendGrid:
		if e.SendGrid == nil {
			return fmt.Errorf("sendgrid settings required when email provider kind is sendgrid")
		}
		return e.SendGrid.Validate(passphrase)
	default:
		return fmt.Errorf("invalid email provider kind: %s", e.Kind)
	}
}

// ValidateProviderTracking refuses a provider_tracking that no send could honour, so that "off"
// is never stored and then silently does nothing: it needs an SMTP integration on a platform with
// a header. The same check refuses clearing or changing the platform, or the kind, while it is set.
func (e *EmailProvider) ValidateProviderTracking() error {
	if e.ProviderTracking == nil || *e.ProviderTracking == "" {
		return nil
	}
	if *e.ProviderTracking != ProviderTrackingOff {
		return fmt.Errorf("provider_tracking must be %q, or empty for the account's own setting", ProviderTrackingOff)
	}
	if e.Kind != EmailProviderKindSMTP || !platformHasTrackingHeader(e.Platform) {
		return fmt.Errorf("provider_tracking %q needs an SMTP integration whose platform is %s or %s; set the platform first, or clear provider_tracking",
			ProviderTrackingOff, MailPlatformUniOne, MailPlatformMaileroo)
	}
	return nil
}

func (e *EmailProvider) GetSender(id string) *EmailSender {
	if id != "" {
		for i := range e.Senders {
			if e.Senders[i].ID == id {
				return &e.Senders[i]
			}
		}
	}

	// use default sender
	for i := range e.Senders {
		if e.Senders[i].IsDefault {
			return &e.Senders[i]
		}
	}

	return nil
}

// HasSender says whether the provider has a sender with exactly this id. GetSender
// answers a different question: it falls back to the default sender for an id the
// provider does not have, so it cannot say whether the id is one of its own.
func (e *EmailProvider) HasSender(id string) bool {
	if id == "" {
		return false
	}
	for i := range e.Senders {
		if e.Senders[i].ID == id {
			return true
		}
	}
	return false
}

// HasSenderEmail says whether one of the provider's senders has this email address, however it is
// cased. A queued email carries the From of the sender it was queued with, and this is the check
// that the integration it is about to go out through still owns that address.
func (e *EmailProvider) HasSenderEmail(email string) bool {
	if email == "" {
		return false
	}
	for i := range e.Senders {
		if strings.EqualFold(e.Senders[i].Email, email) {
			return true
		}
	}
	return false
}

// SenderIDForAddress returns the id of the sender that has this address, however it is cased,
// preferring a sender whose id is one of preferred; "" when no sender has the address. A queued
// email that moves to the provider that owns its From takes this id as its sender, so that the
// sender it names is one the provider has.
func (e *EmailProvider) SenderIDForAddress(address string, preferred ...string) string {
	found := ""
	for i := range e.Senders {
		if !strings.EqualFold(e.Senders[i].Email, address) {
			continue
		}
		for _, id := range preferred {
			if id != "" && e.Senders[i].ID == id {
				return id
			}
		}
		if found == "" {
			found = e.Senders[i].ID
		}
	}
	return found
}

// ErrSenderNotFound is returned when a sender chosen on purpose does not exist on the email provider
var ErrSenderNotFound = errors.New("sender not found")

// ResolveSender returns the sender an email goes out with. A sender chosen on a
// broadcast variation or an automation step (overrideSenderID) wins over the
// template's sender (templateSenderID); an override that matches no sender is an
// error, never a silent fall back to another sender.
func (e *EmailProvider) ResolveSender(overrideSenderID string, templateSenderID string) (*EmailSender, error) {
	if overrideSenderID != "" {
		for i := range e.Senders {
			if e.Senders[i].ID == overrideSenderID {
				return &e.Senders[i], nil
			}
		}
		return nil, fmt.Errorf("%w: %s", ErrSenderNotFound, overrideSenderID)
	}

	sender := e.GetSender(templateSenderID)
	if sender == nil {
		return nil, fmt.Errorf("no sender configured for email provider")
	}
	return sender, nil
}

// EncryptSecretKeys encrypts all secret keys in the email provider
func (e *EmailProvider) EncryptSecretKeys(passphrase string) error {
	if e.Kind == EmailProviderKindSES && e.SES != nil && e.SES.SecretKey != "" {
		if err := e.SES.EncryptSecretKey(passphrase); err != nil {
			return err
		}
		e.SES.SecretKey = ""
	}

	if e.Kind == EmailProviderKindSMTP && e.SMTP != nil {
		if e.SMTP.Password != "" {
			if err := e.SMTP.EncryptPassword(passphrase); err != nil {
				return err
			}
			e.SMTP.Password = ""
		}
		if e.SMTP.OAuth2ClientSecret != "" {
			if err := e.SMTP.EncryptOAuth2ClientSecret(passphrase); err != nil {
				return err
			}
			e.SMTP.OAuth2ClientSecret = ""
		}
		if e.SMTP.OAuth2RefreshToken != "" {
			if err := e.SMTP.EncryptOAuth2RefreshToken(passphrase); err != nil {
				return err
			}
			e.SMTP.OAuth2RefreshToken = ""
		}
	}

	if e.Kind == EmailProviderKindSparkPost && e.SparkPost != nil && e.SparkPost.APIKey != "" {
		if err := e.SparkPost.EncryptAPIKey(passphrase); err != nil {
			return err
		}
		e.SparkPost.APIKey = ""
	}

	if e.Kind == EmailProviderKindPostmark && e.Postmark != nil && e.Postmark.ServerToken != "" {
		if err := e.Postmark.EncryptServerToken(passphrase); err != nil {
			return err
		}
		e.Postmark.ServerToken = ""
	}

	if e.Kind == EmailProviderKindMailgun && e.Mailgun != nil && e.Mailgun.APIKey != "" {
		if err := e.Mailgun.EncryptAPIKey(passphrase); err != nil {
			return err
		}
		e.Mailgun.APIKey = ""
	}

	if e.Kind == EmailProviderKindMailjet && e.Mailjet != nil {
		if e.Mailjet.APIKey != "" {
			if err := e.Mailjet.EncryptAPIKey(passphrase); err != nil {
				return err
			}
			e.Mailjet.APIKey = ""
		}

		if e.Mailjet.SecretKey != "" {
			if err := e.Mailjet.EncryptSecretKey(passphrase); err != nil {
				return err
			}
			e.Mailjet.SecretKey = ""
		}
	}

	if e.Kind == EmailProviderKindSendGrid && e.SendGrid != nil && e.SendGrid.APIKey != "" {
		if err := e.SendGrid.EncryptAPIKey(passphrase); err != nil {
			return err
		}
		e.SendGrid.APIKey = ""
	}

	return nil
}

// DecryptSecretKeys decrypts all encrypted secret keys in the email provider
func (e *EmailProvider) DecryptSecretKeys(passphrase string) error {
	if e.Kind == EmailProviderKindSES && e.SES != nil && e.SES.EncryptedSecretKey != "" {
		if err := e.SES.DecryptSecretKey(passphrase); err != nil {
			return err
		}
	}

	if e.Kind == EmailProviderKindSMTP && e.SMTP != nil {
		if e.SMTP.EncryptedUsername != "" {
			if err := e.SMTP.DecryptUsername(passphrase); err != nil {
				return err
			}
		}
		if e.SMTP.EncryptedPassword != "" {
			if err := e.SMTP.DecryptPassword(passphrase); err != nil {
				return err
			}
		}
		if e.SMTP.EncryptedOAuth2ClientSecret != "" {
			if err := e.SMTP.DecryptOAuth2ClientSecret(passphrase); err != nil {
				return err
			}
		}
		if e.SMTP.EncryptedOAuth2RefreshToken != "" {
			if err := e.SMTP.DecryptOAuth2RefreshToken(passphrase); err != nil {
				return err
			}
		}
	}

	if e.Kind == EmailProviderKindSparkPost && e.SparkPost != nil && e.SparkPost.EncryptedAPIKey != "" {
		if err := e.SparkPost.DecryptAPIKey(passphrase); err != nil {
			return err
		}
	}

	if e.Kind == EmailProviderKindPostmark && e.Postmark != nil && e.Postmark.EncryptedServerToken != "" {
		if err := e.Postmark.DecryptServerToken(passphrase); err != nil {
			return err
		}
	}

	if e.Kind == EmailProviderKindMailgun && e.Mailgun != nil && e.Mailgun.EncryptedAPIKey != "" {
		if err := e.Mailgun.DecryptAPIKey(passphrase); err != nil {
			return err
		}
	}

	if e.Kind == EmailProviderKindMailjet && e.Mailjet != nil {
		if e.Mailjet.EncryptedAPIKey != "" {
			if err := e.Mailjet.DecryptAPIKey(passphrase); err != nil {
				return err
			}
		}

		if e.Mailjet.EncryptedSecretKey != "" {
			if err := e.Mailjet.DecryptSecretKey(passphrase); err != nil {
				return err
			}
		}
	}

	if e.Kind == EmailProviderKindSendGrid && e.SendGrid != nil && e.SendGrid.EncryptedAPIKey != "" {
		if err := e.SendGrid.DecryptAPIKey(passphrase); err != nil {
			return err
		}
	}

	return nil
}

type EmailOptions struct {
	FromName           *string      `json:"from_name,omitempty"`       // Override default sender from name
	Subject            *string      `json:"subject,omitempty"`         // Override template subject
	SubjectPreview     *string      `json:"subject_preview,omitempty"` // Override template preheader
	CC                 []string     `json:"cc,omitempty"`
	BCC                []string     `json:"bcc,omitempty"`
	ReplyTo            string       `json:"reply_to,omitempty"`
	Attachments        []Attachment `json:"attachments,omitempty"`
	ListUnsubscribeURL string       `json:"list_unsubscribe_url,omitempty"` // RFC-8058 one-click unsubscribe URL
}

// IsEmpty returns true if no email options are set
func (eo EmailOptions) IsEmpty() bool {
	return eo.FromName == nil &&
		eo.Subject == nil &&
		eo.SubjectPreview == nil &&
		len(eo.CC) == 0 &&
		len(eo.BCC) == 0 &&
		eo.ReplyTo == ""
}

// ToChannelOptions converts EmailOptions to ChannelOptions for storage
func (eo EmailOptions) ToChannelOptions() *ChannelOptions {
	// Don't create ChannelOptions if all fields are empty
	if eo.IsEmpty() {
		return nil
	}

	return &ChannelOptions{
		FromName:       eo.FromName,
		Subject:        eo.Subject,
		SubjectPreview: eo.SubjectPreview,
		CC:             eo.CC,
		BCC:            eo.BCC,
		ReplyTo:        eo.ReplyTo,
	}
}

// SendEmailProviderRequest encapsulates all parameters needed to send an email via a provider
type SendEmailProviderRequest struct {
	WorkspaceID   string         `validate:"required"`
	IntegrationID string         `validate:"required"`
	MessageID     string         `validate:"required"`
	FromAddress   string         `validate:"required"`
	FromName      string         `validate:"required"`
	To            string         `validate:"required"`
	Subject       string         `validate:"required"`
	Content       string         `validate:"required"`
	Provider      *EmailProvider `validate:"required"`
	EmailOptions  EmailOptions

	// CapturedMessageID, when non-nil, is written by providers that OVERWRITE the RFC
	// Message-ID at send time (e.g. Amazon SES) with the provider-returned MessageId, so
	// the caller can store the recipient-visible Message-ID for reply matching. It is a
	// pointer so the written value survives the by-value request copy through the send
	// chain. nil for providers/callers that don't need it.
	CapturedMessageID *string
}

// Validate ensures all required fields are present and valid
func (r *SendEmailProviderRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace ID is required")
	}
	if r.IntegrationID == "" {
		return fmt.Errorf("integration ID is required")
	}
	if r.MessageID == "" {
		return fmt.Errorf("message ID is required")
	}
	if r.FromAddress == "" {
		return fmt.Errorf("from address is required")
	}
	if r.FromName == "" {
		return fmt.Errorf("from name is required")
	}
	if r.To == "" {
		return fmt.Errorf("to address is required")
	}
	if r.Subject == "" {
		return fmt.Errorf("subject is required")
	}
	if r.Content == "" {
		return fmt.Errorf("content is required")
	}
	if r.Provider == nil {
		return fmt.Errorf("email provider is required")
	}
	return nil
}

// SendEmailRequest encapsulates all parameters needed to send an email using a template
type SendEmailRequest struct {
	// Core identification
	WorkspaceID                 string `validate:"required"`
	IntegrationID               string `validate:"required"`
	MessageID                   string `validate:"required"`
	ExternalID                  *string
	AutomationID                *string
	TransactionalNotificationID *string

	// Target and content
	Contact        *Contact        `validate:"required"`
	TemplateConfig ChannelTemplate `validate:"required"`
	MessageData    MessageData

	// Configuration
	TrackingSettings notifuse_mjml.TrackingSettings
	EmailProvider    *EmailProvider `validate:"required"`
	EmailOptions     EmailOptions
}

// Validate ensures all required fields are present and valid
func (r *SendEmailRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace ID is required")
	}
	if r.IntegrationID == "" {
		return fmt.Errorf("integration ID is required")
	}
	if r.MessageID == "" {
		return fmt.Errorf("message ID is required")
	}
	if r.Contact == nil {
		return fmt.Errorf("contact is required")
	}
	if r.EmailProvider == nil {
		return fmt.Errorf("email provider is required")
	}
	if r.TemplateConfig.TemplateID == "" {
		return fmt.Errorf("template ID is required")
	}
	return nil
}

// EmailServiceInterface defines the interface for the email service
type EmailServiceInterface interface {
	TestEmailProvider(ctx context.Context, workspaceID string, integrationID string, provider EmailProvider, to string) error
	SendEmail(ctx context.Context, request SendEmailProviderRequest, isMarketing bool) error
	SendEmailForTemplate(ctx context.Context, request SendEmailRequest) error
	VisitLink(ctx context.Context, messageID string, workspaceID string, clickedURL string, requestHost string) error
	OpenEmail(ctx context.Context, messageID string, workspaceID string) error
}

type EmailProviderService interface {
	SendEmail(ctx context.Context, request SendEmailProviderRequest) error
}
