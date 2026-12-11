package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recency holds the setting exactly as the brief spells it, the shape the console saves.
func recency() *RecencyPriority {
	return &RecencyPriority{
		Fields:    []string{"custom_datetime_3", "custom_datetime_4", "custom_json_2.last_play_at", "custom_json_2.last_deposit_at", "custom_json_2.last_transaction_at"},
		TiersDays: []int{180, 730},
	}
}

// recencyContact is a contact whose custom_datetime_3 is set to when, and whose
// custom_json_2 holds the key/value pairs given.
func recencyContact(when time.Time, json map[string]interface{}) *Contact {
	return &Contact{
		Email:           "player@example.com",
		CustomDatetime3: &NullableTime{Time: when, IsNull: false},
		CustomJSON2:     &NullableJSON{Data: json, IsNull: false},
	}
}

func TestRecencyPriority_Validate(t *testing.T) {
	t.Run("the brief's setting validates", func(t *testing.T) {
		assert.NoError(t, recency().Validate())
	})

	t.Run("at least one field is required", func(t *testing.T) {
		err := RecencyPriority{Fields: []string{}, TiersDays: []int{180}}.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "field")
	})

	t.Run("ten fields validate and eleven are refused", func(t *testing.T) {
		// Pinned literals, not the constant: a boundary derived from the value it
		// protects would move with it and fail nothing.
		fieldList := func(count int) []string {
			names := []string{
				"custom_datetime_1", "custom_datetime_2", "custom_datetime_3", "custom_datetime_4", "custom_datetime_5",
				"custom_datetime_6", "custom_datetime_7", "custom_datetime_8", "custom_datetime_9", "custom_datetime_10",
				"custom_datetime_11",
			}
			return names[:count]
		}
		require.Len(t, fieldList(10), 10)
		require.Len(t, fieldList(11), 11)
		assert.NoError(t, RecencyPriority{Fields: fieldList(10), TiersDays: []int{180}}.Validate())

		err := RecencyPriority{Fields: fieldList(11), TiersDays: []int{180}}.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "at most 10 fields, got 11")
	})

	for _, field := range []string{
		"email",               // not a custom field
		"custom_string_1",     // a custom field, but no timestamp
		"custom_number_1",     // a custom field, but no timestamp
		"custom_datetime_0",   // slots run from 1
		"custom_datetime_16",  // there are fifteen datetime slots
		"custom_datetime_3.x", // a datetime column has no key
		"custom_json_6.x",     // there are five JSON slots
		"custom_json_2.",      // an empty key
		"custom_json_2.a.b",   // only a top-level key
		"custom_json_2",       // the JSON field itself is not a timestamp
		"Custom_Datetime_3",   // the column names are lowercase
	} {
		t.Run("rejects the field "+field, func(t *testing.T) {
			err := RecencyPriority{Fields: []string{field}, TiersDays: []int{180}}.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), field)
		})
	}

	t.Run("every datetime column and JSON key it allows validates", func(t *testing.T) {
		r := RecencyPriority{Fields: []string{"custom_datetime_1", "custom_datetime_15", "custom_json_1.x", "custom_json_5.y"}, TiersDays: []int{1}}
		assert.NoError(t, r.Validate())
	})

	t.Run("at least one tier is required", func(t *testing.T) {
		err := RecencyPriority{Fields: []string{"custom_datetime_3"}, TiersDays: []int{}}.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "tier")
	})

	t.Run("three tiers validate and four are refused", func(t *testing.T) {
		assert.NoError(t, RecencyPriority{Fields: []string{"custom_datetime_3"}, TiersDays: []int{30, 180, 730}}.Validate())

		err := RecencyPriority{Fields: []string{"custom_datetime_3"}, TiersDays: []int{30, 180, 730, 1000}}.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "at most 3 tiers, got 4")
	})

	for _, tiers := range [][]int{
		{0},         // not positive
		{-180, 730}, // not positive
		{730, 180},  // descending
		{180, 180},  // equal is not ascending
	} {
		t.Run("rejects the tiers", func(t *testing.T) {
			err := RecencyPriority{Fields: []string{"custom_datetime_3"}, TiersDays: tiers}.Validate()
			require.Error(t, err, tiers)
		})
	}

	t.Run("a tier of 3650 days validates", func(t *testing.T) {
		assert.NoError(t, RecencyPriority{Fields: []string{"custom_datetime_3"}, TiersDays: []int{3650}}.Validate())
	})

	for _, days := range []int{3651, 1 << 40} {
		t.Run("rejects a tier wider than ten years", func(t *testing.T) {
			err := RecencyPriority{Fields: []string{"custom_datetime_3"}, TiersDays: []int{days}}.Validate()
			require.Error(t, err, days)
			assert.Contains(t, err.Error(), "cannot exceed 3650 days")
		})
	}
}

