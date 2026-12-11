package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func twoSenderPool(mode SenderPoolMode) *SenderPool {
	return &SenderPool{Mode: mode, Senders: []SenderPoolEntry{{SenderID: "sender-a", Weight: 40}, {SenderID: "sender-b", Weight: 60}}}
}

func TestSenderPool_Validate(t *testing.T) {
	many := func(n int, weightOf func(i int) int) []SenderPoolEntry {
		entries := make([]SenderPoolEntry, n)
		for i := range entries {
			entries[i] = SenderPoolEntry{SenderID: fmt.Sprintf("sender-%d", i), Weight: weightOf(i)}
		}
		return entries
	}

	tests := []struct {
		name    string
		pool    SenderPool
		wantErr string
	}{
		{name: "two senders adding up to a hundred", pool: *twoSenderPool(SenderPoolModeSequential)},
		{name: "random mode", pool: *twoSenderPool(SenderPoolModeRandom)},
		{name: "sticky mode", pool: *twoSenderPool(SenderPoolModeSticky)},
		{name: "fifty senders at two percent each", pool: SenderPool{Mode: SenderPoolModeSticky, Senders: many(50, func(int) int { return 2 })}},
		{name: "one sender at ninety-nine and one at one", pool: SenderPool{Mode: SenderPoolModeRandom, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 99}, {SenderID: "b", Weight: 1}}}},
		{name: "no mode", pool: SenderPool{Senders: twoSenderPool("").Senders}, wantErr: "mode must be"},
		{name: "unknown mode", pool: *twoSenderPool("round_robin"), wantErr: "mode must be"},
		{name: "mode is case sensitive", pool: *twoSenderPool("Sticky"), wantErr: "mode must be"},
		{name: "no senders", pool: SenderPool{Mode: SenderPoolModeSequential}, wantErr: "between 2 and 50 senders, got 0"},
		{name: "one sender", pool: SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 100}}}, wantErr: "between 2 and 50 senders, got 1"},
		{name: "fifty-one senders", pool: SenderPool{Mode: SenderPoolModeSequential, Senders: many(51, func(i int) int {
			if i == 0 {
				return 50
			}
			return 1
		})}, wantErr: "between 2 and 50 senders, got 51"},
		{name: "weights add up to less than a hundred", pool: SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 40}, {SenderID: "b", Weight: 50}}}, wantErr: "add up to 100, they add up to 90"},
		{name: "weights add up to more than a hundred", pool: SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 60}, {SenderID: "b", Weight: 50}}}, wantErr: "add up to 100, they add up to 110"},
		{name: "a zero weight", pool: SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 0}, {SenderID: "b", Weight: 100}}}, wantErr: "sender a must be a whole percent from 1 to 100, got 0"},
		{name: "a negative weight", pool: SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: -10}, {SenderID: "b", Weight: 110}}}, wantErr: "sender a must be a whole percent"},
		{name: "a weight over a hundred", pool: SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 101}, {SenderID: "b", Weight: -1}}}, wantErr: "sender a must be a whole percent from 1 to 100, got 101"},
		{name: "the same sender twice", pool: SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50}, {SenderID: "a", Weight: 50}}}, wantErr: "sender a is listed twice"},
		{name: "an empty sender id", pool: SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "", Weight: 50}, {SenderID: "b", Weight: 50}}}, wantErr: "sender 1 has no sender_id"},
		{name: "a blank sender id", pool: SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50}, {SenderID: "  ", Weight: 50}}}, wantErr: "sender 2 has no sender_id"},
		{name: "only_groups", pool: SenderPool{Mode: SenderPoolModeRandom, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50, OnlyGroups: []DestinationGroup{DestinationGroupGmail, DestinationGroupMicrosoft}}, {SenderID: "b", Weight: 50, OnlyGroups: []DestinationGroup{DestinationGroupOther}}}}},
		{name: "except_groups", pool: SenderPool{Mode: SenderPoolModeRandom, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50, ExceptGroups: []DestinationGroup{DestinationGroupMicrosoft}}, {SenderID: "b", Weight: 50}}}},
		{name: "only_groups names an unknown group", pool: SenderPool{Mode: SenderPoolModeRandom, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50, OnlyGroups: []DestinationGroup{"outlook"}}, {SenderID: "b", Weight: 50}}}, wantErr: `sender a only_groups names an unknown group "outlook": use gmail, microsoft, yahoo, apple, other`},
		{name: "except_groups names an unknown group", pool: SenderPool{Mode: SenderPoolModeRandom, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50, ExceptGroups: []DestinationGroup{"gmail.com"}}, {SenderID: "b", Weight: 50}}}, wantErr: `sender a except_groups names an unknown group "gmail.com"`},
		{name: "both lists on one entry", pool: SenderPool{Mode: SenderPoolModeRandom, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50, OnlyGroups: []DestinationGroup{DestinationGroupMicrosoft}, ExceptGroups: []DestinationGroup{DestinationGroupGmail}}, {SenderID: "b", Weight: 50}}}, wantErr: "sender a has both only_groups and except_groups"},
		{name: "only_groups lists a group twice", pool: SenderPool{Mode: SenderPoolModeRandom, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50, OnlyGroups: []DestinationGroup{DestinationGroupMicrosoft, DestinationGroupMicrosoft}}, {SenderID: "b", Weight: 50}}}, wantErr: "sender a only_groups lists microsoft twice"},
		{name: "except_groups lists a group twice", pool: SenderPool{Mode: SenderPoolModeRandom, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50, ExceptGroups: []DestinationGroup{DestinationGroupGmail, DestinationGroupGmail}}, {SenderID: "b", Weight: 50}}}, wantErr: "sender a except_groups lists gmail twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.pool.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.True(t, strings.HasPrefix(err.Error(), "sender_pool: "), "the message names the field: %s", err)
		})
	}
}

