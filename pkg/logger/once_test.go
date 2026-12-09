package logger

import (
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOnce_First(t *testing.T) {
	t.Run("is true the first time a key is seen and false after", func(t *testing.T) {
		var once Once

		assert.True(t, once.First("broadcast-1/sender-1"))
		assert.False(t, once.First("broadcast-1/sender-1"))
		assert.False(t, once.First("broadcast-1/sender-1"))
	})

	t.Run("keeps keys apart", func(t *testing.T) {
		var once Once

		assert.True(t, once.First("broadcast-1/sender-1"))
		assert.True(t, once.First("broadcast-1/sender-2"))
		assert.True(t, once.First("broadcast-2/sender-1"))
	})

	t.Run("forgets everything once it holds the most keys it allows", func(t *testing.T) {
		var once Once
		for i := 0; i < maxOnceKeys; i++ {
			assert.True(t, once.First(fmt.Sprintf("key-%d", i)))
		}

		// One key past the bound starts a fresh set, so an old key can speak again
		assert.True(t, once.First("one-more"))
		assert.True(t, once.First("key-0"))
		assert.False(t, once.First("key-0"))
	})

	t.Run("lets exactly one of many concurrent callers through", func(t *testing.T) {
		var once Once
		var wg sync.WaitGroup
		var mu sync.Mutex
		firsts := 0
		for i := 0; i < 64; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if once.First("same-key") {
					mu.Lock()
					firsts++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()

		assert.Equal(t, 1, firsts)
	})
}
