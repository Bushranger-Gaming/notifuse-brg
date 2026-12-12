package domain

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Notifuse/notifuse/pkg/crypto"
	"github.com/asaskevich/govalidator"
	"github.com/tidwall/gjson"
)

var (
	ErrContactNotFound = errors.New("contact not found")
)

//go:generate mockgen -destination mocks/mock_contact_service.go -package mocks github.com/Notifuse/notifuse/internal/domain ContactService
//go:generate mockgen -destination mocks/mock_contact_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain ContactRepository

// Contact represents a contact in the system
type Contact struct {
	// Required fields
	Email string `json:"email" valid:"required,email"`

	// Optional fields
	ExternalID   *NullableString `json:"external_id,omitempty" valid:"optional"`
	Timezone     *NullableString `json:"timezone,omitempty" valid:"optional,timezone"`
	Language     *NullableString `json:"language,omitempty" valid:"optional"`
	FirstName    *NullableString `json:"first_name,omitempty" valid:"optional"`
	LastName     *NullableString `json:"last_name,omitempty" valid:"optional"`
	FullName     *NullableString `json:"full_name,omitempty" valid:"optional"`
	Phone        *NullableString `json:"phone,omitempty" valid:"optional"`
	AddressLine1 *NullableString `json:"address_line_1,omitempty" valid:"optional"`
	AddressLine2 *NullableString `json:"address_line_2,omitempty" valid:"optional"`
	Country      *NullableString `json:"country,omitempty" valid:"optional"`
	Postcode     *NullableString `json:"postcode,omitempty" valid:"optional"`
	State        *NullableString `json:"state,omitempty" valid:"optional"`
	JobTitle     *NullableString `json:"job_title,omitempty" valid:"optional"`

	// Custom fields
	CustomString1  *NullableString `json:"custom_string_1,omitempty" valid:"optional"`
	CustomString2  *NullableString `json:"custom_string_2,omitempty" valid:"optional"`
	CustomString3  *NullableString `json:"custom_string_3,omitempty" valid:"optional"`
	CustomString4  *NullableString `json:"custom_string_4,omitempty" valid:"optional"`
	CustomString5  *NullableString `json:"custom_string_5,omitempty" valid:"optional"`
	CustomString6  *NullableString `json:"custom_string_6,omitempty" valid:"optional"`
	CustomString7  *NullableString `json:"custom_string_7,omitempty" valid:"optional"`
	CustomString8  *NullableString `json:"custom_string_8,omitempty" valid:"optional"`
	CustomString9  *NullableString `json:"custom_string_9,omitempty" valid:"optional"`
	CustomString10 *NullableString `json:"custom_string_10,omitempty" valid:"optional"`
	CustomString11 *NullableString `json:"custom_string_11,omitempty" valid:"optional"`
	CustomString12 *NullableString `json:"custom_string_12,omitempty" valid:"optional"`
	CustomString13 *NullableString `json:"custom_string_13,omitempty" valid:"optional"`
	CustomString14 *NullableString `json:"custom_string_14,omitempty" valid:"optional"`
	CustomString15 *NullableString `json:"custom_string_15,omitempty" valid:"optional"`

	CustomNumber1  *NullableFloat64 `json:"custom_number_1,omitempty" valid:"optional"`
	CustomNumber2  *NullableFloat64 `json:"custom_number_2,omitempty" valid:"optional"`
	CustomNumber3  *NullableFloat64 `json:"custom_number_3,omitempty" valid:"optional"`
	CustomNumber4  *NullableFloat64 `json:"custom_number_4,omitempty" valid:"optional"`
	CustomNumber5  *NullableFloat64 `json:"custom_number_5,omitempty" valid:"optional"`
	CustomNumber6  *NullableFloat64 `json:"custom_number_6,omitempty" valid:"optional"`
	CustomNumber7  *NullableFloat64 `json:"custom_number_7,omitempty" valid:"optional"`
	CustomNumber8  *NullableFloat64 `json:"custom_number_8,omitempty" valid:"optional"`
	CustomNumber9  *NullableFloat64 `json:"custom_number_9,omitempty" valid:"optional"`
	CustomNumber10 *NullableFloat64 `json:"custom_number_10,omitempty" valid:"optional"`
	CustomNumber11 *NullableFloat64 `json:"custom_number_11,omitempty" valid:"optional"`
	CustomNumber12 *NullableFloat64 `json:"custom_number_12,omitempty" valid:"optional"`
	CustomNumber13 *NullableFloat64 `json:"custom_number_13,omitempty" valid:"optional"`
	CustomNumber14 *NullableFloat64 `json:"custom_number_14,omitempty" valid:"optional"`
	CustomNumber15 *NullableFloat64 `json:"custom_number_15,omitempty" valid:"optional"`

	CustomDatetime1  *NullableTime `json:"custom_datetime_1,omitempty" valid:"optional"`
	CustomDatetime2  *NullableTime `json:"custom_datetime_2,omitempty" valid:"optional"`
	CustomDatetime3  *NullableTime `json:"custom_datetime_3,omitempty" valid:"optional"`
	CustomDatetime4  *NullableTime `json:"custom_datetime_4,omitempty" valid:"optional"`
	CustomDatetime5  *NullableTime `json:"custom_datetime_5,omitempty" valid:"optional"`
	CustomDatetime6  *NullableTime `json:"custom_datetime_6,omitempty" valid:"optional"`
	CustomDatetime7  *NullableTime `json:"custom_datetime_7,omitempty" valid:"optional"`
	CustomDatetime8  *NullableTime `json:"custom_datetime_8,omitempty" valid:"optional"`
	CustomDatetime9  *NullableTime `json:"custom_datetime_9,omitempty" valid:"optional"`
	CustomDatetime10 *NullableTime `json:"custom_datetime_10,omitempty" valid:"optional"`
	CustomDatetime11 *NullableTime `json:"custom_datetime_11,omitempty" valid:"optional"`
	CustomDatetime12 *NullableTime `json:"custom_datetime_12,omitempty" valid:"optional"`
	CustomDatetime13 *NullableTime `json:"custom_datetime_13,omitempty" valid:"optional"`
	CustomDatetime14 *NullableTime `json:"custom_datetime_14,omitempty" valid:"optional"`
	CustomDatetime15 *NullableTime `json:"custom_datetime_15,omitempty" valid:"optional"`

	CustomJSON1 *NullableJSON `json:"custom_json_1,omitempty" valid:"optional"`
	CustomJSON2 *NullableJSON `json:"custom_json_2,omitempty" valid:"optional"`
	CustomJSON3 *NullableJSON `json:"custom_json_3,omitempty" valid:"optional"`
	CustomJSON4 *NullableJSON `json:"custom_json_4,omitempty" valid:"optional"`
	CustomJSON5 *NullableJSON `json:"custom_json_5,omitempty" valid:"optional"`

	// Tracking consent. A nil or null value is unknown: the workspace's
	// EmailTrackingSettings.UnknownConsent decides what it means.
	TrackingOpensConsent     *NullableString `json:"tracking_opens_consent,omitempty" valid:"optional"`
	TrackingClicksConsent    *NullableString `json:"tracking_clicks_consent,omitempty" valid:"optional"`
	TrackingConsentSource    *NullableString `json:"tracking_consent_source,omitempty" valid:"optional"`
	TrackingConsentUpdatedAt *NullableTime   `json:"tracking_consent_updated_at,omitempty" valid:"optional"`

	// Address check: the result of the last check of the contact's email address (pkg/addresscheck).
	// Output only. A caller's contact payload never sets them (contacts.import and contacts.upsert
	// run the check themselves, and the repository writes the result in the same transaction as the contact), and
	// only the single-contact and list reads fill them in.
	EmailCheckStatus string     `json:"email_check_status,omitempty"` // valid, risky, invalid or unchecked
	EmailCheckReason string     `json:"email_check_reason,omitempty"`
	EmailCheckSource string     `json:"email_check_source,omitempty"`
	EmailCheckAt     *time.Time `json:"email_check_at,omitempty"`

	// Timestamps
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// Database timestamps for internal tracking (not exposed via JSON)
	DBCreatedAt time.Time `json:"-"`
	DBUpdatedAt time.Time `json:"-"`

	// Join contact_lists
	ContactLists []*ContactList `json:"contact_lists"`
	// Join contact_segments
	ContactSegments []*ContactSegment `json:"contact_segments"`
	// Not persisted
	EmailHMAC string `json:"email_hmac,omitempty"`
}