// The setting is read off the contact as it was stored: a custom datetime column, or
// a top-level key of a custom JSON field holding an RFC 3339 timestamp (or a plain
// date). Anything else on those fields is ignored, and the latest timestamp wins.
func TestRecencyPriority_LatestTimestamp(t *testing.T) {
	day := func(days int) time.Time { return time.Now().UTC().AddDate(0, 0, -days) }

	t.Run("reads a custom datetime column", func(t *testing.T) {
		latest, ok := recency().LatestTimestamp(recencyContact(day(10), nil))
		require.True(t, ok)
		assert.WithinDuration(t, day(10), latest, time.Minute)
	})

	t.Run("reads a JSON key holding an RFC 3339 timestamp", func(t *testing.T) {
		contact := recencyContact(time.Time{}, map[string]interface{}{
			"last_play_at": day(5).Format(time.RFC3339),
		})
		// The datetime column is unset: only the JSON key speaks.
		contact.CustomDatetime3 = nil
		latest, ok := recency().LatestTimestamp(contact)
		require.True(t, ok)
		assert.WithinDuration(t, day(5), latest, time.Minute)
	})

	t.Run("reads a JSON key holding a plain date", func(t *testing.T) {
		contact := &Contact{
			Email:       "player@example.com",
			CustomJSON2: &NullableJSON{Data: map[string]interface{}{"last_deposit_at": day(400).Format("2006-01-02")}, IsNull: false},
		}
		latest, ok := recency().LatestTimestamp(contact)
		require.True(t, ok)
		assert.WithinDuration(t, day(400), latest, 24*time.Hour)
	})

	t.Run("the latest of the fields wins", func(t *testing.T) {
		contact := recencyContact(day(100), map[string]interface{}{
			"last_play_at":        day(200).Format(time.RFC3339), // older than the column
			"last_deposit_at":     day(20).Format(time.RFC3339),  // the latest of all
			"last_transaction_at": day(60).Format("2006-01-02"),
		})
		latest, ok := recency().LatestTimestamp(contact)
		require.True(t, ok)
		assert.WithinDuration(t, day(20), latest, time.Minute)
	})

	t.Run("unset, unparseable and non-string values are ignored", func(t *testing.T) {
		contact := recencyContact(time.Time{}, map[string]interface{}{
			"last_play_at":        "yesterday", // not a timestamp
			"last_deposit_at":     1700000000,  // a number, not a string
			"last_transaction_at": nil,         // a null value
		})
		contact.CustomDatetime3 = &NullableTime{IsNull: true} // set to NULL

		_, ok := recency().LatestTimestamp(contact)
		assert.False(t, ok, "nothing on the contact says when it was last active")
	})

	t.Run("a contact with none of the fields set says nothing", func(t *testing.T) {
		_, ok := recency().LatestTimestamp(&Contact{Email: "player@example.com"})
		assert.False(t, ok)
	})

	t.Run("a JSON field that holds no object is ignored", func(t *testing.T) {
		contact := &Contact{
			Email:       "player@example.com",
			CustomJSON2: &NullableJSON{Data: []interface{}{"2026-01-01"}, IsNull: false},
		}
		_, ok := recency().LatestTimestamp(contact)
		assert.False(t, ok)
	})

	t.Run("a nil contact says nothing", func(t *testing.T) {
		_, ok := recency().LatestTimestamp(nil)
		assert.False(t, ok)
	})
}

