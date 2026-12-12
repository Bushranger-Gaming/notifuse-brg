package integrationhealth

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/emailerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)}
}

func one(t *testing.T, r *Recorder, ws, id string) domain.IntegrationHealth {
	t.Helper()
	got := r.Health(ws, []string{id})
	require.Contains(t, got, id)
	return got[id]
}

func TestClassesAreTheWordsOfEmailerror(t *testing.T) {
	// The domain package cannot import pkg/emailerror, so it spells the words; this keeps the
	// two lists the same, so the OpenAPI enum is never one the package does not have.
	assert.ElementsMatch(t, []string{
		string(emailerror.ErrorTypeRecipient),
		string(emailerror.ErrorTypeProvider),
		string(emailerror.ErrorTypeUnknown),
	}, domain.IntegrationErrorClasses)
}

func TestBadAddressesAreCountedApart(t *testing.T) {
	c := newClock()
	r := NewWithClock(c.now)
	for i := 0; i < 4; i++ {
		r.RecordRefused("ws", "intg", "recipient", errors.New("550 no such user"))
	}
	h := one(t, r, "ws", "intg")
	require.NotNil(t, h.ErrorsLastHour, "a refused address proves the provider was reached")
	assert.Equal(t, 0, *h.ErrorsLastHour)
	assert.Equal(t, 4, *h.RecipientErrorsLastHour)
	assert.Nil(t, h.LastError)
	assert.Nil(t, h.LastErrorClass)
	assert.Nil(t, h.LastErrorAt)
	assert.Nil(t, h.LastSentAt, "a refused address is not a sent email")

	for i := 0; i < 10; i++ {
		r.RecordRefused("ws", "intg", "provider", errors.New("401 login refused"))
	}
	r.RecordRefused("ws", "intg", "recipient", errors.New("550 no such user"))
	h = one(t, r, "ws", "intg")
	assert.Equal(t, 10, *h.ErrorsLastHour)
	assert.Equal(t, 5, *h.RecipientErrorsLastHour)
	assert.Equal(t, "401 login refused", *h.LastError, "a bad address after refused logins does not hide them")
	assert.Equal(t, "provider", *h.LastErrorClass)

	c.advance(61 * time.Minute)
	h = one(t, r, "ws", "intg")
	assert.Equal(t, 0, *h.RecipientErrorsLastHour, "they age out too")
}

func TestNothingRecordedIsNulls(t *testing.T) {
	r := NewWithClock(newClock().now)
	h := one(t, r, "ws", "intg")
	assert.Equal(t, domain.IntegrationHealth{}, h)
	assert.Nil(t, h.ErrorsLastHour, "no send has reached the provider: unknown, not 0")
}

func TestAcceptedGivesZeroErrorsNotNull(t *testing.T) {
	clock := newClock()
	r := NewWithClock(clock.now)
	clock.advance(36 * time.Minute)
	r.RecordAccepted("ws", "intg")

	h := one(t, r, "ws", "intg")
	require.NotNil(t, h.LastSentAt)
	assert.Equal(t, time.Date(2026, 12, 12, 14, 36, 0, 0, time.UTC), *h.LastSentAt)
	require.NotNil(t, h.ErrorsLastHour)
	assert.Equal(t, 0, *h.ErrorsLastHour)
	assert.Nil(t, h.LastError)
	assert.Nil(t, h.LastErrorClass)
	assert.Nil(t, h.LastErrorAt)
}

func TestRefusalsOnlyKeepsNullLastSent(t *testing.T) {
	r := NewWithClock(newClock().now)
	r.RecordRefused("ws", "intg", "provider", errors.New("401 login refused"))
	h := one(t, r, "ws", "intg")
	assert.Nil(t, h.LastSentAt, "nothing was accepted")
	require.NotNil(t, h.ErrorsLastHour)
	assert.Equal(t, 1, *h.ErrorsLastHour)
	require.NotNil(t, h.LastError)
	assert.Equal(t, "401 login refused", *h.LastError)
	assert.Equal(t, "provider", *h.LastErrorClass)
}