// Slot counts of the custom field families. The string, number and datetime
// columns run 1..15; JSON stays at 5.
const (
	CustomStringSlotCount   = 15
	CustomNumberSlotCount   = 15
	CustomDatetimeSlotCount = 15
	CustomJSONSlotCount     = 5
)

// IsCustomFieldColumn reports whether column is one of the custom field columns the
// contact model has, as CustomFieldColumnNames lists them.
func IsCustomFieldColumn(column string) bool {
	for _, name := range CustomFieldColumnNames() {
		if name == column {
			return true
		}
	}
	return false
}

// CustomFieldColumnNames returns every custom field column name in table
// order: custom_string_1..15, custom_number_1..15, custom_datetime_1..15,
// custom_json_1..5. One source of the list, so the repository column list,
// the trigger bodies and the migration cannot drift apart.
func CustomFieldColumnNames() []string {
	columns := make([]string, 0, CustomStringSlotCount+CustomNumberSlotCount+CustomDatetimeSlotCount+CustomJSONSlotCount)
	for _, family := range []struct {
		prefix string
		count  int
	}{
		{"custom_string", CustomStringSlotCount},
		{"custom_number", CustomNumberSlotCount},
		{"custom_datetime", CustomDatetimeSlotCount},
		{"custom_json", CustomJSONSlotCount},
	} {
		for i := 1; i <= family.count; i++ {
			columns = append(columns, fmt.Sprintf("%s_%d", family.prefix, i))
		}
	}
	return columns
}

// CustomStringSlots returns the addresses of the custom string fields, in slot
// order. Callers that loop over every slot (JSON parsing, merging, building
// SQL arguments) share one list instead of fifteen hand-written blocks each.
func (c *Contact) CustomStringSlots() []**NullableString {
	return []**NullableString{
		&c.CustomString1, &c.CustomString2, &c.CustomString3, &c.CustomString4, &c.CustomString5,
		&c.CustomString6, &c.CustomString7, &c.CustomString8, &c.CustomString9, &c.CustomString10,
		&c.CustomString11, &c.CustomString12, &c.CustomString13, &c.CustomString14, &c.CustomString15,
	}
}

// CustomNumberSlots returns the addresses of the custom number fields, in slot
// order. See CustomStringSlots.
func (c *Contact) CustomNumberSlots() []**NullableFloat64 {
	return []**NullableFloat64{
		&c.CustomNumber1, &c.CustomNumber2, &c.CustomNumber3, &c.CustomNumber4, &c.CustomNumber5,
		&c.CustomNumber6, &c.CustomNumber7, &c.CustomNumber8, &c.CustomNumber9, &c.CustomNumber10,
		&c.CustomNumber11, &c.CustomNumber12, &c.CustomNumber13, &c.CustomNumber14, &c.CustomNumber15,
	}
}

// CustomDatetimeSlots returns the addresses of the custom datetime fields, in
// slot order. See CustomStringSlots.
func (c *Contact) CustomDatetimeSlots() []**NullableTime {
	return []**NullableTime{
		&c.CustomDatetime1, &c.CustomDatetime2, &c.CustomDatetime3, &c.CustomDatetime4, &c.CustomDatetime5,
		&c.CustomDatetime6, &c.CustomDatetime7, &c.CustomDatetime8, &c.CustomDatetime9, &c.CustomDatetime10,
		&c.CustomDatetime11, &c.CustomDatetime12, &c.CustomDatetime13, &c.CustomDatetime14, &c.CustomDatetime15,
	}
}

// CustomJSONSlots returns the addresses of the custom JSON fields, in slot
// order. See CustomStringSlots.
func (c *Contact) CustomJSONSlots() []**NullableJSON {
	return []**NullableJSON{
		&c.CustomJSON1, &c.CustomJSON2, &c.CustomJSON3, &c.CustomJSON4, &c.CustomJSON5,
	}
}

// Validate ensures that the contact has all required fields
// ErrInvalidEmailFormat is what a contact's address that is not an address is refused with
// (Contact.Validate, FromJSON). The request types that run the address check let this one error
// through, so that the check, not a generic 400, answers for the address (reason `syntax`).
var ErrInvalidEmailFormat = errors.New("invalid email format")

func (c *Contact) Validate() error {
	// Email is required
	if c.Email == "" {
		return fmt.Errorf("email is required")
	}
	// Normalize email to lowercase
	c.Email = NormalizeEmail(c.Email)
	// Email must be valid
	if !govalidator.IsEmail(c.Email) {
		return ErrInvalidEmailFormat
	}
	c.TrackingOpensConsent = canonicalTrackingConsent(c.TrackingOpensConsent)
	c.TrackingClicksConsent = canonicalTrackingConsent(c.TrackingClicksConsent)
	if err := ValidateTrackingConsentValue(TrackingConsentValue(c.TrackingOpensConsent)); err != nil {
		return fmt.Errorf("tracking_opens_consent: %w", err)
	}
	if err := ValidateTrackingConsentValue(TrackingConsentValue(c.TrackingClicksConsent)); err != nil {
		return fmt.Errorf("tracking_clicks_consent: %w", err)
	}
	if source := TrackingConsentValue(c.TrackingConsentSource); len(source) > MaxTrackingConsentSourceLength {
		return fmt.Errorf("tracking_consent_source must be at most %d characters", MaxTrackingConsentSourceLength)
	}

	return nil
}

// canonicalTrackingConsent trims a consent value and reads an empty one as
// absent: no value given, so the stored choice stays. Kept as an empty string,
// it would escape the unknown filter, and as null it would erase a recorded
// choice.
func canonicalTrackingConsent(v *NullableString) *NullableString {
	if v == nil || v.IsNull {
		return v
	}
	trimmed := trimUnicodeSpace(v.String)
	if trimmed == "" {
		return nil
	}
	return &NullableString{String: trimmed}
}

// ProvidesTrackingConsent reports whether the contact names either consent at
// all, an explicit null included: a write that would touch the consent.
func (c *Contact) ProvidesTrackingConsent() bool {
	return c.TrackingOpensConsent != nil || c.TrackingClicksConsent != nil
}

// DefaultTrackingConsentSource sets the source a consent change is recorded
// with when the contact names a consent and no source of its own. A caller's
// source is kept: an API call or an import may carry over a history recorded
// elsewhere.
func (c *Contact) DefaultTrackingConsentSource(source string) {
	if c.ProvidesTrackingConsent() && TrackingConsentValue(c.TrackingConsentSource) == "" {
		c.TrackingConsentSource = &NullableString{String: source}
	}
}