func TestSenderPool_JSONContract(t *testing.T) {
	const wire = `{"mode":"sticky","senders":[{"sender_id":"0b1e8c34-5a2f-4d7e-9c61-3f8a2d4e6b70","weight":40},{"sender_id":"1c2f9d45-6b30-4e8f-8d72-4a9b3e5f7c81","weight":60}]}`

	t.Run("a variation carries the pool as the contract spells it", func(t *testing.T) {
		var variation BroadcastVariation
		require.NoError(t, json.Unmarshal([]byte(`{"variation_name":"A","template_id":"tpl","sender_pool":`+wire+`}`), &variation))
		require.NotNil(t, variation.SenderPool)
		assert.Equal(t, SenderPoolModeSticky, variation.SenderPool.Mode)
		assert.Equal(t, []SenderPoolEntry{
			{SenderID: "0b1e8c34-5a2f-4d7e-9c61-3f8a2d4e6b70", Weight: 40},
			{SenderID: "1c2f9d45-6b30-4e8f-8d72-4a9b3e5f7c81", Weight: 60},
		}, variation.SenderPool.Senders)

		out, err := json.Marshal(variation)
		require.NoError(t, err)
		assert.Contains(t, string(out), `"sender_pool":`+wire)
	})

	t.Run("a variation without a pool does not grow a sender_pool key", func(t *testing.T) {
		out, err := json.Marshal(BroadcastVariation{VariationName: "A", TemplateID: "tpl", SenderID: "sender-a"})
		require.NoError(t, err)
		assert.NotContains(t, string(out), "sender_pool")
		assert.JSONEq(t, `{"variation_name":"A","template_id":"tpl","sender_id":"sender-a"}`, string(out))
	})

	t.Run("the pool survives the trip through the stored test settings", func(t *testing.T) {
		settings := BroadcastTestSettings{Variations: []BroadcastVariation{
			{VariationName: "A", TemplateID: "tpl-a", SenderPool: twoSenderPool(SenderPoolModeSticky)},
			{VariationName: "B", TemplateID: "tpl-b", SenderID: "sender-a"},
		}}
		stored, err := settings.Value()
		require.NoError(t, err)

		var loaded BroadcastTestSettings
		require.NoError(t, loaded.Scan(stored))
		assert.Equal(t, twoSenderPool(SenderPoolModeSticky), loaded.Variations[0].SenderPool)
		assert.Nil(t, loaded.Variations[1].SenderPool)
		assert.Equal(t, "sender-a", loaded.Variations[1].SenderID)
	})

	t.Run("an email node config carries the pool next to sender_id", func(t *testing.T) {
		var config EmailNodeConfig
		require.NoError(t, json.Unmarshal([]byte(`{"template_id":"tpl","sender_id":"sender-a","sender_pool":`+wire+`}`), &config))
		require.NotNil(t, config.SenderPool)
		require.NotNil(t, config.SenderID)
		assert.Equal(t, "sender-a", *config.SenderID)
		assert.Len(t, config.SenderPool.Senders, 2)

		out, err := json.Marshal(EmailNodeConfig{TemplateID: "tpl"})
		require.NoError(t, err)
		assert.NotContains(t, string(out), "sender_pool")
	})

	t.Run("a weight that is not a whole number is refused when the config is read", func(t *testing.T) {
		var pool SenderPool
		assert.Error(t, json.Unmarshal([]byte(`{"mode":"random","senders":[{"sender_id":"a","weight":40.5},{"sender_id":"b","weight":59.5}]}`), &pool))
	})

	t.Run("an entry carries its group lists as the contract spells them", func(t *testing.T) {
		var config EmailNodeConfig
		require.NoError(t, json.Unmarshal([]byte(`{"template_id":"tpl","sender_pool":{"mode":"random","senders":[`+
			`{"sender_id":"a","weight":50,"only_groups":["microsoft"]},`+
			`{"sender_id":"b","weight":50,"except_groups":["gmail","microsoft"]}]}}`), &config))
		require.NotNil(t, config.SenderPool)
		assert.Equal(t, []SenderPoolEntry{
			{SenderID: "a", Weight: 50, OnlyGroups: []DestinationGroup{DestinationGroupMicrosoft}},
			{SenderID: "b", Weight: 50, ExceptGroups: []DestinationGroup{DestinationGroupGmail, DestinationGroupMicrosoft}},
		}, config.SenderPool.Senders)

		out, err := json.Marshal(SenderPoolEntry{SenderID: "a", Weight: 50, OnlyGroups: []DestinationGroup{DestinationGroupMicrosoft}})
		require.NoError(t, err)
		assert.JSONEq(t, `{"sender_id":"a","weight":50,"only_groups":["microsoft"]}`, string(out))
		assert.NotContains(t, func() string {
			out, _ := json.Marshal(SenderPoolEntry{SenderID: "b", Weight: 50})
			return string(out)
		}(), "groups", "an entry without lists does not grow the keys")
	})

	t.Run("the pool of the variation that sends a template is found by its template", func(t *testing.T) {
		pool := twoSenderPool(SenderPoolModeRandom)
		broadcast := &Broadcast{TestSettings: BroadcastTestSettings{Variations: []BroadcastVariation{
			{TemplateID: "tpl-a"},
			{TemplateID: "tpl-b", SenderPool: pool},
		}}}
		assert.Nil(t, broadcast.SenderPoolForTemplate("tpl-a"))
		assert.Same(t, pool, broadcast.SenderPoolForTemplate("tpl-b"))
		assert.Nil(t, broadcast.SenderPoolForTemplate("tpl-unknown"))
		assert.Nil(t, (*Broadcast)(nil).SenderPoolForTemplate("tpl-b"))
	})
}

