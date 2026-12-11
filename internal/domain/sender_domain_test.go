package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func senderDomainIntPtr(v int) *int    { return &v }
func senderDomainStrPtr(v string) *string { return &v }
func senderDomainBoolPtr(v bool) *bool { return &v }

func TestSenderDomainOfEmail(t *testing.T) {
	assert.Equal(t, "mail.example.com", SenderDomainOfEmail("news@mail.example.com"))
	assert.Equal(t, "gmail.com", SenderDomainOfEmail("a+b@GMAIL.COM"))
	// The last "@" decides, as it does for the destination groups.
	assert.Equal(t, "b.com", SenderDomainOfEmail("\"a@b\"@b.com"))
	assert.Equal(t, "", SenderDomainOfEmail("nodomain"))
	assert.Equal(t, "", SenderDomainOfEmail("trailing@"))
}

func TestSenderDomainWarmupOn(t *testing.T) {
	on := func(status string) bool {
		record := &SenderDomain{WarmupStatus: senderDomainStrPtr(status)}
		return record.WarmupOn()
	}
	assert.True(t, on(SenderWarmupStatusWarming))
	assert.True(t, on(SenderWarmupStatusHeld))
	assert.True(t, on(SenderWarmupStatusSteppedBack))
	assert.False(t, on(SenderWarmupStatusWarm), "a domain off the ramp is not on warm-up")
	assert.False(t, on(SenderWarmupStatusOff))
	assert.False(t, on(""), "a domain never added has no status at all")
	var never *SenderDomain = &SenderDomain{}
	assert.False(t, never.WarmupOn())
}

func TestUpdateSenderDomainRequestValidate(t *testing.T) {
	base := func() UpdateSenderDomainRequest {
		return UpdateSenderDomainRequest{
			WorkspaceID: "ws1",
			Domain:      "mail.example.com",
			DailyCap:    senderDomainIntPtr(500),
		}
	}

	t.Run("accepts a plain cap change", func(t *testing.T) {
		req := base()
		require.NoError(t, req.Validate())
	})

	refusals := map[string]func(*UpdateSenderDomainRequest){
		"no workspace":     func(r *UpdateSenderDomainRequest) { r.WorkspaceID = "" },
		"no domain":        func(r *UpdateSenderDomainRequest) { r.Domain = "" },
		"an address":       func(r *UpdateSenderDomainRequest) { r.Domain = "news@mail.example.com" },
		"negative cap":     func(r *UpdateSenderDomainRequest) { r.DailyCap = senderDomainIntPtr(-1) },
		"negative day":     func(r *UpdateSenderDomainRequest) { r.WarmupDay = senderDomainIntPtr(-1) },
		"unknown status":   func(r *UpdateSenderDomainRequest) { r.WarmupStatus = senderDomainStrPtr("fast") },
		"unknown block":    func(r *UpdateSenderDomainRequest) { r.BlocklistStatus = senderDomainStrPtr("maybe") },
		"invalid vendor":   func(r *UpdateSenderDomainRequest) { r.VendorInfo = json.RawMessage("{not json") },
		"negative target":  func(r *UpdateSenderDomainRequest) { r.WarmupTargetCap = senderDomainIntPtr(-1) },
	}
	for name, spoil := range refusals {
		t.Run(name, func(t *testing.T) {
			req := base()
			spoil(&req)
			assert.Error(t, req.Validate())
		})
	}

	t.Run("every warm-up and blocklist status is accepted", func(t *testing.T) {
		for _, status := range SenderWarmupStatuses {
			req := base()
			req.WarmupStatus = senderDomainStrPtr(status)
			assert.NoError(t, req.Validate(), status)
		}
		for _, status := range []string{SenderDomainBlocklistListed, SenderDomainBlocklistClear} {
			req := base()
			req.BlocklistStatus = senderDomainStrPtr(status)
			assert.NoError(t, req.Validate(), status)
		}
	})
}

func TestUpdateSenderDomainRequestWritableOnlyByAPIKey(t *testing.T) {
	req := UpdateSenderDomainRequest{WorkspaceID: "ws1", Domain: "d.example"}
	assert.False(t, req.WritableOnlyByAPIKey())
	req.BlocklistStatus = senderDomainStrPtr(SenderDomainBlocklistListed)
	assert.True(t, req.WritableOnlyByAPIKey())

	req = UpdateSenderDomainRequest{WorkspaceID: "ws1", Domain: "d.example", VendorInfo: json.RawMessage(`{}`)}
	assert.True(t, req.WritableOnlyByAPIKey())
}

func TestUpdateSenderDomainRequestAppliedTo(t *testing.T) {
	now := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	day := 4
	status := SenderWarmupStatusWarming
	reason := "clean day"
	existing := &SenderDomain{
		Domain:         "mail.example.com",
		DailyCap:       976,
		WarmupDay:      &day,
		WarmupStatus:   &status,
		LastReason:     &reason,
		BlocklistSince: &now,
	}

	t.Run("writes what it names and keeps the rest", func(t *testing.T) {
		next := 5
		req := UpdateSenderDomainRequest{Domain: "mail.example.com", DailyCap: senderDomainIntPtr(1221), WarmupDay: &next}
		record := req.AppliedTo(existing, now, "key-1")

		assert.Equal(t, "mail.example.com", record.Domain)
		assert.Equal(t, 1221, record.DailyCap)
		require.NotNil(t, record.WarmupDay)
		assert.Equal(t, 5, *record.WarmupDay)
		assert.Equal(t, &status, record.WarmupStatus)
		assert.Equal(t, &reason, record.LastReason)
		assert.Equal(t, &now, record.BlocklistSince)
		assert.Equal(t, "key-1", record.UpdatedBy)
		assert.False(t, record.UpdatedAt.IsZero())
	})

	t.Run("a domain with no record starts from today's pace", func(t *testing.T) {
		req := UpdateSenderDomainRequest{WarmupStatus: senderDomainStrPtr(SenderWarmupStatusWarming)}
		record := req.AppliedTo(nil, now, "user-1")

		assert.Equal(t, SenderDomainSeedDailyCap, record.DailyCap)
		assert.Equal(t, &status, record.WarmupStatus)
	})

	t.Run("the domain is written lower-cased and trimmed", func(t *testing.T) {
		req := UpdateSenderDomainRequest{Domain: "  Mail.Example.COM "}
		record := req.AppliedTo(nil, now, "user-1")
		assert.Equal(t, "mail.example.com", record.Domain)
	})
}