// ImposeTrackingConsentSource records a consent change with source, whatever
// the caller sent, and drops any date the caller sent so the change is dated
// now. For writes from an unauthenticated caller, who could otherwise label
// their change "console" or backdate it.
func (c *Contact) ImposeTrackingConsentSource(source string) {
	c.TrackingConsentUpdatedAt = nil
	if c.ProvidesTrackingConsent() {
		c.TrackingConsentSource = &NullableString{String: source}
	} else {
		c.TrackingConsentSource = nil
	}
}

// TrackingConsentSourceForUser is the source of a consent written by an
// authenticated caller: "api" for an API key, "console" for a user.
func TrackingConsentSourceForUser(user *User) string {
	if user != nil && user.Type == UserTypeAPIKey {
		return TrackingConsentSourceAPI
	}
	return TrackingConsentSourceConsole
}

// TrackingConsentChanged reports whether either consent differs between before
// and after. A nil pointer and an explicit null are the same unknown value.
func TrackingConsentChanged(before, after *Contact) bool {
	var beforeOpens, beforeClicks, afterOpens, afterClicks string
	if before != nil {
		beforeOpens = TrackingConsentValue(before.TrackingOpensConsent)
		beforeClicks = TrackingConsentValue(before.TrackingClicksConsent)
	}
	if after != nil {
		afterOpens = TrackingConsentValue(after.TrackingOpensConsent)
		afterClicks = TrackingConsentValue(after.TrackingClicksConsent)
	}
	return beforeOpens != afterOpens || beforeClicks != afterClicks
}

// VerifyEmailHMAC verifies if the provided HMAC for an email is valid
func VerifyEmailHMAC(email string, providedHMAC string, secretKey string) bool {
	computedHMAC := ComputeEmailHMAC(email, secretKey)
	// Constant time, so the comparison does not reveal how much of a guess matches.
	return hmac.Equal([]byte(computedHMAC), []byte(providedHMAC))
}

// ComputeEmailHMAC computes an HMAC for an email address using the workspace secret key
func ComputeEmailHMAC(email string, secretKey string) string {
	return crypto.ComputeHMAC256([]byte(email), secretKey)
}

// unsubscribeTokenPrefix domains and versions the string an unsubscribe link token
// signs, so a token is never a valid HMAC over a bare email (or vice versa).
const unsubscribeTokenPrefix = "unsub:v1|"

// UnsubscribeToken computes the list-scoped credential an unsubscribe link carries:
// hex(HMAC-SHA256(secretKey, "unsub:v1|" + lower(email) + "|" + listID)). Unlike the
// email HMAC, which authenticates the address alone, this one names the single list
// the link was minted for, so a holder of it can read and change that list only. The
// email is lowercased so two spellings of one address share one token.
func UnsubscribeToken(secretKey string, email string, listID string) string {
	signed := unsubscribeTokenPrefix + strings.ToLower(email) + "|" + listID
	return crypto.ComputeHMAC256([]byte(signed), secretKey)
}

// VerifyUnsubscribeToken reports whether token is the unsubscribe link token for
// (email, listID) under secretKey, compared in constant time.
func VerifyUnsubscribeToken(secretKey string, email string, listID string, token string) bool {
	computed := UnsubscribeToken(secretKey, email, listID)
	// Constant time, so the comparison does not reveal how much of a guess matches.
	return hmac.Equal([]byte(computed), []byte(token))
}

// For database scanning
type dbContact struct {
	Email      string
	ExternalID sql.NullString
	Timezone   sql.NullString
	Language   sql.NullString

	FirstName    sql.NullString
	LastName     sql.NullString
	FullName     sql.NullString
	Phone        sql.NullString
	AddressLine1 sql.NullString
	AddressLine2 sql.NullString
	Country      sql.NullString
	Postcode     sql.NullString
	State        sql.NullString
	JobTitle     sql.NullString

	CustomStrings   [CustomStringSlotCount]sql.NullString
	CustomNumbers   [CustomNumberSlotCount]sql.NullFloat64
	CustomDatetimes [CustomDatetimeSlotCount]sql.NullTime
	CustomJSONs     [CustomJSONSlotCount][]byte

	CreatedAt   time.Time
	UpdatedAt   time.Time
	DBCreatedAt time.Time
	DBUpdatedAt time.Time

	TrackingOpensConsent     sql.NullString
	TrackingClicksConsent    sql.NullString
	TrackingConsentUpdatedAt sql.NullTime
	TrackingConsentSource    sql.NullString
}

// ScanContact scans a contact from the database
func ScanContact(scanner interface {
	Scan(dest ...interface{}) error
}) (*Contact, error) {
	var dbc dbContact

	// The destinations follow the column order of contactColumns in
	// internal/repository/contact_postgres.go: the fixed fields, then the
	// custom families, then the timestamps and the consents.
	dest := []interface{}{
		&dbc.Email,
		&dbc.ExternalID,
		&dbc.Timezone,
		&dbc.Language,
		&dbc.FirstName,
		&dbc.LastName,
		&dbc.FullName,
		&dbc.Phone,
		&dbc.AddressLine1,
		&dbc.AddressLine2,
		&dbc.Country,
		&dbc.Postcode,
		&dbc.State,
		&dbc.JobTitle,
	}
	for i := range dbc.CustomStrings {
		dest = append(dest, &dbc.CustomStrings[i])
	}
	for i := range dbc.CustomNumbers {
		dest = append(dest, &dbc.CustomNumbers[i])
	}
	for i := range dbc.CustomDatetimes {
		dest = append(dest, &dbc.CustomDatetimes[i])
	}
	for i := range dbc.CustomJSONs {
		dest = append(dest, &dbc.CustomJSONs[i])
	}
	dest = append(dest,
		&dbc.CreatedAt,
		&dbc.UpdatedAt,
		&dbc.DBCreatedAt,
		&dbc.DBUpdatedAt,
		&dbc.TrackingOpensConsent,
		&dbc.TrackingClicksConsent,
		&dbc.TrackingConsentUpdatedAt,
		&dbc.TrackingConsentSource,
	)

	err := scanner.Scan(dest...)

	if err != nil {
		return nil, fmt.Errorf("failed to scan contact: %w", err)
	}

	// Convert to domain model
	c := &Contact{
		Email:       dbc.Email,
		CreatedAt:   dbc.CreatedAt,
		UpdatedAt:   dbc.UpdatedAt,
		DBCreatedAt: dbc.DBCreatedAt,
		DBUpdatedAt: dbc.DBUpdatedAt,
	}

	// Handle nullable fields
	if dbc.ExternalID.Valid {
		c.ExternalID = &NullableString{String: dbc.ExternalID.String, IsNull: false}
	}
	if dbc.Timezone.Valid {
		c.Timezone = &NullableString{String: dbc.Timezone.String, IsNull: false}
	}
	if dbc.Language.Valid {
		c.Language = &NullableString{String: dbc.Language.String, IsNull: false}
	}
	if dbc.FirstName.Valid {
		c.FirstName = &NullableString{String: dbc.FirstName.String, IsNull: false}
	}

	if dbc.LastName.Valid {
		c.LastName = &NullableString{String: dbc.LastName.String, IsNull: false}
	}

	if dbc.FullName.Valid {
		c.FullName = &NullableString{String: dbc.FullName.String, IsNull: false}
	}

	if dbc.Phone.Valid {
		c.Phone = &NullableString{String: dbc.Phone.String, IsNull: false}
	}

	if dbc.AddressLine1.Valid {
		c.AddressLine1 = &NullableString{String: dbc.AddressLine1.String, IsNull: false}
	}

	if dbc.AddressLine2.Valid {
		c.AddressLine2 = &NullableString{String: dbc.AddressLine2.String, IsNull: false}
	}

	if dbc.Country.Valid {
		c.Country = &NullableString{String: dbc.Country.String, IsNull: false}
	}

	if dbc.Postcode.Valid {
		c.Postcode = &NullableString{String: dbc.Postcode.String, IsNull: false}
	}

	if dbc.State.Valid {
		c.State = &NullableString{String: dbc.State.String, IsNull: false}
	}

	if dbc.JobTitle.Valid {
		c.JobTitle = &NullableString{String: dbc.JobTitle.String, IsNull: false}
	}

	for i, slot := range c.CustomStringSlots() {
		if dbc.CustomStrings[i].Valid {
			*slot = &NullableString{String: dbc.CustomStrings[i].String, IsNull: false}
		}
	}

	for i, slot := range c.CustomNumberSlots() {
		if dbc.CustomNumbers[i].Valid {
			*slot = &NullableFloat64{Float64: dbc.CustomNumbers[i].Float64, IsNull: false}
		}
	}

	for i, slot := range c.CustomDatetimeSlots() {
		if dbc.CustomDatetimes[i].Valid {
			*slot = &NullableTime{Time: dbc.CustomDatetimes[i].Time, IsNull: false}
		}
	}

	// Handle JSON fields
	for i, slot := range c.CustomJSONSlots() {
		raw := dbc.CustomJSONs[i]
		if len(raw) > 0 && string(raw) != "null" {
			var data interface{}
			if err := json.Unmarshal(raw, &data); err == nil {
				*slot = &NullableJSON{Data: data, IsNull: false}
			}
		}
	}

	if dbc.TrackingOpensConsent.Valid {
		c.TrackingOpensConsent = &NullableString{String: dbc.TrackingOpensConsent.String}
	}
	if dbc.TrackingClicksConsent.Valid {
		c.TrackingClicksConsent = &NullableString{String: dbc.TrackingClicksConsent.String}
	}
	if dbc.TrackingConsentUpdatedAt.Valid {
		c.TrackingConsentUpdatedAt = &NullableTime{Time: dbc.TrackingConsentUpdatedAt.Time}
	}
	if dbc.TrackingConsentSource.Valid {
		c.TrackingConsentSource = &NullableString{String: dbc.TrackingConsentSource.String}
	}

	return c, nil
}