func TestSenderPoolEntry_ServesGroup(t *testing.T) {
	unlimited := SenderPoolEntry{SenderID: "a", Weight: 50}
	microsoftOnly := SenderPoolEntry{SenderID: "b", Weight: 50, OnlyGroups: []DestinationGroup{DestinationGroupMicrosoft, DestinationGroupYahoo}}
	notMicrosoft := SenderPoolEntry{SenderID: "c", Weight: 50, ExceptGroups: []DestinationGroup{DestinationGroupMicrosoft}}
	for _, group := range DestinationGroups {
		assert.True(t, unlimited.ServesGroup(group), "an entry without lists serves %s", group)
		assert.Equal(t, group == DestinationGroupMicrosoft || group == DestinationGroupYahoo, microsoftOnly.ServesGroup(group), "an only_groups entry and %s", group)
		assert.Equal(t, group != DestinationGroupMicrosoft, notMicrosoft.ServesGroup(group), "an except_groups entry and %s", group)
	}
}

func TestValidateVariationPools(t *testing.T) {
	good := twoSenderPool(SenderPoolModeSequential)
	bad := &SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 10}, {SenderID: "b", Weight: 10}}}

	require.NoError(t, validateVariationPools(nil))
	require.NoError(t, validateVariationPools([]BroadcastVariation{{TemplateID: "a"}, {TemplateID: "b", SenderPool: good}}))

	err := validateVariationPools([]BroadcastVariation{{TemplateID: "a", SenderPool: good}, {TemplateID: "b", SenderPool: bad}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "variation 2: sender_pool: the weights must add up to 100")
	var validationErr ValidationError
	assert.ErrorAs(t, err, &validationErr, "a bad pool is a 400, not a 500")
}

func TestSenderPool_ReplacesTheSenderOverrideWhenSaved(t *testing.T) {
	t.Run("a created broadcast keeps the pool and drops the override behind it", func(t *testing.T) {
		request := &CreateBroadcastRequest{
			WorkspaceID: "ws-1",
			Name:        "Pool",
			Audience:    AudienceSettings{List: "list-1"},
			TestSettings: BroadcastTestSettings{Variations: []BroadcastVariation{
				{TemplateID: "tpl-a", SenderID: "sender-a", SenderPool: twoSenderPool(SenderPoolModeRandom)},
				{TemplateID: "tpl-b", SenderID: "sender-b"},
			}},
		}
		broadcast, err := request.Validate()
		require.NoError(t, err)
		assert.Equal(t, "", broadcast.TestSettings.Variations[0].SenderID, "the pool replaces the override")
		assert.Equal(t, twoSenderPool(SenderPoolModeRandom), broadcast.TestSettings.Variations[0].SenderPool)
		assert.Equal(t, "sender-b", broadcast.TestSettings.Variations[1].SenderID, "a variation without a pool keeps its sender")
	})

	t.Run("an updated broadcast keeps the pool and drops the override behind it", func(t *testing.T) {
		var request UpdateBroadcastRequest
		require.NoError(t, json.Unmarshal([]byte(`{
			"workspace_id": "ws-1", "id": "b1", "name": "Pool",
			"audience": {"list": "list-1"},
			"schedule": {"is_scheduled": false},
			"test_settings": {"variations": [{"template_id": "tpl-a", "sender_id": "sender-a", "sender_pool": `+
			`{"mode": "sticky", "senders": [{"sender_id": "sender-a", "weight": 40}, {"sender_id": "sender-b", "weight": 60}]}}]}
		}`), &request))
		existing := &Broadcast{ID: "b1", WorkspaceID: "ws-1", Name: "Old", Status: BroadcastStatusDraft, Audience: AudienceSettings{List: "list-1"}}

		updated, err := request.Validate(existing)
		require.NoError(t, err)
		require.Len(t, updated.TestSettings.Variations, 1)
		assert.Equal(t, "", updated.TestSettings.Variations[0].SenderID)
		assert.Equal(t, twoSenderPool(SenderPoolModeSticky), updated.TestSettings.Variations[0].SenderPool)
	})

	t.Run("validateVariationPools clears the override only of the variations that have a pool", func(t *testing.T) {
		variations := []BroadcastVariation{
			{TemplateID: "a", SenderID: "x", SenderPool: twoSenderPool(SenderPoolModeSequential)},
			{TemplateID: "b", SenderID: "y"},
		}
		require.NoError(t, validateVariationPools(variations))
		assert.Equal(t, "", variations[0].SenderID)
		assert.Equal(t, "y", variations[1].SenderID)
	})
}

