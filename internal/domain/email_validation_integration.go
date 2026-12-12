package domain

import (
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/Notifuse/notifuse/pkg/crypto"
)

// Email validation (Reacher) integration. One per workspace: the mailbox probe the verified
// (cold) uploads, the "check a list" page and the Email validation dashboard all read. Nothing
// about the probe is hard-coded or read from the environment: the endpoint, the Cloudflare
// Access service token, the pace and the daily cap are all here.

// Defaults of the settings a request may leave at zero.
const (
	// EmailValidationDefaultPacePerMinute is the pace the probe box was sized for: at most four
	// probes a minute, one at a time.
	EmailValidationDefaultPacePerMinute = 4
	// EmailValidationMaxPacePerMinute bounds what an owner can ask of one probe box.
	EmailValidationMaxPacePerMinute = 60
	// EmailValidationDefaultUnknownRetryMinutes is how long an address the probe could not
	// judge waits before its one retry.
	EmailValidationDefaultUnknownRetryMinutes = 30
	// EmailValidationMaxUnknownRetryMinutes bounds the wait at a day.
	EmailValidationMaxUnknownRetryMinutes = 24 * 60
	// EmailValidationMaxDailyCap bounds the daily cap at a number no probe box reaches.
	EmailValidationMaxDailyCap = 1000000
	// EmailValidationProviderReacher names the only probe the integration speaks to.
	EmailValidationProviderReacher = "reacher"
	// EmailValidationTestAddress is the one address Test connection checks: the QA inbox of the
	// operator, a real mailbox, so a working endpoint answers safe.
	EmailValidationTestAddress = "emilyypondd@gmail.com"
	// EmailValidationSecretRequiredMessage is what Save and Test connection answer when the
	// endpoint address changed and the access secret was left blank: the stored token belongs to
	// the stored address and is never sent to a new one.
	EmailValidationSecretRequiredMessage = "The address changed: enter the access secret again"
)

// EmailValidationSettings configures the email validation integration.
type EmailValidationSettings struct {
	// Provider is "reacher" (the default when empty).
	Provider string `json:"provider,omitempty"`
	// EndpointURL is the probe's base URL, e.g. https://validator-api.brgdesk.com.
	EndpointURL string `json:"endpoint_url"`
	// AccessClientID is the Cloudflare Access service token's id (not a secret).
	AccessClientID string `json:"access_client_id,omitempty"`
	// EncryptedAccessClientSecret is the token's secret, encrypted like every integration secret.
	EncryptedAccessClientSecret string `json:"encrypted_access_client_secret,omitempty"`
	// AccessClientSecret is the decrypted secret. Never stored, and blanked by Redact before
	// any API response.
	AccessClientSecret string `json:"access_client_secret,omitempty"`
	// Enabled switches the probe on. Off, verified uploads wait and nothing is inserted.
	Enabled bool `json:"enabled"`
	// PacePerMinute is the most probes started in a minute; one at a time. Zero means the default.
	PacePerMinute int `json:"pace_per_minute"`
	// DailyCap is the most probes started in a UTC day; zero means only the pace limits.
	DailyCap int `json:"daily_cap"`
	// UnknownRetryMinutes is the wait before the one retry of an address the probe could not
	// judge. Zero means the default; the least is the default (30).
	UnknownRetryMinutes int `json:"unknown_retry_minutes"`
	// TypoSuggestions switches the domain typo check of the rules stage on; absent means on.
	TypoSuggestions *bool `json:"typo_suggestions,omitempty"`
	// DisposableCheck switches the disposable-domain check of the rules stage on; absent means on.
	DisposableCheck *bool `json:"disposable_check,omitempty"`
	// ProbeIP is the IPv4 address of the probe box, asked about on the block lists. Empty means
	// the dedicated probe box's address the fork was set up with.
	ProbeIP string `json:"probe_ip,omitempty"`
}

// ProviderName is the provider, "reacher" when unset.
func (s *EmailValidationSettings) ProviderName() string {
	if s.Provider == "" {
		return EmailValidationProviderReacher
	}
	return s.Provider
}

// EffectivePacePerMinute is the pace in force.
func (s *EmailValidationSettings) EffectivePacePerMinute() int {
	if s.PacePerMinute <= 0 {
		return EmailValidationDefaultPacePerMinute
	}
	return s.PacePerMinute
}

// EffectiveUnknownRetryMinutes is the wait before the retry in force.
func (s *EmailValidationSettings) EffectiveUnknownRetryMinutes() int {
	if s.UnknownRetryMinutes <= 0 {
		return EmailValidationDefaultUnknownRetryMinutes
	}
	return s.UnknownRetryMinutes
}

// TypoSuggestionsOn reports whether the typo check runs (on unless switched off).
func (s *EmailValidationSettings) TypoSuggestionsOn() bool {
	return s.TypoSuggestions == nil || *s.TypoSuggestions
}

// DisposableCheckOn reports whether the disposable check runs (on unless switched off).
func (s *EmailValidationSettings) DisposableCheckOn() bool {
	return s.DisposableCheck == nil || *s.DisposableCheck
}

// DailyCapacity is how many probes a day the pace allows: the most the dashboard can show as the
// day's capacity. With a daily cap below it, the cap is the capacity.
func (s *EmailValidationSettings) DailyCapacity() int {
	capacity := s.EffectivePacePerMinute() * 24 * 60
	if s.DailyCap > 0 && s.DailyCap < capacity {
		return s.DailyCap
	}
	return capacity
}