// GetContactsRequest represents a request to get contacts with filters and pagination
type GetContactsRequest struct {
	// Required fields
	WorkspaceID string `json:"workspace_id" valid:"required,alphanum,stringlength(1|20)"`

	// Optional filters
	Email             string   `json:"email,omitempty" valid:"optional"`
	ExternalID        string   `json:"external_id,omitempty" valid:"optional"`
	FirstName         string   `json:"first_name,omitempty" valid:"optional"`
	LastName          string   `json:"last_name,omitempty" valid:"optional"`
	FullName          string   `json:"full_name,omitempty" valid:"optional"`
	Phone             string   `json:"phone,omitempty" valid:"optional"`
	Country           string   `json:"country,omitempty" valid:"optional"`
	Language          string   `json:"language,omitempty" valid:"optional"`
	ListID            string   `json:"list_id,omitempty" valid:"optional"`
	ContactListStatus string   `json:"contact_list_status,omitempty" valid:"optional"`
	Segments          []string `json:"segments,omitempty" valid:"optional"`

	// Tracking consent filters: granted, denied or unknown (no value recorded).
	TrackingOpensConsent  string `json:"tracking_opens_consent,omitempty" valid:"optional"`
	TrackingClicksConsent string `json:"tracking_clicks_consent,omitempty" valid:"optional"`

	// Join contact_lists
	WithContactLists bool `json:"with_contact_lists,omitempty" valid:"optional"`

	// Pagination
	Limit  int    `json:"limit,omitempty" valid:"optional,range(1|100)"`
	Cursor string `json:"cursor,omitempty" valid:"optional"`
}

// FromQueryParams populates the request from URL query parameters
func (r *GetContactsRequest) FromQueryParams(params url.Values) error {
	r.WorkspaceID = params.Get("workspace_id")
	r.Email = params.Get("email")
	r.ExternalID = params.Get("external_id")
	r.FirstName = params.Get("first_name")
	r.LastName = params.Get("last_name")
	r.FullName = params.Get("full_name")
	r.Phone = params.Get("phone")
	r.Country = params.Get("country")
	r.Language = params.Get("language")
	r.ListID = params.Get("list_id")
	r.ContactListStatus = params.Get("contact_list_status")
	r.Cursor = params.Get("cursor")
	r.TrackingOpensConsent = params.Get("tracking_opens_consent")
	r.TrackingClicksConsent = params.Get("tracking_clicks_consent")
	if err := validateTrackingConsentFilter("tracking_opens_consent", r.TrackingOpensConsent); err != nil {
		return err
	}
	if err := validateTrackingConsentFilter("tracking_clicks_consent", r.TrackingClicksConsent); err != nil {
		return err
	}

	// Parse segments array
	if segments, ok := params["segments[]"]; ok && len(segments) > 0 {
		r.Segments = segments
	}

	// Validate workspace ID
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}

	// Parse limit
	if limitStr := params.Get("limit"); limitStr != "" {
		limit, err := strconv.Atoi(limitStr)
		if err != nil {
			return fmt.Errorf("invalid limit: %w", err)
		}
		if limit < 1 || limit > 100 {
			return fmt.Errorf("limit must be between 1 and 100")
		}
		r.Limit = limit
	}

	// Parse with_contact_lists
	if withContactListsStr := params.Get("with_contact_lists"); withContactListsStr != "" {
		withContactLists, err := strconv.ParseBool(withContactListsStr)
		if err != nil {
			return fmt.Errorf("invalid with_contact_lists: %w", err)
		}
		r.WithContactLists = withContactLists
	}

	return nil
}

// TrackingConsentFilterUnknown selects contacts with no consent recorded.
const TrackingConsentFilterUnknown = "unknown"

func validateTrackingConsentFilter(field, value string) error {
	switch value {
	case "", TrackingConsentGranted, TrackingConsentDenied, TrackingConsentFilterUnknown:
		return nil
	default:
		return fmt.Errorf("invalid %s %q: must be granted, denied or unknown", field, value)
	}
}