// A broadcast's sending does not classify its recipients, so a variation's pool must not carry the
// destination-group lists a flow's email step honours: refused, as a 400, on create and on update.
func TestBroadcastVariationPools_RefuseDestinationGroups(t *testing.T) {
	limited := func(only, except []DestinationGroup) *SenderPool {
		return &SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{
			{SenderID: "sender-a", Weight: 50, OnlyGroups: only, ExceptGroups: except},
			{SenderID: "sender-b", Weight: 50},
		}}
	}
	microsoft := []DestinationGroup{DestinationGroupMicrosoft}
	const refusal = "variation 2: sender_pool: sender sender-a has only_groups or except_groups; destination groups apply to flow email steps only"

	t.Run("validateVariationPools refuses an entry with either list", func(t *testing.T) {
		for name, pool := range map[string]*SenderPool{
			"only_groups":   limited(microsoft, nil),
			"except_groups": limited(nil, microsoft),
		} {
			err := validateVariationPools([]BroadcastVariation{{TemplateID: "a"}, {TemplateID: "b", SenderPool: pool}})
			require.Error(t, err, name)
			assert.Contains(t, err.Error(), refusal, name)
			var validationErr ValidationError
			assert.ErrorAs(t, err, &validationErr, "%s: a 400, not a 500", name)
		}
	})

	t.Run("an entry with an empty list, or none, is as valid as before", func(t *testing.T) {
		pool := limited([]DestinationGroup{}, nil)
		require.NoError(t, validateVariationPools([]BroadcastVariation{{TemplateID: "a", SenderPool: pool}}))
		require.NoError(t, validateVariationPools([]BroadcastVariation{{TemplateID: "a", SenderPool: twoSenderPool(SenderPoolModeRandom)}}))
	})

	t.Run("a created broadcast with the lists is refused, one without them is unchanged", func(t *testing.T) {
		create := func(pool *SenderPool) (*Broadcast, error) {
			request := &CreateBroadcastRequest{
				WorkspaceID: "ws-1",
				Name:        "Pool",
				Audience:    AudienceSettings{List: "list-1"},
				TestSettings: BroadcastTestSettings{Variations: []BroadcastVariation{
					{TemplateID: "tpl-a"},
					{TemplateID: "tpl-b", SenderPool: pool},
				}},
			}
			return request.Validate()
		}
		_, err := create(limited(microsoft, nil))
		require.Error(t, err)
		assert.Contains(t, err.Error(), refusal)

		broadcast, err := create(twoSenderPool(SenderPoolModeRandom))
		require.NoError(t, err)
		assert.Equal(t, twoSenderPool(SenderPoolModeRandom), broadcast.TestSettings.Variations[1].SenderPool)
	})

	t.Run("an updated broadcast with the lists is refused, one without them is unchanged", func(t *testing.T) {
		update := func(entry string) (*Broadcast, error) {
			var request UpdateBroadcastRequest
			require.NoError(t, json.Unmarshal([]byte(`{
				"workspace_id": "ws-1", "id": "b1", "name": "Pool",
				"audience": {"list": "list-1"},
				"schedule": {"is_scheduled": false},
				"test_settings": {"variations": [{"template_id": "tpl-a"}, {"template_id": "tpl-b", "sender_pool": `+
				`{"mode": "sticky", "senders": [{"sender_id": "sender-a", "weight": 40`+entry+`}, {"sender_id": "sender-b", "weight": 60}]}}]}
			}`), &request))
			existing := &Broadcast{ID: "b1", WorkspaceID: "ws-1", Name: "Old", Status: BroadcastStatusDraft, Audience: AudienceSettings{List: "list-1"}}
			return request.Validate(existing)
		}
		for _, entry := range []string{`, "only_groups": ["microsoft"]`, `, "except_groups": ["microsoft"]`} {
			_, err := update(entry)
			require.Error(t, err, entry)
			assert.Contains(t, err.Error(), refusal, entry)
		}

		updated, err := update("")
		require.NoError(t, err)
		assert.Equal(t, twoSenderPool(SenderPoolModeSticky), updated.TestSettings.Variations[1].SenderPool)
	})

	t.Run("the pool of a flow's email step keeps its lists", func(t *testing.T) {
		assert.NoError(t, EmailNodeConfig{TemplateID: "tpl", SenderPool: limited(microsoft, nil)}.Validate())
	})
}

func TestEmailNodeConfig_ValidateChecksTheSenderPool(t *testing.T) {
	assert.NoError(t, EmailNodeConfig{TemplateID: "tpl"}.Validate(), "a step without a pool is as valid as it was")
	assert.NoError(t, EmailNodeConfig{TemplateID: "tpl", SenderPool: twoSenderPool(SenderPoolModeSticky)}.Validate())

	err := EmailNodeConfig{TemplateID: "tpl", SenderPool: &SenderPool{Mode: SenderPoolModeSticky, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 10}, {SenderID: "b", Weight: 10}}}}.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the weights must add up to 100")

	err = EmailNodeConfig{TemplateID: "tpl", SenderPool: &SenderPool{Mode: "shuffle", Senders: twoSenderPool("").Senders}}.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mode must be")

	assert.Error(t, EmailNodeConfig{SenderPool: twoSenderPool(SenderPoolModeSticky)}.Validate(), "a step still needs its template")
}

func TestCreateBroadcastRequest_RefusesAMalformedSenderPool(t *testing.T) {
	request := &CreateBroadcastRequest{
		WorkspaceID: "ws-1",
		Name:        "Pool",
		Audience:    AudienceSettings{List: "list-1"},
		TestSettings: BroadcastTestSettings{Variations: []BroadcastVariation{{
			TemplateID: "tpl-a",
			SenderPool: &SenderPool{Mode: SenderPoolModeRandom, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 30}, {SenderID: "b", Weight: 30}}},
		}}},
	}
	_, err := request.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "variation 1: sender_pool: the weights must add up to 100")

	request.TestSettings.Variations[0].SenderPool = twoSenderPool(SenderPoolModeRandom)
	broadcast, err := request.Validate()
	require.NoError(t, err)
	assert.Equal(t, twoSenderPool(SenderPoolModeRandom), broadcast.TestSettings.Variations[0].SenderPool, "the created broadcast keeps the pool")
}

