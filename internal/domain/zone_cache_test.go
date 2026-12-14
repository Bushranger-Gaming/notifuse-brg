package domain

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadZone(t *testing.T) {
	t.Run("a zone that loads is the same zone the second time, and what time.LoadLocation says", func(t *testing.T) {
		first, err := loadZone("Australia/Brisbane")
		require.NoError(t, err)
		second, err := loadZone("Australia/Brisbane")
		require.NoError(t, err)
		assert.Same(t, first, second)
		direct, err := time.LoadLocation("Australia/Brisbane")
		require.NoError(t, err)
		now := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
		assert.Equal(t, now.In(direct).String(), now.In(first).String())
		_, kept := zones.Load("Australia/Brisbane")
		assert.True(t, kept)
	})

	t.Run("a name that does not load fails every time and is not kept", func(t *testing.T) {
		before := zonesKept.Load()
		for i := 0; i < 2; i++ {
			loc, err := loadZone("Nowhere/Atlantis")
			assert.Error(t, err)
			assert.Nil(t, loc)
		}
		_, kept := zones.Load("Nowhere/Atlantis")
		assert.False(t, kept)
		assert.Equal(t, before, zonesKept.Load())
	})

	t.Run("many goroutines at once", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := 0; i < 32; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for _, name := range []string{"UTC", "Europe/Paris", "Pacific/Auckland", "Nowhere/Atlantis"} {
					_, err := loadZone(name)
					assert.Equal(t, name == "Nowhere/Atlantis", err != nil)
				}
			}()
		}
		wg.Wait()
	})

	t.Run("the count has a ceiling", func(t *testing.T) {
		defer func(old int64) { zonesKept.Store(old) }(zonesKept.Load())
		zonesKept.Store(zonesKeptMax)
		_, err := loadZone("Europe/Madrid")
		require.NoError(t, err)
		_, kept := zones.Load("Europe/Madrid")
		assert.False(t, kept, "a zone that loads is not kept once the count is at its ceiling")
	})

	t.Run("the night pause keeps its zone, and answers as it did", func(t *testing.T) {
		rule := NightPauseRule{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "Asia/Tokyo"}
		_, kept := zones.Load("Asia/Tokyo")
		require.False(t, kept)
		held, until := NightPauseWindowHolds(rule, time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)) // 02:00 in Tokyo
		assert.True(t, held)
		assert.Equal(t, time.Date(2026, 12, 14, 23, 0, 0, 0, time.UTC), until.UTC())
		_, kept = zones.Load("Asia/Tokyo")
		assert.True(t, kept)
		_ = NightPauseOpenWindows(NightPauseRule{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "America/Sao_Paulo"})
		_, kept = zones.Load("America/Sao_Paulo")
		assert.True(t, kept)
		rule.TimeZone = "Nowhere/Atlantis"
		held, _ = NightPauseWindowHolds(rule, time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC))
		assert.False(t, held, "a rule with an unknown zone holds nothing, every time")
		_, kept = zones.Load("Nowhere/Atlantis")
		assert.False(t, kept)
	})
}