// The offset is the band the contact falls in: 0 within the first tier, 1 within the
// second, and one past the last tier when older than them all or with no timestamp.
func TestRecencyPriority_PriorityOffset(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	t.Run("a contact active within the first tier offsets by zero", func(t *testing.T) {
		contact := recencyContact(now.AddDate(0, 0, -10), nil)
		assert.Equal(t, 0, recency().PriorityOffset(contact, now))
	})

	t.Run("a contact within the second tier offsets by one", func(t *testing.T) {
		contact := recencyContact(now.AddDate(0, 0, -400), nil)
		assert.Equal(t, 1, recency().PriorityOffset(contact, now))
	})

	t.Run("a contact exactly at a tier's edge falls within it", func(t *testing.T) {
		contact := recencyContact(now.AddDate(0, 0, -180).Add(time.Second), nil)
		assert.Equal(t, 0, recency().PriorityOffset(contact, now), "a second short of 180 days is within the first tier")
		contact = recencyContact(now.AddDate(0, 0, -180), nil)
		assert.Equal(t, 0, recency().PriorityOffset(contact, now), "exactly 180 days is within the first tier")
		contact = recencyContact(now.AddDate(0, 0, -180).Add(-time.Second), nil)
		assert.Equal(t, 1, recency().PriorityOffset(contact, now), "a second past 180 days is in the second tier")
	})

	t.Run("a plain date is aged by whole calendar days, UTC on both sides", func(t *testing.T) {
		// A tier exactly as wide as the calendar-day distance: "2026-11-21" is exactly
		// 20 days old on 2026-12-11, whatever the hour of the send.
		onDate := func(day string) *Contact {
			return &Contact{
				Email:       "player@example.com",
				CustomJSON2: &NullableJSON{Data: map[string]interface{}{"last_play_at": day}, IsNull: false},
			}
		}
		byDay := &RecencyPriority{Fields: []string{"custom_json_2.last_play_at"}, TiersDays: []int{20}}

		assert.Equal(t, 0, byDay.PriorityOffset(onDate("2026-11-21"), now),
			"a date exactly at the tier's edge falls within it")
		assert.Equal(t, 1, byDay.PriorityOffset(onDate("2026-11-20"), now),
			"a calendar day past the edge is in the next band")
		// The edge falls on the date, not at its midnight: the same send compares the
		// date-only value by calendar day while a timestamp of the same stored moment is
		// aged to it.
		olderMoment := recencyContact(now.AddDate(0, 0, -20).Add(-12*time.Hour), nil)
		assert.Equal(t, 1, byDay.PriorityOffset(olderMoment, now),
			"a timestamp 20.5 days old is past the tier, as before")
	})

	t.Run("a date-only value that wins the latest-timestamp race is still aged by calendar day", func(t *testing.T) {
		// The JSON date is newer than the datetime column, so the calendar-day reading
		// is the one the offset takes, not the column's moment — exactly 180 calendar
		// days old, at the first tier's edge.
		contact := recencyContact(now.AddDate(0, 0, -400), map[string]interface{}{
			"last_play_at": now.AddDate(0, 0, -180).Format("2006-01-02"),
		})
		assert.Equal(t, 0, recency().PriorityOffset(contact, now))
	})

	t.Run("an older contact offsets past the last tier", func(t *testing.T) {
		contact := recencyContact(now.AddDate(-5, 0, 0), nil)
		assert.Equal(t, 2, recency().PriorityOffset(contact, now))
	})

	t.Run("a contact with no timestamp offsets past the last tier", func(t *testing.T) {
		assert.Equal(t, 2, recency().PriorityOffset(&Contact{Email: "player@example.com"}, now))
	})

	t.Run("a nil contact offsets past the last tier", func(t *testing.T) {
		assert.Equal(t, 2, recency().PriorityOffset(nil, now))
	})
}