// The schedule behind the sequential mode: it must tell whose turn it is from a position alone, so
// that a position kept in the database is all a restart needs.
func TestProportionalSchedule(t *testing.T) {
	countsOf := func(schedule []int, upTo int, entries int) []int {
		counts := make([]int, entries)
		for position := 0; position < upTo; position++ {
			counts[PickSequential(schedule, int64(position))]++
		}
		return counts
	}

	t.Run("forty and sixty split exactly within one send at every point of a thousand", func(t *testing.T) {
		weights := []int{40, 60}
		schedule := ProportionalSchedule(weights)
		counts := make([]int, 2)
		for position := 0; position < 1000; position++ {
			counts[PickSequential(schedule, int64(position))]++
			sent := float64(position + 1)
			for i, weight := range weights {
				assert.Less(t, math.Abs(float64(counts[i])-sent*float64(weight)/100), 1.0, "after %d sends entry %d has had %d", position+1, i, counts[i])
			}
		}
		assert.Equal(t, []int{400, 600}, counts)
	})

	t.Run("thirty-three, thirty-three and thirty-four split exactly within one send at every point of a thousand", func(t *testing.T) {
		weights := []int{33, 33, 34}
		schedule := ProportionalSchedule(weights)
		counts := make([]int, 3)
		for position := 0; position < 1000; position++ {
			counts[PickSequential(schedule, int64(position))]++
			sent := float64(position + 1)
			for i, weight := range weights {
				assert.Less(t, math.Abs(float64(counts[i])-sent*float64(weight)/100), 1.0, "after %d sends entry %d has had %d", position+1, i, counts[i])
			}
		}
		assert.Equal(t, []int{330, 330, 340}, counts)
	})

	t.Run("any pool of up to fifty senders stays within one send of its weights at every point", func(t *testing.T) {
		rng := rand.New(rand.NewSource(7))
		for trial := 0; trial < 300; trial++ {
			entries := 2 + rng.Intn(49)
			weights := make([]int, entries)
			for i := range weights {
				weights[i] = 1
			}
			for left := 100 - entries; left > 0; left-- {
				weights[rng.Intn(entries)]++
			}
			schedule := ProportionalSchedule(weights)
			counts := make([]int, entries)
			for position := 0; position < 1000; position++ {
				counts[PickSequential(schedule, int64(position))]++
				for i, weight := range weights {
					require.Less(t, math.Abs(float64(counts[i])-float64(position+1)*float64(weight)/100), 1.0, "weights %v after %d sends", weights, position+1)
				}
			}
		}
	})

	t.Run("a position carries on from where the turns stopped", func(t *testing.T) {
		schedule := ProportionalSchedule([]int{40, 60})
		var whole, stopped []int
		for position := int64(0); position < 250; position++ {
			whole = append(whole, PickSequential(schedule, position))
		}
		// A restart forgets everything but the position it stored
		restarted := ProportionalSchedule([]int{40, 60})
		for position := int64(0); position < 137; position++ {
			stopped = append(stopped, PickSequential(schedule, position))
		}
		for position := int64(137); position < 250; position++ {
			stopped = append(stopped, PickSequential(restarted, position))
		}
		assert.Equal(t, whole, stopped)
	})

	t.Run("the senders are interleaved, not sent in blocks", func(t *testing.T) {
		schedule := ProportionalSchedule([]int{50, 50})
		assert.Equal(t, []int{0, 1}, schedule)
		longest, run := 0, 0
		schedule = ProportionalSchedule([]int{20, 80})
		for i := range schedule {
			if i > 0 && schedule[i] == schedule[i-1] {
				run++
			} else {
				run = 1
			}
			longest = max(longest, run)
		}
		assert.LessOrEqual(t, longest, 4, "twenty and eighty take turns, one in five for the smaller")
	})

	t.Run("weights with a common divisor give the short schedule of their ratio", func(t *testing.T) {
		assert.Len(t, ProportionalSchedule([]int{50, 50}), 2)
		assert.Equal(t, []int{150, 150}, countsOf(ProportionalSchedule([]int{50, 50}), 300, 2))
	})

	t.Run("no weights or a weight that is not positive give no schedule", func(t *testing.T) {
		assert.Nil(t, ProportionalSchedule(nil))
		assert.Nil(t, ProportionalSchedule([]int{50, 0}))
		assert.Nil(t, ProportionalSchedule([]int{50, -50}))
		assert.Equal(t, -1, PickSequential(nil, 5))
		assert.Equal(t, -1, PickSequential([]int{0, 1}, -1))
	})
}

func TestPickWeightedRandom(t *testing.T) {
	t.Run("a seeded generator splits in proportion to the weights", func(t *testing.T) {
		rng := rand.New(rand.NewSource(42))
		weights := []int{40, 60}
		counts := make([]int, 2)
		const draws = 100000
		for i := 0; i < draws; i++ {
			counts[PickWeightedRandom(weights, rng.Intn)]++
		}
		assert.InDelta(t, 0.40, float64(counts[0])/draws, 0.01)
		assert.InDelta(t, 0.60, float64(counts[1])/draws, 0.01)
	})

	t.Run("three senders in proportion", func(t *testing.T) {
		rng := rand.New(rand.NewSource(99))
		weights := []int{33, 33, 34}
		counts := make([]int, 3)
		const draws = 90000
		for i := 0; i < draws; i++ {
			counts[PickWeightedRandom(weights, rng.Intn)]++
		}
		for i, weight := range weights {
			assert.InDelta(t, float64(weight)/100, float64(counts[i])/draws, 0.01, "entry %d", i)
		}
	})

	t.Run("every draw maps to the entry that owns it", func(t *testing.T) {
		weights := []int{40, 60}
		assert.Equal(t, 0, PickWeightedRandom(weights, func(int) int { return 0 }))
		assert.Equal(t, 0, PickWeightedRandom(weights, func(int) int { return 39 }))
		assert.Equal(t, 1, PickWeightedRandom(weights, func(int) int { return 40 }))
		assert.Equal(t, 1, PickWeightedRandom(weights, func(int) int { return 99 }))
	})

	t.Run("it asks the generator for a number below the sum of the weights", func(t *testing.T) {
		var asked int
		PickWeightedRandom([]int{3, 4}, func(n int) int { asked = n; return 0 })
		assert.Equal(t, 7, asked)
	})

	t.Run("nothing to pick from", func(t *testing.T) {
		assert.Equal(t, -1, PickWeightedRandom(nil, func(int) int { return 0 }))
		assert.Equal(t, -1, PickWeightedRandom([]int{0, 0}, func(int) int { return 0 }))
	})
}

