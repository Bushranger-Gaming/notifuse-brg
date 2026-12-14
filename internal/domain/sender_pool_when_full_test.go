package domain

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// when_full: what a sticky pool does with a recipient whose own sender cannot send now.

// whenFullOf is a when_full that is there, whatever it says.
func whenFullOf(value SenderPoolWhenFull) *SenderPoolWhenFull { return &value }

// stickyPoolWhenFull is the two-sender pool in the given mode with when_full as given (nil: the field is left out).
func stickyPoolWhenFull(mode SenderPoolMode, whenFull *SenderPoolWhenFull) SenderPool {
	pool := twoSenderPool(mode)
	pool.WhenFull = whenFull
	return *pool
}

func TestSenderPool_ValidateWhenFull(t *testing.T) {
	t.Run("move and wait are valid on a sticky pool, and so is a pool that leaves the field out", func(t *testing.T) {
		for name, whenFull := range map[string]*SenderPoolWhenFull{
			"left out": nil, "move": whenFullOf(SenderPoolWhenFullMove), "wait": whenFullOf(SenderPoolWhenFullWait),
		} {
			pool := stickyPoolWhenFull(SenderPoolModeSticky, whenFull)
			assert.NoError(t, pool.Validate(), name)
		}
	})

	t.Run("a pool of another mode that leaves the field out is as valid as ever", func(t *testing.T) {
		for _, mode := range []SenderPoolMode{SenderPoolModeSequential, SenderPoolModeRandom} {
			pool := stickyPoolWhenFull(mode, nil)
			assert.NoError(t, pool.Validate(), string(mode))
		}
	})

	t.Run("any value is refused with another mode, so a sequential or random pool never promises a wait", func(t *testing.T) {
		for _, mode := range []SenderPoolMode{SenderPoolModeSequential, SenderPoolModeRandom} {
			for _, whenFull := range []SenderPoolWhenFull{SenderPoolWhenFullMove, SenderPoolWhenFullWait} {
				pool := stickyPoolWhenFull(mode, whenFullOf(whenFull))
				err := pool.Validate()
				require.Error(t, err, "%s with when_full %q", mode, whenFull)
				assert.Contains(t, err.Error(), "sender_pool: when_full is only for a \"sticky\" pool")
			}
		}
	})

	t.Run("an unknown value is refused, whatever the mode", func(t *testing.T) {
		for _, mode := range []SenderPoolMode{SenderPoolModeSticky, SenderPoolModeSequential} {
			for _, whenFull := range []SenderPoolWhenFull{"stay", "Wait", "wait ", "never"} {
				pool := stickyPoolWhenFull(mode, whenFullOf(whenFull))
				err := pool.Validate()
				require.Error(t, err, "%s with when_full %q", mode, whenFull)
				assert.Contains(t, err.Error(), `sender_pool: when_full must be "move" or "wait"`)
			}
		}
	})

	t.Run("an empty string that is there is read as none, with every mode: a stored one must never fail a journey", func(t *testing.T) {
		for _, mode := range []SenderPoolMode{SenderPoolModeSticky, SenderPoolModeSequential, SenderPoolModeRandom} {
			pool := stickyPoolWhenFull(mode, whenFullOf(""))
			assert.NoError(t, pool.Validate(), string(mode))
			assert.False(t, pool.WaitsWhenFull(), "an empty value is move: %s", mode)
			assert.NoError(t, EmailNodeConfig{TemplateID: "tpl", SenderPool: &pool}.Validate(), string(mode))
		}
	})

	t.Run("a flow's email step refuses it too, with a pool that is not sticky", func(t *testing.T) {
		pool := stickyPoolWhenFull(SenderPoolModeRandom, whenFullOf(SenderPoolWhenFullWait))
		err := EmailNodeConfig{TemplateID: "tpl", SenderPool: &pool}.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "when_full is only for")

		pool.Mode = SenderPoolModeSticky
		assert.NoError(t, EmailNodeConfig{TemplateID: "tpl", SenderPool: &pool}.Validate())
	})
}