// QueuePriority is the seam the email node enqueues through: with a recency setting it
// spreads the step's emails across the band of its priority (high 1..4, normal 5..8 at
// the three tiers allowed), without one it stands exactly where it always did.
func TestEmailNodeConfig_QueuePriorityWithRecency(t *testing.T) {
	now := time.Now().UTC()
	active := recencyContact(now.AddDate(0, 0, -10), nil)   // within 180 days
	dormant := recencyContact(now.AddDate(0, 0, -400), nil) // within 730 days
	archive := &Contact{Email: "old@example.com"}           // no timestamp

	t.Run("a normal step queues its bands 5, 6 and 7", func(t *testing.T) {
		config := EmailNodeConfig{TemplateID: "tmpl123", RecencyPriority: recency()}
		assert.Equal(t, 5, config.QueuePriority(active))
		assert.Equal(t, 6, config.QueuePriority(dormant))
		assert.Equal(t, 7, config.QueuePriority(archive))
	})

	t.Run("a high step queues its bands 1, 2 and 3", func(t *testing.T) {
		config := EmailNodeConfig{TemplateID: "tmpl123", Priority: "high", RecencyPriority: recency()}
		assert.Equal(t, 1, config.QueuePriority(active))
		assert.Equal(t, 2, config.QueuePriority(dormant))
		assert.Equal(t, 3, config.QueuePriority(archive))
	})

	t.Run("without the setting the priority is exactly what it always was", func(t *testing.T) {
		assert.Equal(t, EmailQueuePriorityHigh, EmailNodeConfig{Priority: "high"}.QueuePriority(active))
		assert.Equal(t, EmailQueuePriorityMarketing, EmailNodeConfig{Priority: "normal"}.QueuePriority(active))
		assert.Equal(t, EmailQueuePriorityMarketing, EmailNodeConfig{}.QueuePriority(nil))
	})

	t.Run("the worst high band stands before the best normal one, for every tier count", func(t *testing.T) {
		for tiers := 1; tiers <= 3; tiers++ {
			days := make([]int, tiers)
			for i := range days {
				days[i] = 30 * (i + 1)
			}
			r := &RecencyPriority{Fields: []string{"custom_datetime_3"}, TiersDays: days}
			worstHigh := EmailNodeConfig{Priority: "high", RecencyPriority: r}.QueuePriority(nil)
			bestNormal := EmailNodeConfig{RecencyPriority: r}.QueuePriority(active)
			assert.Less(t, worstHigh, bestNormal,
				"with %d tiers the worst high priority %d must stand before the best normal one %d", tiers, worstHigh, bestNormal)
		}
	})
}

// The setting rides in the node's config bag as the console writes it, and a stored
// setting that cannot be read is refused when the flow is saved rather than at every
// contact that reaches the step.
func TestRecencyPriority_ConfigBag(t *testing.T) {
	t.Run("unmarshals from the node config's JSON", func(t *testing.T) {
		var config EmailNodeConfig
		require.NoError(t, json.Unmarshal([]byte(`{
			"template_id": "tmpl123",
			"recency_priority": {"fields": ["custom_datetime_3"], "tiers_days": [180, 730]}
		}`), &config))
		require.NotNil(t, config.RecencyPriority)
		assert.Equal(t, []string{"custom_datetime_3"}, config.RecencyPriority.Fields)
		assert.Equal(t, []int{180, 730}, config.RecencyPriority.TiersDays)
	})

	t.Run("an absent key reads as no setting", func(t *testing.T) {
		var config EmailNodeConfig
		require.NoError(t, json.Unmarshal([]byte(`{"template_id": "tmpl123"}`), &config))
		assert.Nil(t, config.RecencyPriority)
	})

	t.Run("a null key reads as no setting", func(t *testing.T) {
		var config EmailNodeConfig
		require.NoError(t, json.Unmarshal([]byte(`{"template_id": "tmpl123", "recency_priority": null}`), &config))
		assert.Nil(t, config.RecencyPriority)
	})

	t.Run("Validate refuses an invalid setting", func(t *testing.T) {
		config := EmailNodeConfig{TemplateID: "tmpl123", RecencyPriority: &RecencyPriority{
			Fields: []string{"not_a_field"}, TiersDays: []int{180},
		}}
		err := config.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "recency_priority")
	})

	t.Run("the node's save-time check refuses an invalid setting", func(t *testing.T) {
		node := &AutomationNode{
			ID:           "email1",
			AutomationID: "auto1",
			Type:         NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id":      "tmpl123",
				"recency_priority": map[string]interface{}{"fields": []interface{}{"custom_datetime_3"}, "tiers_days": []interface{}{730, 180}},
			},
		}
		err := node.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "recency_priority")
	})

	t.Run("the node's save-time check accepts the brief's setting", func(t *testing.T) {
		node := &AutomationNode{
			ID:           "email1",
			AutomationID: "auto1",
			Type:         NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id": "tmpl123",
				"recency_priority": map[string]interface{}{
					"fields":     []interface{}{"custom_datetime_3", "custom_json_2.last_play_at"},
					"tiers_days": []interface{}{180, 730},
				},
			},
		}
		assert.NoError(t, node.Validate())
	})

	t.Run("the node's save-time check refuses a setting of the wrong type", func(t *testing.T) {
		node := &AutomationNode{
			ID:           "email1",
			AutomationID: "auto1",
			Type:         NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id":      "tmpl123",
				"recency_priority": 180,
			},
		}
		err := node.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "recency_priority")
	})
}