func TestStickyPositions(t *testing.T) {
	t.Run("the same recipient always lands on the same positions, whatever their case or spacing", func(t *testing.T) {
		firstA, secondA := StickyPositions("ws-1", "Player@Example.com", "a,b")
		firstB, secondB := StickyPositions("ws-1", "  player@example.COM ", "a,b")
		assert.Equal(t, firstA, firstB)
		assert.Equal(t, secondA, secondB)
		assert.GreaterOrEqual(t, firstA, 0.0)
		assert.Less(t, firstA, 1.0)
		assert.GreaterOrEqual(t, secondA, 0.0)
		assert.Less(t, secondA, 1.0)
	})

	t.Run("workspace, recipient and pool each move the position", func(t *testing.T) {
		base, _ := StickyPositions("ws-1", "player@example.com", "a,b")
		other, _ := StickyPositions("ws-2", "player@example.com", "a,b")
		recipient, _ := StickyPositions("ws-1", "someone@example.com", "a,b")
		pool, _ := StickyPositions("ws-1", "player@example.com", "a,c")
		assert.NotEqual(t, base, other)
		assert.NotEqual(t, base, recipient)
		assert.NotEqual(t, base, pool)
	})

	t.Run("the positions are spread evenly over [0,1)", func(t *testing.T) {
		const players = 20000
		buckets := make([]int, 10)
		for i := 0; i < players; i++ {
			first, _ := StickyPositions("ws-1", fmt.Sprintf("player%d@example.com", i), "a,b")
			buckets[int(first*10)]++
		}
		for i, count := range buckets {
			assert.InDelta(t, 0.1, float64(count)/players, 0.012, "bucket %d", i)
		}
	})
}

func TestPickSticky(t *testing.T) {
	allLive := func(n int) []bool {
		live := make([]bool, n)
		for i := range live {
			live[i] = true
		}
		return live
	}

	t.Run("a position falls in the stretch of the sender that owns it", func(t *testing.T) {
		weights := []int{40, 60}
		assert.Equal(t, 0, PickSticky(weights, allLive(2), 0.0, 0.5))
		assert.Equal(t, 0, PickSticky(weights, allLive(2), 0.399, 0.5))
		assert.Equal(t, 1, PickSticky(weights, allLive(2), 0.4, 0.5))
		assert.Equal(t, 1, PickSticky(weights, allLive(2), 0.999999, 0.5))
	})

	t.Run("a change of weights moves only the players between the old and the new boundary", func(t *testing.T) {
		before, after := []int{40, 60}, []int{50, 50}
		moved := 0
		const players = 20000
		for i := 0; i < players; i++ {
			first, second := StickyPositions("ws-1", fmt.Sprintf("player%d@example.com", i), "a,b")
			was := PickSticky(before, allLive(2), first, second)
			now := PickSticky(after, allLive(2), first, second)
			if first < 0.4 || first >= 0.5 {
				require.Equal(t, was, now, "a player at %.3f is outside the boundary that moved", first)
			}
			if was != now {
				moved++
				assert.True(t, first >= 0.4 && first < 0.5)
			}
		}
		assert.InDelta(t, 0.10, float64(moved)/players, 0.01, "ten percent of the players move, and no more")
	})

	t.Run("the split of a large audience follows the weights", func(t *testing.T) {
		weights := []int{20, 30, 50}
		counts := make([]int, 3)
		const players = 30000
		for i := 0; i < players; i++ {
			first, second := StickyPositions("ws-1", fmt.Sprintf("player%d@example.com", i), "a,b,c")
			counts[PickSticky(weights, allLive(3), first, second)]++
		}
		for i, weight := range weights {
			assert.InDelta(t, float64(weight)/100, float64(counts[i])/players, 0.01, "entry %d", i)
		}
	})

	t.Run("when a sender is gone only its own players move, in proportion to the others", func(t *testing.T) {
		weights := []int{20, 30, 50}
		live := []bool{true, false, true}
		counts := make([]int, 3)
		const players = 30000
		for i := 0; i < players; i++ {
			first, second := StickyPositions("ws-1", fmt.Sprintf("player%d@example.com", i), "a,b,c")
			was := PickSticky(weights, allLive(3), first, second)
			now := PickSticky(weights, live, first, second)
			require.NotEqual(t, 1, now, "the sender that is gone is never picked")
			if was != 1 {
				require.Equal(t, was, now, "a player of a sender that is still there stays with it")
			}
			counts[now]++
		}
		// 20 and 50 carry on in the ratio 2 to 5
		assert.InDelta(t, 20.0/70, float64(counts[0])/players, 0.01)
		assert.InDelta(t, 50.0/70, float64(counts[2])/players, 0.01)
	})

	t.Run("no live sender picks nothing", func(t *testing.T) {
		assert.Equal(t, -1, PickSticky([]int{40, 60}, []bool{false, false}, 0.1, 0.1))
	})
}