func TestSenderPool_WaitsWhenFull(t *testing.T) {
	assert.True(t, (&SenderPool{Mode: SenderPoolModeSticky, WhenFull: whenFullOf(SenderPoolWhenFullWait)}).WaitsWhenFull())
	assert.False(t, (&SenderPool{Mode: SenderPoolModeSticky, WhenFull: whenFullOf(SenderPoolWhenFullMove)}).WaitsWhenFull())
	assert.False(t, (&SenderPool{Mode: SenderPoolModeSticky}).WaitsWhenFull(), "a pool that leaves the field out moves")
	assert.False(t, (&SenderPool{Mode: SenderPoolModeSticky, WhenFull: whenFullOf("")}).WaitsWhenFull())
	assert.False(t, (&SenderPool{Mode: SenderPoolModeSequential, WhenFull: whenFullOf(SenderPoolWhenFullWait)}).WaitsWhenFull(), "only a sticky pool waits")
	var none *SenderPool
	assert.False(t, none.WaitsWhenFull())
}

func TestSenderPool_WhenFullJSONContract(t *testing.T) {
	const senders = `"senders":[{"sender_id":"a","weight":40},{"sender_id":"b","weight":60}]`
	read := func(t *testing.T, mode, whenFull string) *SenderPool {
		t.Helper()
		var config EmailNodeConfig
		require.NoError(t, json.Unmarshal([]byte(`{"template_id":"tpl","sender_pool":{"mode":"`+mode+`",`+whenFull+senders+`}}`), &config))
		require.NotNil(t, config.SenderPool)
		return config.SenderPool
	}

	t.Run("the field is spelled when_full and carried through the step's config", func(t *testing.T) {
		pool := read(t, "sticky", `"when_full":"wait",`)
		require.NotNil(t, pool.WhenFull)
		assert.Equal(t, SenderPoolWhenFullWait, *pool.WhenFull)

		out, err := json.Marshal(EmailNodeConfig{TemplateID: "tpl", SenderPool: pool})
		require.NoError(t, err)
		assert.Contains(t, string(out), `"when_full":"wait"`)
	})

	t.Run("a pool without it does not grow the key, so a stored pool reads back as it was written", func(t *testing.T) {
		out, err := json.Marshal(twoSenderPool(SenderPoolModeSticky))
		require.NoError(t, err)
		assert.NotContains(t, string(out), "when_full")
	})

	t.Run("a null is the same as a field that is left out, with any mode", func(t *testing.T) {
		for _, mode := range []string{"sticky", "sequential", "random"} {
			pool := read(t, mode, `"when_full":null,`)
			assert.Nil(t, pool.WhenFull, mode)
			assert.NoError(t, pool.Validate(), mode)
			assert.False(t, pool.WaitsWhenFull(), mode)

			out, err := json.Marshal(pool)
			require.NoError(t, err)
			assert.NotContains(t, string(out), "when_full", "a null is not written back as a value: %s", mode)
		}
	})

	t.Run("an empty string is read as none too, with any mode", func(t *testing.T) {
		for _, mode := range []string{"sticky", "sequential", "random"} {
			pool := read(t, mode, `"when_full":"",`)
			assert.NoError(t, pool.Validate(), mode)
			assert.False(t, pool.WaitsWhenFull(), mode)
		}
	})
}