// A draft saves a recency setting with no field picked yet; an automation going live must
// not run one, for the executor would fail every email on it. The activation check is the
// gate: it runs the setting's full validation, which the save-time check deliberately
// softens for a node still being set up.
func TestRecencyPriority_Activation(t *testing.T) {
	nodeWithFields := func(fields []interface{}) *AutomationNode {
		return &AutomationNode{
			ID:           "email1",
			AutomationID: "auto1",
			Type:         NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id":      "tmpl123",
				"recency_priority": map[string]interface{}{"fields": fields, "tiers_days": []interface{}{180, 730}},
			},
		}
	}
	automationWith := func(node *AutomationNode) *Automation {
		return &Automation{
			ID:          "auto1",
			WorkspaceID: "ws1",
			Name:        "Welcome",
			Status:      AutomationStatusDraft,
			ListID:      "list1",
			Trigger:     &TimelineTriggerConfig{EventKind: "email.opened", Frequency: TriggerFrequencyOnce},
			RootNodeID:  node.ID,
			Nodes:       []*AutomationNode{node},
		}
	}

	t.Run("a setting with no field saves as a draft", func(t *testing.T) {
		node := nodeWithFields([]interface{}{})
		assert.NoError(t, node.Validate())
		assert.NoError(t, automationWith(node).Validate())
	})

	t.Run("but is refused when the automation goes live", func(t *testing.T) {
		automation := automationWith(nodeWithFields([]interface{}{}))
		err := automation.ValidateForActivation()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "email1", "the message names the node")
		assert.Contains(t, err.Error(), "recency_priority: at least one field is required")
	})

	// The tiers a draft already spells are checked whether or not a field is picked yet:
	// they are the half of the setting that can be wrong while the other half is empty.
	tiersNode := func(fields []interface{}, tiers []interface{}) *AutomationNode {
		return &AutomationNode{
			ID:           "email1",
			AutomationID: "auto1",
			Type:         NodeTypeEmail,
			Config: map[string]interface{}{
				"template_id":      "tmpl123",
				"recency_priority": map[string]interface{}{"fields": fields, "tiers_days": tiers},
			},
		}
	}

	for name, tc := range map[string]struct {
		tiers   []interface{}
		message string
	}{
		"more than three tiers":   {[]interface{}{30, 180, 730, 1000}, "at most 3 tiers, got 4"},
		"descending tiers":        {[]interface{}{730, 180}, "must be ascending"},
		"equal tiers":             {[]interface{}{180, 180}, "must be ascending"},
		"a tier of zero":          {[]interface{}{0}, "must be positive"},
		"a negative tier":         {[]interface{}{-5, 180}, "must be positive"},
		"a tier of 3651 days":     {[]interface{}{3651}, "cannot exceed 3650 days"},
		"a tier far past the cap": {[]interface{}{1099511627776}, "cannot exceed 3650 days"},
		"a tier that falls back":  {[]interface{}{180, 100}, "must be ascending"},
	} {
		t.Run("a draft with no field is refused for "+name, func(t *testing.T) {
			node := tiersNode([]interface{}{}, tc.tiers)
			err := node.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.message)
			// Activation refuses them too, on the same grounds.
			err = automationWith(node).ValidateForActivation()
			require.Error(t, err)
		})
	}

	t.Run("a draft with no field and valid tiers still saves", func(t *testing.T) {
		assert.NoError(t, tiersNode([]interface{}{}, []interface{}{180, 730}).Validate())
		assert.NoError(t, tiersNode([]interface{}{}, []interface{}{30, 180, 730}).Validate())
		assert.NoError(t, tiersNode([]interface{}{}, []interface{}{3650}).Validate())
	})

	t.Run("a draft with neither field nor tier still saves, and activation refuses it", func(t *testing.T) {
		node := tiersNode([]interface{}{}, []interface{}{})
		assert.NoError(t, node.Validate())
		err := automationWith(node).ValidateForActivation()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "at least one field is required")
	})

	t.Run("a complete setting passes both", func(t *testing.T) {
		node := nodeWithFields([]interface{}{"custom_datetime_3"})
		assert.NoError(t, node.Validate())
		assert.NoError(t, automationWith(node).ValidateForActivation())
	})

	t.Run("a step without the setting is not asked for one at activation", func(t *testing.T) {
		node := &AutomationNode{
			ID:           "email1",
			AutomationID: "auto1",
			Type:         NodeTypeEmail,
			Config:       map[string]interface{}{"template_id": "tmpl123"},
		}
		assert.NoError(t, automationWith(node).ValidateForActivation())
	})
}