func TestResolvedSenderPool(t *testing.T) {
	usableOnly := func(ids ...string) func(string) bool {
		return func(id string) bool {
			for _, usable := range ids {
				if usable == id {
					return true
				}
			}
			return false
		}
	}
	noPosition := func() (int64, error) { return 0, fmt.Errorf("a position was asked for") }
	noRandom := func(int) int { panic("a random number was asked for") }
	pick := func(t *testing.T, resolved *ResolvedSenderPool, email string, position int64) string {
		t.Helper()
		picked, err := resolved.Choose("ws-1", email, func() (int64, error) { return position, nil }, func(n int) int { return int(position) % n })
		require.NoError(t, err)
		return picked
	}

	t.Run("sequential takes the turns of the live senders and renormalises the weights of the others", func(t *testing.T) {
		pool := &SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 33}, {SenderID: "b", Weight: 33}, {SenderID: "c", Weight: 34}}}

		all := ResolveSenderPool(pool, usableOnly("a", "b", "c"))
		assert.Equal(t, 3, all.LiveCount())
		assert.Empty(t, all.Skipped())
		counts := map[string]int{}
		for position := int64(0); position < 1000; position++ {
			counts[pick(t, all, "x@example.com", position)]++
		}
		assert.Equal(t, map[string]int{"a": 330, "b": 330, "c": 340}, counts)

		// c is gone: a and b share its volume evenly
		partial := ResolveSenderPool(pool, usableOnly("a", "b"))
		assert.Equal(t, []string{"c"}, partial.Skipped())
		counts = map[string]int{}
		for position := int64(0); position < 1000; position++ {
			counts[pick(t, partial, "x@example.com", position)]++
		}
		assert.Equal(t, map[string]int{"a": 500, "b": 500}, counts)
	})

	t.Run("the weights that remain keep their ratio", func(t *testing.T) {
		pool := &SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 20}, {SenderID: "b", Weight: 30}, {SenderID: "c", Weight: 50}}}
		resolved := ResolveSenderPool(pool, usableOnly("a", "c"))
		counts := map[string]int{}
		for position := int64(0); position < 700; position++ {
			counts[pick(t, resolved, "x@example.com", position)]++
		}
		assert.Equal(t, map[string]int{"a": 200, "c": 500}, counts)
	})

	t.Run("one live sender sends everything whatever the mode, without asking for a position or a draw", func(t *testing.T) {
		for _, mode := range []SenderPoolMode{SenderPoolModeSequential, SenderPoolModeRandom, SenderPoolModeSticky} {
			pool := twoSenderPool(mode)
			resolved := ResolveSenderPool(pool, usableOnly("sender-b"))
			picked, err := resolved.Choose("ws-1", "x@example.com", noPosition, noRandom)
			require.NoError(t, err)
			assert.Equal(t, "sender-b", picked, string(mode))
		}
	})

	t.Run("no live sender picks nothing, for the caller to fall back", func(t *testing.T) {
		resolved := ResolveSenderPool(twoSenderPool(SenderPoolModeSequential), usableOnly())
		assert.Equal(t, 0, resolved.LiveCount())
		picked, err := resolved.Choose("ws-1", "x@example.com", noPosition, noRandom)
		require.NoError(t, err)
		assert.Equal(t, "", picked)
	})

	t.Run("a weight that is not positive never takes a turn", func(t *testing.T) {
		pool := &SenderPool{Mode: SenderPoolModeSequential, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 0}, {SenderID: "b", Weight: 50}, {SenderID: "c", Weight: 50}}}
		resolved := ResolveSenderPool(pool, usableOnly("a", "b", "c"))
		assert.Equal(t, []string{"a"}, resolved.Skipped())
		for position := int64(0); position < 20; position++ {
			assert.NotEqual(t, "a", pick(t, resolved, "x@example.com", position))
		}
	})

	t.Run("random asks for a draw and sequential for a position, and each only its own", func(t *testing.T) {
		random := ResolveSenderPool(twoSenderPool(SenderPoolModeRandom), usableOnly("sender-a", "sender-b"))
		_, err := random.Choose("ws-1", "x@example.com", noPosition, func(n int) int { return 0 })
		require.NoError(t, err)

		sequential := ResolveSenderPool(twoSenderPool(SenderPoolModeSequential), usableOnly("sender-a", "sender-b"))
		_, err = sequential.Choose("ws-1", "x@example.com", func() (int64, error) { return 0, nil }, noRandom)
		require.NoError(t, err)
	})

	t.Run("a position that cannot be read is an error, not a guess", func(t *testing.T) {
		sequential := ResolveSenderPool(twoSenderPool(SenderPoolModeSequential), usableOnly("sender-a", "sender-b"))
		_, err := sequential.Choose("ws-1", "x@example.com", noPosition, noRandom)
		require.Error(t, err)
	})

	t.Run("sticky gives a recipient the same sender every time and keeps them when weights change", func(t *testing.T) {
		before := ResolveSenderPool(&SenderPool{Mode: SenderPoolModeSticky, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 40}, {SenderID: "b", Weight: 60}}}, usableOnly("a", "b"))
		after := ResolveSenderPool(&SenderPool{Mode: SenderPoolModeSticky, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50}, {SenderID: "b", Weight: 50}}}, usableOnly("a", "b"))
		kept, moved := 0, 0
		for i := 0; i < 5000; i++ {
			email := fmt.Sprintf("player%d@example.com", i)
			first := pick(t, before, email, 0)
			assert.Equal(t, first, pick(t, before, email, 99), "the same sender whatever the turn")
			assert.Equal(t, first, pick(t, before, strings.ToUpper(email), 1), "the same sender whatever the case")
			if pick(t, after, email, 0) == first {
				kept++
			} else {
				moved++
			}
		}
		assert.InDelta(t, 0.10, float64(moved)/float64(kept+moved), 0.015)
	})

	t.Run("the position of a recipient follows the pool's senders, not the email that uses it", func(t *testing.T) {
		poolA := ResolveSenderPool(&SenderPool{Mode: SenderPoolModeSticky, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50}, {SenderID: "b", Weight: 50}}}, usableOnly("a", "b"))
		poolAgain := ResolveSenderPool(&SenderPool{Mode: SenderPoolModeSticky, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 50}, {SenderID: "b", Weight: 50}}}, usableOnly("a", "b"))
		for i := 0; i < 200; i++ {
			email := fmt.Sprintf("player%d@example.com", i)
			assert.Equal(t, pick(t, poolA, email, 0), pick(t, poolAgain, email, 0))
		}
	})

	t.Run("sticky keeps the players of the senders that remain when one is gone", func(t *testing.T) {
		pool := &SenderPool{Mode: SenderPoolModeSticky, Senders: []SenderPoolEntry{{SenderID: "a", Weight: 20}, {SenderID: "b", Weight: 30}, {SenderID: "c", Weight: 50}}}
		all := ResolveSenderPool(pool, usableOnly("a", "b", "c"))
		partial := ResolveSenderPool(pool, usableOnly("a", "c"))
		for i := 0; i < 5000; i++ {
			email := fmt.Sprintf("player%d@example.com", i)
			was, now := pick(t, all, email, 0), pick(t, partial, email, 0)
			assert.NotEqual(t, "b", now)
			if was != "b" {
				assert.Equal(t, was, now)
			}
		}
	})

	t.Run("an unknown mode is an error", func(t *testing.T) {
		resolved := ResolveSenderPool(twoSenderPool("round_robin"), usableOnly("sender-a", "sender-b"))
		_, err := resolved.Choose("ws-1", "x@example.com", noPosition, noRandom)
		require.Error(t, err)
	})
}