// GetContactsResponse represents the response from getting contacts
type GetContactsResponse struct {
	Contacts   []*Contact `json:"contacts"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

// Validate ensures that the request has all required fields and valid values
func (r *GetContactsRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if err := validateTrackingConsentFilter("tracking_opens_consent", r.TrackingOpensConsent); err != nil {
		return err
	}
	if err := validateTrackingConsentFilter("tracking_clicks_consent", r.TrackingClicksConsent); err != nil {
		return err
	}

	// Set default limit if not provided
	if r.Limit == 0 {
		r.Limit = 20
	}

	// Enforce maximum limit
	if r.Limit > 100 {
		r.Limit = 100
	}

	return nil
}

// Request/Response types
type GetContactByEmailRequest struct {
	WorkspaceID string `json:"workspace_id" valid:"required"`
	Email       string `json:"email" valid:"required,email"`
}

type GetContactByExternalIDRequest struct {
	WorkspaceID string `json:"workspace_id" valid:"required"`
	ExternalID  string `json:"external_id" valid:"required"`
}

type DeleteContactRequest struct {
	WorkspaceID string `json:"workspace_id" valid:"required"`
	Email       string `json:"email" valid:"required,email"`
}

func (r *DeleteContactRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if r.Email == "" {
		return fmt.Errorf("email is required")
	}
	if !govalidator.IsEmail(r.Email) {
		return fmt.Errorf("invalid email format")
	}
	return nil
}

// Add the request type for batch importing contacts
type BatchImportContactsRequest struct {
	WorkspaceID      string          `json:"workspace_id" valid:"required"`
	Contacts         json.RawMessage `json:"contacts" valid:"required"`
	SubscribeToLists []string        `json:"subscribe_to_lists,omitempty"` // Optional: subscribe contacts to these lists
	// EmailCheck is "mark_only" for a caller whose rows must never be rejected (the casino sync):
	// an invalid address is imported, marked invalid and kept out of every list. Empty rejects.
	EmailCheck string `json:"email_check,omitempty"`
	// The fields below are for email_check "verified" only (the cold upload, staged and checked in
	// the background) and refused with any other mode.
	// VerifiedName labels the job; VerifiedJobID appends the rows to a running upload of an earlier
	// request (a file sent in several calls); ImportAllAnyway stages addresses an earlier upload
	// already holds; DryRun answers the new / already-in-a-job split and stages nothing;
	// ContentHash is the hash of the whole file when it is sent in several calls.
	VerifiedName    string `json:"verified_name,omitempty"`
	VerifiedJobID   string `json:"verified_job_id,omitempty"`
	ImportAllAnyway bool   `json:"import_all_anyway,omitempty"`
	DryRun          bool   `json:"dry_run,omitempty"`
	ContentHash     string `json:"content_hash,omitempty"`
	// RowOffset is how many lines of the file come before this part (see EmailValidationStageRequest).
	RowOffset *int `json:"row_offset,omitempty"`
	// ExistingContacts is "skip" (the default: an address that is already a contact is not
	// checked, not added to the lists and not changed) or "update" (it is checked and upserted).
	ExistingContacts string `json:"existing_contacts,omitempty"`
}

func (r *BatchImportContactsRequest) Validate() (contacts []*Contact, workspaceID string, err error) {
	if r.WorkspaceID == "" {
		return nil, "", fmt.Errorf("workspace_id is required")
	}

	// Parse the raw JSON bytes directly as an array
	jsonResult := gjson.ParseBytes(r.Contacts)
	if !jsonResult.IsArray() {
		return nil, "", fmt.Errorf("contacts must be an array")
	}

	contactsArray := jsonResult.Array()
	if len(contactsArray) == 0 {
		return nil, "", fmt.Errorf("contacts array is empty")
	}

	// Parse each contact
	// Note: We don't validate individual contacts here - that's done in the service layer
	// This allows for partial success (some contacts succeed, some fail validation)
	contacts = make([]*Contact, 0, len(contactsArray))
	for _, contactJson := range contactsArray {
		contact, err := FromJSON(contactJson)
		if err != nil {
			// For unparseable contacts, create an empty contact that will fail validation in the service.
			// One whose email itself is what failed keeps the address, so the address check can name
			// it (and the reason) in the rejected rows instead of dropping it unseen.
			contact = &Contact{}
			if raw := NormalizeEmail(contactJson.Get("email").String()); raw != "" && !govalidator.IsEmail(raw) {
				contact.Email = raw
			}
		}
		contacts = append(contacts, contact)
	}
	return contacts, r.WorkspaceID, nil
}

type UpsertContactRequest struct {
	WorkspaceID string          `json:"workspace_id" valid:"required"`
	Contact     json.RawMessage `json:"contact" valid:"required"`
	// EmailCheck is "mark_only" for a caller whose contact must never be refused; see
	// BatchImportContactsRequest.
	EmailCheck string `json:"email_check,omitempty"`
}

func (r *UpsertContactRequest) Validate() (contact *Contact, workspaceID string, err error) {
	if r.WorkspaceID == "" {
		return nil, "", fmt.Errorf("workspace_id is required")
	}
	jsonResult := gjson.ParseBytes(r.Contact)
	if !jsonResult.Exists() {
		return nil, "", fmt.Errorf("contact field is required")
	}
	contact, err = FromJSON(jsonResult)
	if err != nil {
		// An address that is not an address is not a malformed request: the address check names
		// it (reason `syntax`) in the answer, as it does for an import row. The contact carries
		// the raw normalised address and nothing else, and the service refuses to store it.
		if errors.Is(err, ErrInvalidEmailFormat) {
			return &Contact{Email: NormalizeEmail(jsonResult.Get("email").String())}, r.WorkspaceID, nil
		}
		return nil, "", fmt.Errorf("invalid contact: %w", err)
	}
	return contact, r.WorkspaceID, nil
}

// VerifiedContactsWrite is what the verified pipeline writes for a batch of rows that passed.
type VerifiedContactsWrite struct {
	Contacts []*Contact
	// Checks holds one address check result per contact.
	Checks []EmailCheckWrite
	// ListIDs are every list the contacts join: all of them or none.
	ListIDs []string
	// SkipExisting leaves an address that is already a contact alone.
	SkipExisting bool
	// Protection is the fields the write may fill or make stricter on an existing contact, and
	// never looser.
	Protection ContactProtection
}

// VerifiedContactsOutcome says what became of each address of a VerifiedContactsWrite.
type VerifiedContactsOutcome struct {
	// Written are the addresses whose contact was created (or updated, when existing contacts
	// are updated), now on every list.
	Written []string
	// AlreadyContact are the addresses that were already contacts when the write came (skip mode).
	AlreadyContact []string
	// Suppressed are the addresses in email_suppressions: not written.
	Suppressed []string
	// KeptStricter are the written addresses that kept a stricter protection than the row had.
	KeptStricter []string
}

// ExistingContacts says what an upload does with an address that is already a contact.
const (
	// ExistingContactsSkip (the default) leaves such an address alone: not checked, not added to
	// the new lists, not changed in any field.
	ExistingContactsSkip = "skip"
	// ExistingContactsUpdate checks it like any other and upserts it into the new lists.
	ExistingContactsUpdate = "update"
)

// VerifiedImportOptions are the options of a verified import.
type VerifiedImportOptions struct {
	Name            string
	JobID           string
	ImportAllAnyway bool
	DryRun          bool
	ContentHash     string
	RowOffset       *int
	// ExistingContacts is "skip" (default) or "update" (see ExistingContactsSkip).
	ExistingContacts string
}

type BatchImportContactsResponse struct {
	Operations []*UpsertContactOperation `json:"operations"`
	// Rejected lists the rows left out because of their address, one entry per row, in request
	// order. Always present (an empty array when nothing was rejected). An import in which every
	// row is rejected is still a 200 with every row here and no operations.
	Rejected []RejectedContact `json:"rejected"`
	// KeptStricter is how many existing contacts kept a stricter protection (self-excluded,
	// account disabled, no marketing) than their row carried.
	KeptStricter int    `json:"kept_stricter,omitempty"`
	Error        string `json:"error,omitempty"`
	// Verified is the answer of a verified (cold) import: the job the rows were staged in and the
	// new / already-in-a-job split. Operations and Rejected are empty then: nothing is inserted
	// until the address passes.
	Verified *EmailValidationStageResult `json:"verified,omitempty"`

	// Err carries the typed error behind Error when the import was refused — for
	// lack of a permission, or because the credential could not be authenticated
	// at all. Error is prose, so a typed error set there alone cannot be reached
	// by errors.As and the handler has nothing to answer 401 or 403 with, leaving
	// a revoked key reported as a client mistake. Not serialized: Error stays the
	// wire form every client already reads.
	Err error `json:"-"`
}

const (
	UpsertContactOperationCreate = "create"
	UpsertContactOperationUpdate = "update"
	UpsertContactOperationError  = "error"
	// UpsertContactOperationRejected: the address check refused the contact; Rejected says why.
	UpsertContactOperationRejected = "rejected"

	// BulkImportChunkSize is the max contacts per INSERT query.
	// 500 * 40 params = 20,000 (safely under PostgreSQL's 65,535 param limit).
	BulkImportChunkSize = 500

	// BulkListAssignMaxRows is the max rows (email x listID cross-product) per INSERT.
	// 13,000 * 5 params = 65,000 (safely under PostgreSQL's 65,535 param limit).
	BulkListAssignMaxRows = 13000
)

type UpsertContactOperation struct {
	Email  string `json:"email"`
	Action string `json:"action"` // create, update, error or rejected
	Error  string `json:"error,omitempty"`

	// Rejected is set with action "rejected": the one row the address check refused (row 1).
	Rejected []RejectedContact `json:"rejected,omitempty"`

	// Contact is the stored row read back after the write. An upsert merges field
	// by field, so what the caller sent is not what the database now holds: the
	// resolved external_id, the timezone, the custom fields as merged and the
	// timestamps the database assigned are all unknowable from the request alone,
	// and an automation step chaining off this response has nothing else to map.
	//
	// omitempty because this is additive: a client that predates the field sees
	// the exact wire shape it saw before. It is also why a failed read-back leaves
	// this nil rather than failing the operation — the write has already committed,
	// and reporting an error there would invite a retry of a successful upsert.
	Contact *Contact `json:"contact,omitempty"`

	// Err carries the typed error behind Error when the upsert was refused — for
	// lack of a permission or for a failed authentication — for the same reason as
	// on BatchImportContactsResponse. A genuine per-contact failure (invalid
	// contact, repository error) leaves it nil and keeps reporting through Error
	// alone.
	Err error `json:"-"`
}

// ContactService provides operations for managing contacts
type ContactService interface {
	// GetContactByEmail retrieves a contact by email
	GetContactByEmail(ctx context.Context, workspaceID string, email string) (*Contact, error)

	// GetContactByExternalID retrieves a contact by external ID
	GetContactByExternalID(ctx context.Context, workspaceID string, externalID string) (*Contact, error)

	// GetContacts retrieves contacts with filters and pagination
	GetContacts(ctx context.Context, req *GetContactsRequest) (*GetContactsResponse, error)

	// DeleteContact deletes a contact by email
	DeleteContact(ctx context.Context, workspaceID string, email string) error

	// SetEmailChecks stores results of a mailbox check on the contacts they are about, and
	// changes nothing else of them. For a workspace owner or an API key.
	SetEmailChecks(ctx context.Context, workspaceID string, checks []EmailCheckWrite) (*SetEmailChecksResult, error)

	// BatchImportContacts imports a batch of contacts (create or update). Every address is
	// checked first: an invalid one is left out and reported in the answer's Rejected rows,
	// unless the mode is EmailCheckMarkOnly, which imports it, marks it invalid and keeps it off
	// every list. Without a mode the check enforces.
	BatchImportContacts(ctx context.Context, workspaceID string, contacts []*Contact, listIDs []string, mode ...EmailCheckMode) *BatchImportContactsResponse

	// StageVerifiedImport is the verified (cold) mode of contacts.import: the rows are staged in a
	// job, not inserted, and the answer says which are new and which an earlier upload holds.
	StageVerifiedImport(ctx context.Context, workspaceID string, contacts []*Contact, listIDs []string, opts VerifiedImportOptions) (*EmailValidationStageResult, error)

	// UpsertContact creates a new contact or updates an existing one. It runs no address check:
	// the transactional send, the Supabase hook and the demo seeder call it, and their mail is
	// never blocked on an address. The contacts.upsert endpoint calls UpsertContactChecked.
	UpsertContact(ctx context.Context, workspaceID string, contact *Contact) UpsertContactOperation

	// UpsertContactChecked is UpsertContact behind the address check, for the contacts.upsert
	// endpoint: an invalid address answers with action "rejected" (the row is not stored), or
	// with the mark_only mode is stored, marked invalid.
	UpsertContactChecked(ctx context.Context, workspaceID string, contact *Contact, mode ...EmailCheckMode) UpsertContactOperation

	// CountContacts returns the total number of contacts in a workspace
	CountContacts(ctx context.Context, workspaceID string) (int, error)
}

// ContactRepository is the interface for contact operations
// BulkUpsertResult represents the result of a single contact upsert operation in a bulk operation
type BulkUpsertResult struct {
	Email string
	IsNew bool // true if inserted, false if updated
	// KeptStricter: the contact kept a stricter protection than its row carried.
	KeptStricter bool
}

type ContactRepository interface {
	// GetContactByEmail retrieves a contact by email
	GetContactByEmail(ctx context.Context, workspaceID, email string) (*Contact, error)

	// GetContactByExternalID retrieves a contact by external ID
	GetContactByExternalID(ctx context.Context, workspaceID string, externalID string) (*Contact, error)

	// GetContacts retrieves contacts with filtering and pagination
	GetContacts(ctx context.Context, req *GetContactsRequest) (*GetContactsResponse, error)

	// DeleteContact deletes a contact
	DeleteContact(ctx context.Context, workspaceID string, email string) error

	// UpsertContact creates or updates a contact
	UpsertContact(ctx context.Context, workspaceID string, contact *Contact) (bool, error)

	// UpsertContactChecked is UpsertContact that also stores the address check result on the
	// contact row. Both are written in one transaction: a result that cannot be stored undoes
	// the contact write, so a contact never exists half way (stored, but still "unchecked").
	UpsertContactChecked(ctx context.Context, workspaceID string, contact *Contact, check EmailCheckWrite) (bool, error)

	// CreateContactIfAbsent inserts the contact and reports whether it landed,
	// leaving an existing row untouched. For callers that may only ever ADD a
	// contact, never modify one — an unauthenticated caller must not be able to
	// rewrite a stored profile by naming its address.
	CreateContactIfAbsent(ctx context.Context, workspaceID string, contact *Contact) (bool, error)

	// BulkUpsertContacts creates or updates multiple contacts in a single operation
	BulkUpsertContacts(ctx context.Context, workspaceID string, contacts []*Contact) ([]BulkUpsertResult, error)

	// BulkUpsertContactsProtected is BulkUpsertContactsChecked for an import a person makes: the
	// protecting fields of an existing contact are filled or made stricter, never looser. It is
	// decided by the row as it is at the moment of the write.
	BulkUpsertContactsProtected(ctx context.Context, workspaceID string, contacts []*Contact, checks []EmailCheckWrite, protection ContactProtection) ([]BulkUpsertResult, error)

	// BulkUpsertContactsChecked is BulkUpsertContacts that also stores the address check results
	// (one per address, for the contacts in this call) in the same transaction as the contacts.
	BulkUpsertContactsChecked(ctx context.Context, workspaceID string, contacts []*Contact, checks []EmailCheckWrite) ([]BulkUpsertResult, error)

	// WriteVerifiedContacts writes the contacts of the verified pipeline's passed rows, their
	// address check results and their list memberships, ALL in the caller's transaction: nothing
	// is written unless everything is, and the caller commits (it moves the rows' own state in
	// the same transaction). An address in email_suppressions is not written. With SkipExisting
	// an address that is already a contact is left exactly as it is (no field, no list).
	WriteVerifiedContacts(ctx context.Context, tx *sql.Tx, write VerifiedContactsWrite) (*VerifiedContactsOutcome, error)

	// SetEmailChecks stores results of a mailbox check on existing contacts: the four
	// email_check columns, nothing else, not even updated_at. Neither trigger of the contacts
	// table compares those columns, so it writes no timeline entry (which would start flows and
	// recompute segments) and no webhook delivery. Of two results the newer one stays.
	SetEmailChecks(ctx context.Context, workspaceID string, checks []EmailCheckWrite) (*SetEmailChecksResult, error)

	// DeliveredEmails returns the given addresses (lower-cased) that already have a delivered
	// message in message_history: the mailbox is known to work.
	DeliveredEmails(ctx context.Context, workspaceID string, emails []string) (map[string]bool, error)

	// GetContactsForBroadcast retrieves contacts based on broadcast audience settings
	// Uses cursor-based pagination: afterEmail is the last email from the previous batch (empty for first batch)
	GetContactsForBroadcast(ctx context.Context, workspaceID string, audience AudienceSettings, limit int, afterEmail string) ([]*ContactWithList, error)

	// CountContactsForBroadcast counts contacts based on broadcast audience settings
	CountContactsForBroadcast(ctx context.Context, workspaceID string, audience AudienceSettings) (int, error)

	// Count returns the total number of contacts in a workspace
	Count(ctx context.Context, workspaceID string) (int, error)

	// GetBatchForSegment retrieves a batch of email addresses for segment processing
	GetBatchForSegment(ctx context.Context, workspaceID string, offset int64, limit int) ([]string, error)

	// MarkEmailsAsBounced flips contact_lists.status to 'bounced' on every row
	// each given email has that is 'active' or 'pending', and on no other: an
	// 'unsubscribed' row keeps its status (a bounce never overwrites an opt-out),
	// and 'complained' and 'bounced' rows are already terminal. The row of a
	// contact removed from a list takes the bounce too (when it was active or
	// pending) and stays removed. The track_contact_list_changes trigger emits
	// list.bounced for a row still on the list; a removed row's bounce records
	// nothing.
	MarkEmailsAsBounced(ctx context.Context, workspaceID string, emails []string, at time.Time) error
}

// FromJSON parses JSON data into a Contact struct
// The JSON data can be provided as a []byte or as a gjson.Result
func FromJSON(data interface{}) (*Contact, error) {
	var jsonResult gjson.Result

	switch v := data.(type) {
	case []byte:
		jsonResult = gjson.ParseBytes(v)
	case gjson.Result:
		jsonResult = v
	case string:
		jsonResult = gjson.Parse(v)
	default:
		return nil, fmt.Errorf("unsupported data type: %T", data)
	}

	// Extract required fields and normalize email for consistent storage and lookups
	email := NormalizeEmail(jsonResult.Get("email").String())
	if email == "" {
		return nil, fmt.Errorf("email is required")
	}

	// Validate email format
	if !govalidator.IsEmail(email) {
		return nil, ErrInvalidEmailFormat
	}

	// Create the contact with required fields
	contact := &Contact{
		Email: email,
	}

	// created_at is optional. Absent or null leaves CreatedAt zero, which the
	// writers read as "not supplied" (a new contact is dated now, a stored one
	// keeps its date). It goes through parseNullableTime so a bad value fails like
	// the other time fields; a time in the future is accepted as given. The value
	// is cut to microseconds, which is what PostgreSQL stores, and must then fall
	// in years 1900 to 2100 in UTC. The range keeps to real dates, so offsets,
	// database session time zones and storage rounding at the far ends of the
	// calendar cannot produce a date that fails to read back (the zero time is
	// year 1, so the range refuses it too).
	var createdAt *NullableTime
	if err := parseNullableTime(jsonResult, "created_at", &createdAt); err != nil {
		return nil, err
	}
	if createdAt != nil && !createdAt.IsNull {
		createdAtUTC := createdAt.Time.UTC().Truncate(time.Microsecond)
		if year := createdAtUTC.Year(); year < 1900 || year > 2100 {
			return nil, fmt.Errorf("created_at must fall between years 1900 and 2100 in UTC")
		}
		contact.CreatedAt = createdAtUTC
	}

	// Parse nullable string fields
	if err := parseNullableString(jsonResult, "external_id", &contact.ExternalID); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "timezone", &contact.Timezone); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "language", &contact.Language); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "first_name", &contact.FirstName); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "last_name", &contact.LastName); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "full_name", &contact.FullName); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "phone", &contact.Phone); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "address_line_1", &contact.AddressLine1); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "address_line_2", &contact.AddressLine2); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "country", &contact.Country); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "postcode", &contact.Postcode); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "state", &contact.State); err != nil {
		return nil, err
	}
	if err := parseNullableString(jsonResult, "job_title", &contact.JobTitle); err != nil {
		return nil, err
	}

	// Parse custom string fields
	for i, slot := range contact.CustomStringSlots() {
		if err := parseNullableString(jsonResult, fmt.Sprintf("custom_string_%d", i+1), slot); err != nil {
			return nil, err
		}
	}

	// Parse custom number fields
	for i, slot := range contact.CustomNumberSlots() {
		if err := parseNullableFloat(jsonResult, fmt.Sprintf("custom_number_%d", i+1), slot); err != nil {
			return nil, err
		}
	}

	// Parse custom datetime fields
	for i, slot := range contact.CustomDatetimeSlots() {
		if err := parseNullableTime(jsonResult, fmt.Sprintf("custom_datetime_%d", i+1), slot); err != nil {
			return nil, err
		}
	}

	// Tracking consent
	if err := parseNullableString(jsonResult, "tracking_opens_consent", &contact.TrackingOpensConsent); err != nil {
		return nil, err
	}
	contact.TrackingOpensConsent = canonicalTrackingConsent(contact.TrackingOpensConsent)
	if err := ValidateTrackingConsentValue(TrackingConsentValue(contact.TrackingOpensConsent)); err != nil {
		return nil, fmt.Errorf("tracking_opens_consent: %w", err)
	}
	if err := parseNullableString(jsonResult, "tracking_clicks_consent", &contact.TrackingClicksConsent); err != nil {
		return nil, err
	}
	contact.TrackingClicksConsent = canonicalTrackingConsent(contact.TrackingClicksConsent)
	if err := ValidateTrackingConsentValue(TrackingConsentValue(contact.TrackingClicksConsent)); err != nil {
		return nil, fmt.Errorf("tracking_clicks_consent: %w", err)
	}
	if err := parseNullableString(jsonResult, "tracking_consent_source", &contact.TrackingConsentSource); err != nil {
		return nil, err
	}
	if err := parseNullableTime(jsonResult, "tracking_consent_updated_at", &contact.TrackingConsentUpdatedAt); err != nil {
		return nil, err
	}

	// Parse custom JSON fields if they exist
	for i, slot := range contact.CustomJSONSlots() {
		field := fmt.Sprintf("custom_json_%d", i+1)
		if value := jsonResult.Get(field); value.Exists() {
			// Check if the value is explicitly null
			if value.Type == gjson.Null {
				// Set the field as null
				*slot = &NullableJSON{Data: nil, IsNull: true}
				continue
			}

			// Any JSON value is stored, not objects and arrays alone.
			//
			// The column is jsonb, which holds a scalar perfectly well, and the
			// other endpoint that writes these slots already did: lists.subscribe
			// decodes its contact through encoding/json into NullableJSON, whose
			// UnmarshalJSON takes whatever parses. So the two endpoints disagreed
			// about the same five columns — the same body storing "gold" through
			// lists.subscribe and answering 400 through contacts.upsert or
			// contacts.import — and only this branch made them differ.
			//
			// Widening rather than tightening the other side because the strict
			// reading was never enforceable: the value is only ever read back with
			// jsonb subscripting and ->>, which answer NULL on a scalar rather
			// than raising.
			// Set the custom JSON field
			*slot = &NullableJSON{Data: value.Value(), IsNull: false}
		}
	}

	return contact, nil
}

// trimUnicodeSpace trims all Unicode whitespace characters from a string,
// including non-breaking space (NBSP, U+00A0) which is not trimmed by strings.TrimSpace.
// This is important for CSV imports where NBSP characters can prevent email delivery.
func trimUnicodeSpace(s string) string {
	return strings.TrimFunc(s, unicode.IsSpace)
}

// NormalizeEmail normalizes an email address by trimming whitespace and converting to lowercase.
// This ensures consistent storage and lookups regardless of input case.
func NormalizeEmail(email string) string {
	return strings.ToLower(trimUnicodeSpace(email))
}

// Helper functions for parsing nullable fields from JSON
func parseNullableString(result gjson.Result, field string, target **NullableString) error {
	if value := result.Get(field); value.Exists() {
		switch value.Type {
		case gjson.Null:
			*target = &NullableString{IsNull: true}
		case gjson.String:
			*target = &NullableString{String: trimUnicodeSpace(value.String()), IsNull: false}
		default:
			return fmt.Errorf("invalid type for %s: expected string, got %s", field, value.Type)
		}
	}
	return nil
}

func parseNullableFloat(result gjson.Result, field string, target **NullableFloat64) error {
	if value := result.Get(field); value.Exists() {
		switch value.Type {
		case gjson.Null:
			*target = &NullableFloat64{IsNull: true}
		case gjson.Number:
			*target = &NullableFloat64{Float64: value.Float(), IsNull: false}
		default:
			return fmt.Errorf("invalid type for %s: expected number, got %s", field, value.Type)
		}
	}
	return nil
}

func parseNullableTime(result gjson.Result, field string, target **NullableTime) error {
	if value := result.Get(field); value.Exists() {
		switch value.Type {
		case gjson.Null:
			*target = &NullableTime{IsNull: true}
		case gjson.String:
			t, err := time.Parse(time.RFC3339, value.String())
			if err != nil {
				return fmt.Errorf("invalid time format for %s: %v", field, err)
			}
			*target = &NullableTime{Time: t, IsNull: false}
		default:
			return fmt.Errorf("invalid type for %s: expected string, got %s", field, value.Type)
		}
	}
	return nil
}

// mergeNullableSlots overwrites each destination slot whose source slot holds
// a value — a non-nil pointer, an explicit JSON null included. A nil source
// pointer means the field was not sent, and the stored value stays.
func mergeNullableSlots[T any](dst, src []**T) {
	for i := range dst {
		if *src[i] != nil {
			*dst[i] = *src[i]
		}
	}
}

// Merge updates non-nil fields from another contact
func (c *Contact) Merge(other *Contact) {
	if other == nil {
		return
	}

	// Required fields
	if other.Email != "" {
		c.Email = other.Email
	}

	// Optional fields
	if other.ExternalID != nil {
		c.ExternalID = other.ExternalID
	}
	if other.Timezone != nil {
		c.Timezone = other.Timezone
	}
	if other.Language != nil {
		c.Language = other.Language
	}
	if other.FirstName != nil {
		c.FirstName = other.FirstName
	}
	if other.LastName != nil {
		c.LastName = other.LastName
	}
	if other.FullName != nil {
		c.FullName = other.FullName
	}
	if other.Phone != nil {
		c.Phone = other.Phone
	}
	if other.AddressLine1 != nil {
		c.AddressLine1 = other.AddressLine1
	}
	if other.AddressLine2 != nil {
		c.AddressLine2 = other.AddressLine2
	}
	if other.Country != nil {
		c.Country = other.Country
	}
	if other.Postcode != nil {
		c.Postcode = other.Postcode
	}
	if other.State != nil {
		c.State = other.State
	}
	if other.JobTitle != nil {
		c.JobTitle = other.JobTitle
	}

	// Custom fields: a slot the update named (including an explicit null)
	// replaces the stored one; a slot it left out keeps what is stored. The
	// same rule the hand-written fields above follow, over the slot lists.
	mergeNullableSlots(c.CustomStringSlots(), other.CustomStringSlots())
	mergeNullableSlots(c.CustomNumberSlots(), other.CustomNumberSlots())
	mergeNullableSlots(c.CustomDatetimeSlots(), other.CustomDatetimeSlots())
	mergeNullableSlots(c.CustomJSONSlots(), other.CustomJSONSlots())

	// Tracking consent
	if other.TrackingOpensConsent != nil {
		c.TrackingOpensConsent = other.TrackingOpensConsent
	}
	if other.TrackingClicksConsent != nil {
		c.TrackingClicksConsent = other.TrackingClicksConsent
	}
	if other.TrackingConsentSource != nil {
		c.TrackingConsentSource = other.TrackingConsentSource
	}
	if other.TrackingConsentUpdatedAt != nil {
		c.TrackingConsentUpdatedAt = other.TrackingConsentUpdatedAt
	}

	// Update timestamps
	if !other.CreatedAt.IsZero() {
		c.CreatedAt = other.CreatedAt
	}
	if !other.UpdatedAt.IsZero() {
		c.UpdatedAt = other.UpdatedAt
	}

	// Update DB timestamps
	if !other.DBCreatedAt.IsZero() {
		c.DBCreatedAt = other.DBCreatedAt
	}
	if !other.DBUpdatedAt.IsZero() {
		c.DBUpdatedAt = other.DBUpdatedAt
	}
}

// MergeContactLists merges a new contact list into the contact's existing lists
func (c *Contact) MergeContactLists(list *ContactList) {
	// If this is the first list, initialize the slice
	if c.ContactLists == nil {
		c.ContactLists = []*ContactList{list}
		return
	}

	// Check if the list already exists
	for i, existingList := range c.ContactLists {
		if existingList.ListID == list.ListID {
			// Update the existing list
			c.ContactLists[i] = list
			return
		}
	}

	// If we get here, this is a new list, so append it
	c.ContactLists = append(c.ContactLists, list)
}

// ToMapOfAny converts the contact to a MapOfAny using JSON marshal/unmarshal
// This is useful for template rendering or API responses
func (c *Contact) ToMapOfAny() (MapOfAny, error) {
	// Marshal the contact to JSON
	jsonBytes, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal contact: %w", err)
	}

	// Unmarshal the JSON bytes into a MapOfAny
	var result MapOfAny
	if err := json.Unmarshal(jsonBytes, &result); err != nil {
		return nil, fmt.Errorf("failed to unmarshal contact to map: %w", err)
	}

	return result, nil
}

// ContactWithList represents a contact with information about which list it belongs to
type ContactWithList struct {
	Contact  *Contact `json:"contact"`   // The contact
	ListID   string   `json:"list_id"`   // ID of the list that the contact belongs to
	ListName string   `json:"list_name"` // Name of the list that the contact belongs to
}