func TestErrorsAgeOutAfterAnHour(t *testing.T) {
	clock := newClock()
	r := NewWithClock(clock.now)

	r.RecordRefused("ws", "intg", "provider", errors.New("boom"))
	clock.advance(10 * time.Minute)
	r.RecordRefused("ws", "intg", "provider", errors.New("boom"))
	r.RecordRefused("ws", "intg", "provider", errors.New("boom"))
	assert.Equal(t, 3, *one(t, r, "ws", "intg").ErrorsLastHour)

	// 59 minutes after the first: all three still count.
	clock.advance(49 * time.Minute)
	assert.Equal(t, 3, *one(t, r, "ws", "intg").ErrorsLastHour)

	// An hour after the first, it is gone and the two later ones stay.
	clock.advance(1 * time.Minute)
	assert.Equal(t, 2, *one(t, r, "ws", "intg").ErrorsLastHour)

	// 61 minutes after the second pair: none.
	clock.advance(10 * time.Minute)
	h := one(t, r, "ws", "intg")
	require.NotNil(t, h.ErrorsLastHour)
	assert.Equal(t, 0, *h.ErrorsLastHour, "aged out is 0, not null: something did reach the provider")
	// The last error stays, with its time, however old.
	require.NotNil(t, h.LastErrorAt)
	assert.Equal(t, time.Date(2026, 12, 12, 14, 10, 0, 0, time.UTC), *h.LastErrorAt)
	assert.Equal(t, "boom", *h.LastError)
}

func TestABucketIsReusedAfterAnHourWithoutCarryingTheOldCount(t *testing.T) {
	clock := newClock()
	r := NewWithClock(clock.now)
	for i := 0; i < 5; i++ {
		r.RecordRefused("ws", "intg", "provider", errors.New("x"))
	}
	clock.advance(time.Hour) // the same slot of the ring, a lap later
	r.RecordRefused("ws", "intg", "provider", errors.New("x"))
	assert.Equal(t, 1, *one(t, r, "ws", "intg").ErrorsLastHour)
}

func TestLongGapsAndManyMinutes(t *testing.T) {
	clock := newClock()
	r := NewWithClock(clock.now)
	for i := 0; i < 90; i++ {
		r.RecordRefused("ws", "intg", "provider", errors.New("x"))
		clock.advance(time.Minute)
	}
	// 90 refusals, one a minute; the last hour holds the newest 60 (the minute now has none yet).
	got := *one(t, r, "ws", "intg").ErrorsLastHour
	assert.Equal(t, 59, got)
}

func TestIntegrationsAndWorkspacesAreSeparate(t *testing.T) {
	r := NewWithClock(newClock().now)
	r.RecordRefused("ws1", "a", "provider", errors.New("x"))
	r.RecordAccepted("ws1", "b")
	r.RecordRefused("ws2", "a", "provider", errors.New("y"))

	assert.Equal(t, 1, *one(t, r, "ws1", "a").ErrorsLastHour)
	assert.Equal(t, 0, *one(t, r, "ws1", "b").ErrorsLastHour)
	assert.Equal(t, "provider", *one(t, r, "ws2", "a").LastErrorClass)
	assert.Nil(t, one(t, r, "ws2", "b").ErrorsLastHour)
}

func TestUnknownClassBecomesUnknown(t *testing.T) {
	r := NewWithClock(newClock().now)
	r.RecordRefused("ws", "intg", "rate limit", errors.New("x"))
	assert.Equal(t, "unknown", *one(t, r, "ws", "intg").LastErrorClass)
}

func TestNilRecorderIsSafe(t *testing.T) {
	var r *Recorder
	r.RecordAccepted("ws", "intg")
	r.RecordRefused("ws", "intg", "provider", errors.New("x"))
	assert.Equal(t, domain.IntegrationHealth{}, r.Health("ws", []string{"intg"})["intg"])
}