type routerOf struct{ workspace *Workspace }

func (r routerOf) ResolveSenderRoute(provider *EmailProvider, integrationID, overrideSenderID, templateSenderID string) (SenderRoute, error) {
	return r.workspace.ResolveSenderRoute(provider, integrationID, overrideSenderID, templateSenderID)
}

func TestResolveSenderPoolRoutes(t *testing.T) {
	workspace := &Workspace{
		Settings: WorkspaceSettings{MarketingEmailProviderID: "marketing"},
		Integrations: Integrations{
			{ID: "marketing", Type: IntegrationTypeEmail, EmailProvider: EmailProvider{Kind: EmailProviderKindSMTP, Senders: []EmailSender{{ID: "sender-default", Email: "default@example.com", IsDefault: true}}}},
			{ID: "second", Type: IntegrationTypeEmail, EmailProvider: EmailProvider{Kind: EmailProviderKindSMTP, Senders: []EmailSender{{ID: "sender-second", Email: "second@example.com", IsDefault: true}}}},
			{ID: "mailjet", Type: IntegrationTypeEmail, EmailProvider: EmailProvider{Kind: EmailProviderKindMailjet, Senders: []EmailSender{{ID: "sender-mailjet", Email: "mailjet@example.com", IsDefault: true}}}},
		},
	}
	provider, integrationID, err := workspace.GetEmailProviderWithIntegrationID(true)
	require.NoError(t, err)

	pool := &SenderPool{Mode: SenderPoolModeRandom, Senders: []SenderPoolEntry{
		{SenderID: "sender-default", Weight: 25}, {SenderID: "sender-second", Weight: 25}, {SenderID: "sender-mailjet", Weight: 25}, {SenderID: "sender-gone", Weight: 25},
	}}
	resolved := ResolveSenderPoolRoutes(pool, workspace, provider, integrationID)
	assert.Equal(t, 2, resolved.LiveCount(), "the marketing integration's sender and the one another integration owns")
	assert.Equal(t, []string{"sender-mailjet", "sender-gone"}, resolved.Skipped(), "a sender only a transactional-only integration owns, and one nobody owns")

	t.Run("a send that does not start from the marketing integration is not routed", func(t *testing.T) {
		other := ResolveSenderPoolRoutes(pool, workspace, provider, "not-the-marketing-integration")
		assert.Equal(t, 1, other.LiveCount(), "only what the integration it starts from owns")
	})

	t.Run("without a provider nothing is live", func(t *testing.T) {
		assert.Equal(t, 0, ResolveSenderPoolRoutes(pool, workspace, nil, integrationID).LiveCount())
	})
}

func TestSenderPoolScopes(t *testing.T) {
	assert.Equal(t, "broadcast:b1:tpl-a", BroadcastSenderPoolScope("b1", "tpl-a"))
	assert.Equal(t, "automation:auto-1:node-2", AutomationSenderPoolScope("auto-1", "node-2"))
	assert.NotEqual(t, BroadcastSenderPoolScope("b1", "tpl-a"), BroadcastSenderPoolScope("b1", "tpl-b"), "each variation keeps its own turns")
}

func TestAutomationSenderPoolGroupScope(t *testing.T) {
	assert.Equal(t, "automation-group:microsoft:auto-1:node-2", AutomationSenderPoolGroupScope("auto-1", "node-2", DestinationGroupMicrosoft))

	seen := map[string]string{AutomationSenderPoolScope("auto-1", "node-2"): "the step"}
	for _, group := range DestinationGroups {
		scope := AutomationSenderPoolGroupScope("auto-1", "node-2", group)
		other, taken := seen[scope]
		assert.False(t, taken, "%s collides with %s", group, other)
		seen[scope] = string(group)
	}
	assert.Len(t, seen, 1+len(DestinationGroups), "each group, and the step itself, keeps its own turns")

	assert.NotEqual(t,
		AutomationSenderPoolGroupScope("auto-1", "node-2", DestinationGroupGmail),
		AutomationSenderPoolGroupScope("auto-1", "node-3", DestinationGroupGmail), "each step keeps its own turns")
	assert.NotEqual(t,
		AutomationSenderPoolGroupScope("auto-1", "node-2", DestinationGroupGmail),
		AutomationSenderPoolGroupScope("auto-2", "node-2", DestinationGroupGmail), "each automation keeps its own turns")
	assert.NotEqual(t, AutomationSenderPoolScope("auto-1", "node-2:microsoft"), AutomationSenderPoolGroupScope("auto-1", "node-2", DestinationGroupMicrosoft),
		"no step id can make a group's scope meet the step's own")
}