func TestValidateVariationPools_WhenFull(t *testing.T) {
	t.Run("a broadcast variation refuses wait, which only a flow's email step can do", func(t *testing.T) {
		pool := stickyPoolWhenFull(SenderPoolModeSticky, whenFullOf(SenderPoolWhenFullWait))
		err := validateVariationPools([]BroadcastVariation{{TemplateID: "a"}, {TemplateID: "b", SenderPool: &pool}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `variation 2: sender_pool: when_full "wait" applies to flow email steps only`)
		var validationErr ValidationError
		assert.ErrorAs(t, err, &validationErr, "a 400, not a 500")
	})

	t.Run("move, which is what a broadcast does anyway, and no value are valid as before", func(t *testing.T) {
		for name, whenFull := range map[string]*SenderPoolWhenFull{"left out": nil, "move": whenFullOf(SenderPoolWhenFullMove)} {
			pool := stickyPoolWhenFull(SenderPoolModeSticky, whenFull)
			require.NoError(t, validateVariationPools([]BroadcastVariation{{TemplateID: "a", SenderPool: &pool}}), name)
		}
	})

	t.Run("an unknown value in a broadcast variation is refused by the pool's own check, an empty one is read as none", func(t *testing.T) {
		pool := stickyPoolWhenFull(SenderPoolModeSticky, whenFullOf("stay"))
		err := validateVariationPools([]BroadcastVariation{{TemplateID: "a", SenderPool: &pool}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `when_full must be "move" or "wait"`)

		empty := stickyPoolWhenFull(SenderPoolModeSticky, whenFullOf(""))
		require.NoError(t, validateVariationPools([]BroadcastVariation{{TemplateID: "a", SenderPool: &empty}}))
	})
}

func TestResolvedSenderPool_StickyOwner(t *testing.T) {
	live := func(ids ...string) func(string) bool {
		return func(id string) bool {
			for _, one := range ids {
				if one == id {
					return true
				}
			}
			return false
		}
	}
	pool := &SenderPool{Mode: SenderPoolModeSticky, Senders: []SenderPoolEntry{
		{SenderID: "a", Weight: 31}, {SenderID: "b", Weight: 31}, {SenderID: "c", Weight: 38},
	}}
	noPosition := func() (int64, error) { return 0, fmt.Errorf("a position was asked for") }
	noRandom := func(int) int { panic("a random number was asked for") }

	t.Run("it is the sender a recipient has when every sender is live, and stays that sender when it is not", func(t *testing.T) {
		everyone := ResolveSenderPool(pool, live("a", "b", "c"))
		withoutA := ResolveSenderPool(pool, live("b", "c"))
		owned := map[string]int{}
		for i := 0; i < 2000; i++ {
			email := fmt.Sprintf("probe%04d@gmail.com", i)
			picked, err := everyone.Choose("ws-1", email, noPosition, noRandom)
			require.NoError(t, err)
			owner := withoutA.StickyOwner("ws-1", email)
			require.GreaterOrEqual(t, owner, 0)
			assert.Equal(t, picked, pool.Senders[owner].SenderID, "%s: the owner is who the pool picks while it can send", email)
			assert.Equal(t, owner, everyone.StickyOwner("ws-1", email), "%s: whether the owner is live or not does not move it", email)
			owned[pool.Senders[owner].SenderID]++

			// Choose moves the recipient of a sender that cannot send; the owner is where they came from
			moved, err := withoutA.Choose("ws-1", email, noPosition, noRandom)
			require.NoError(t, err)
			if pool.Senders[owner].SenderID == "a" {
				assert.NotEqual(t, "a", moved, "%s: owned by a sender that cannot send, placed among the others", email)
			} else {
				assert.Equal(t, pool.Senders[owner].SenderID, moved, "%s: a recipient of a live sender stays", email)
			}
		}
		assert.InDelta(t, 0.31, float64(owned["a"])/2000, 0.04)
		assert.InDelta(t, 0.31, float64(owned["b"])/2000, 0.04)
		assert.InDelta(t, 0.38, float64(owned["c"])/2000, 0.04)
	})

	t.Run("a recipient of a sender that is out has an owner even when no sender is live", func(t *testing.T) {
		none := ResolveSenderPool(pool, live())
		owner := none.StickyOwner("ws-1", "probe0001@gmail.com")
		assert.GreaterOrEqual(t, owner, 0)
		picked, err := none.Choose("ws-1", "probe0001@gmail.com", noPosition, noRandom)
		require.NoError(t, err)
		assert.Equal(t, "", picked)
	})

	t.Run("the address is read as the sticky pick reads it, in lower case and without spaces", func(t *testing.T) {
		resolved := ResolveSenderPool(pool, live("a", "b", "c"))
		assert.Equal(t, resolved.StickyOwner("ws-1", "probe0007@gmail.com"), resolved.StickyOwner("ws-1", "  PROBE0007@Gmail.com "))
	})

	t.Run("a pool that is not sticky has no owner", func(t *testing.T) {
		for _, mode := range []SenderPoolMode{SenderPoolModeSequential, SenderPoolModeRandom} {
			resolved := ResolveSenderPool(&SenderPool{Mode: mode, Senders: pool.Senders}, live("a", "b", "c"))
			assert.Equal(t, -1, resolved.StickyOwner("ws-1", "probe0001@gmail.com"), string(mode))
		}
	})
}