func TestAnAddressNeverAppears(t *testing.T) {
	cases := []string{
		"550 5.1.1 <jane.doe@example.com>: Recipient address rejected",
		"smtp: 535 authentication failed for news@brand.example.com.au",
		`{"error":"invalid","to":"JANE+tag@Example.COM","from":"a-b@c.d"}`,
		"mailbox full: o'brien@example.org, retry later",
		"user%40example.com bounced",
		"user&#64;example.com bounced",
		"dial tcp: lookup smtp://login:secret@mail.example.net: no such host",
		"Müller@bücher.example refused",
		"two: a@b.test and c@d.test",
	}
	for _, c := range cases {
		t.Run(c, func(t *testing.T) {
			got := Sanitize(c)
			assert.NotRegexp(t, `@|%40|&#64;`, got)
			assert.Contains(t, got, "[address]")

			r := NewWithClock(newClock().now)
			r.RecordRefused("ws", "intg", "provider", errors.New(c))
			assert.NotRegexp(t, `@|%40|&#64;`, *one(t, r, "ws", "intg").LastError)
		})
	}
	assert.Equal(t, "550 5.1.1 <[address]>: Recipient address rejected", Sanitize(cases[0]))
	assert.Equal(t, "two: [address] and [address]", Sanitize(cases[8]))
}

func TestAnAddressAtTheCutIsMaskedNotHalfShown(t *testing.T) {
	// The address straddles character 200 of the raw text: masking first means it is
	// replaced whole before the cut, and no part of it survives.
	raw := strings.Repeat("x ", 97) + "jane.doe@example.com refused again and again"
	got := Sanitize(raw)
	assert.NotContains(t, got, "jane")
	assert.NotContains(t, got, "example.com")
	assert.NotContains(t, got, "@")
	assert.Contains(t, got, "[addr", "the mask is cut with the rest, never replaced by a piece of the address")
	assert.Equal(t, 200, len([]rune(got)))
}

func TestAnAddressInAnyEncodingIsMasked(t *testing.T) {
	for _, at := range []string{"@", "＠", "%40", "%2540", "&#64;", "&#x40;", "&#X40;", "&commat;", `\u0040`} {
		got := Sanitize("550 refused for jane.doe" + at + "example.com: no such user")
		assert.Equal(t, "550 refused for [address]: no such user", got, at)
	}
}

func TestCutTo200Characters(t *testing.T) {
	assert.Equal(t, 200, len([]rune(Sanitize(strings.Repeat("é", 500)))))
	assert.Equal(t, strings.Repeat("a", 200), Sanitize(strings.Repeat("a", 5000)))
	assert.Equal(t, "short", Sanitize("short"))
	assert.Equal(t, "", Sanitize(""))
	assert.NotContains(t, Sanitize("bad\xffbyte"), "\xff")
}

func TestBoundedMemory(t *testing.T) {
	r := NewWithClock(newClock().now)
	for i := 0; i < maxKeys+50; i++ {
		r.RecordAccepted("ws", fmt.Sprintf("intg-%d", i))
	}
	r.mu.Lock()
	n := len(r.states)
	r.mu.Unlock()
	assert.Equal(t, maxKeys, n)
	// What is kept keeps working.
	r.RecordRefused("ws", "intg-0", "provider", errors.New("x"))
	assert.Equal(t, 1, *one(t, r, "ws", "intg-0").ErrorsLastHour)
}

func TestConcurrentWriters(t *testing.T) {
	r := New()
	const writers, each = 16, 500
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			id := fmt.Sprintf("intg-%d", w%4)
			for i := 0; i < each; i++ {
				if i%2 == 0 {
					r.RecordAccepted("ws", id)
				} else {
					r.RecordRefused("ws", id, "provider", fmt.Errorf("fail %d for a%d@example.test", i, w))
				}
				if i%50 == 0 {
					r.Health("ws", []string{"intg-0", "intg-1", "intg-2", "intg-3"})
				}
			}
		}(w)
	}
	wg.Wait()

	total := 0
	for _, h := range r.Health("ws", []string{"intg-0", "intg-1", "intg-2", "intg-3"}) {
		require.NotNil(t, h.ErrorsLastHour)
		total += *h.ErrorsLastHour
	}
	assert.Equal(t, writers*each/2, total, "no refusal is lost under concurrent writers")
}