// Ready reports whether the worker may use the integration: switched on, with an endpoint.
func (s *EmailValidationSettings) Ready() bool {
	return s != nil && s.Enabled && strings.TrimSpace(s.EndpointURL) != ""
}

// DecryptAccessClientSecret decrypts the stored secret into AccessClientSecret.
func (s *EmailValidationSettings) DecryptAccessClientSecret(passphrase string) error {
	if s.EncryptedAccessClientSecret == "" {
		return nil
	}
	secret, err := crypto.DecryptFromHexString(s.EncryptedAccessClientSecret, passphrase)
	if err != nil {
		return fmt.Errorf("failed to decrypt the email validation access client secret: %w", err)
	}
	s.AccessClientSecret = secret
	return nil
}

// EncryptAccessClientSecret encrypts AccessClientSecret into EncryptedAccessClientSecret and clears
// the plaintext.
func (s *EmailValidationSettings) EncryptAccessClientSecret(passphrase string) error {
	if s.AccessClientSecret == "" {
		return nil
	}
	encrypted, err := crypto.EncryptString(s.AccessClientSecret, passphrase)
	if err != nil {
		return fmt.Errorf("failed to encrypt the email validation access client secret: %w", err)
	}
	s.EncryptedAccessClientSecret = encrypted
	s.AccessClientSecret = ""
	return nil
}

// EncryptSecretKeys encrypts every secret (the integration compatibility wrapper).
func (s *EmailValidationSettings) EncryptSecretKeys(passphrase string) error {
	return s.EncryptAccessClientSecret(passphrase)
}

// DecryptSecretKeys decrypts every secret (the integration compatibility wrapper).
func (s *EmailValidationSettings) DecryptSecretKeys(passphrase string) error {
	return s.DecryptAccessClientSecret(passphrase)
}

// ValidateEmailValidationEndpoint accepts an http(s) URL with a host and nothing else: no credentials in the
// URL (the token has its own fields), no query, no fragment.
func ValidateEmailValidationEndpoint(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("endpoint URL is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("endpoint URL must be an http or https URL")
	}
	if parsed.User != nil {
		return fmt.Errorf("endpoint URL must not carry credentials: use the access client id and secret")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("endpoint URL must not have a query or a fragment")
	}
	return nil
}

// EmailValidationEndpointChanged reports whether two endpoint URLs differ in their scheme, host
// or port - the part that decides where the access token would be sent. A difference in the path
// alone is not a change: it stays the same server. An empty or unparseable URL never counts as
// changed; validation refuses an unusable endpoint on its own.
func EmailValidationEndpointChanged(oldURL, newURL string) bool {
	oldEndpoint, oldErr := url.Parse(strings.TrimSpace(oldURL))
	newEndpoint, newErr := url.Parse(strings.TrimSpace(newURL))
	if oldErr != nil || newErr != nil || oldEndpoint.Host == "" || newEndpoint.Host == "" {
		return false
	}
	return oldEndpoint.Scheme != newEndpoint.Scheme || oldEndpoint.Host != newEndpoint.Host
}

// validateShape checks everything about the settings that does not depend on the secret.
func (s *EmailValidationSettings) validateShape() error {
	if s.Provider != "" && s.Provider != EmailValidationProviderReacher {
		return fmt.Errorf("unsupported email validation provider: %s", s.Provider)
	}
	if err := ValidateEmailValidationEndpoint(s.EndpointURL); err != nil {
		return err
	}
	s.EndpointURL = strings.TrimRight(strings.TrimSpace(s.EndpointURL), "/")
	s.AccessClientID = strings.TrimSpace(s.AccessClientID)
	s.ProbeIP = strings.TrimSpace(s.ProbeIP)
	if s.ProbeIP != "" && net.ParseIP(s.ProbeIP).To4() == nil {
		return fmt.Errorf("probe IP must be an IPv4 address")
	}

	if s.PacePerMinute < 0 || s.PacePerMinute > EmailValidationMaxPacePerMinute {
		return fmt.Errorf("pace per minute must be between 1 and %d", EmailValidationMaxPacePerMinute)
	}
	if s.DailyCap < 0 || s.DailyCap > EmailValidationMaxDailyCap {
		return fmt.Errorf("daily cap must be between 0 and %d", EmailValidationMaxDailyCap)
	}
	if s.UnknownRetryMinutes != 0 && (s.UnknownRetryMinutes < EmailValidationDefaultUnknownRetryMinutes || s.UnknownRetryMinutes > EmailValidationMaxUnknownRetryMinutes) {
		return fmt.Errorf("unknown retry delay must be between %d and %d minutes", EmailValidationDefaultUnknownRetryMinutes, EmailValidationMaxUnknownRetryMinutes)
	}
	return nil
}

// ValidateForUpdate checks an update request's settings before the stored secret is put back:
// a blank secret there means "keep the stored one", so the id/secret pairing is not judged yet.
func (s *EmailValidationSettings) ValidateForUpdate() error {
	return s.validateShape()
}

// Validate checks the settings and encrypts the secret, as every integration's Validate does.
func (s *EmailValidationSettings) Validate(passphrase string) error {
	if err := s.validateShape(); err != nil {
		return err
	}
	hasSecret := s.AccessClientSecret != "" || s.EncryptedAccessClientSecret != ""
	if s.AccessClientID != "" && !hasSecret {
		return fmt.Errorf("access client secret is required with an access client id")
	}
	if s.AccessClientID == "" && hasSecret {
		return fmt.Errorf("access client id is required with an access client secret")
	}
	if s.AccessClientSecret != "" {
		if err := s.EncryptAccessClientSecret(passphrase); err != nil {
			return err
		}
	}
	return nil
}
