package domain

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// zoneWorld is the zone cache with a clock and a load the test owns, and a log it can read. It puts everything back when the test ends.
type zoneWorld struct {
	t     *testing.T
	now   time.Time
	loads atomic.Int64
	// failing is the set of names whose load fails now.
	mu      sync.Mutex
	failing map[string]bool
	log     *zoneLines
}

type zoneLines struct {
	mu    sync.Mutex
	lines []string
}

func (z *zoneLines) put(level, msg string, fields map[string]interface{}) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.lines = append(z.lines, fmt.Sprintf("%s %v %s", level, fields["event"], fields["time_zone"]))
}

// all are the lines said so far, after the cache's own queue of lines has been written: the cache says its lines from a goroutine of its own.
func (z *zoneLines) all() []string {
	for i := 0; i < 400 && zoneQueued.Load() > 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	return append([]string(nil), z.lines...)
}

type zoneLogger struct {
	lines  *zoneLines
	fields map[string]interface{}
}

func (l *zoneLogger) Debug(string)    {}
func (l *zoneLogger) Fatal(string)    {}
func (l *zoneLogger) Error(string)    {}
func (l *zoneLogger) Info(msg string) { l.lines.put("info", msg, l.fields) }
func (l *zoneLogger) Warn(msg string) { l.lines.put("warn", msg, l.fields) }
func (l *zoneLogger) WithField(k string, v interface{}) logger.Logger {
	return l.WithFields(map[string]interface{}{k: v})
}
func (l *zoneLogger) WithFields(f map[string]interface{}) logger.Logger {
	merged := map[string]interface{}{}
	for k, v := range l.fields {
		merged[k] = v
	}
	for k, v := range f {
		merged[k] = v
	}
	return &zoneLogger{lines: l.lines, fields: merged}
}

func newZoneWorld(t *testing.T) *zoneWorld {
	t.Helper()
	w := &zoneWorld{t: t, now: time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC), failing: map[string]bool{}, log: &zoneLines{}}
	zoneMu.Lock()
	oldTable := zoneTable
	zoneTable = map[string]*zoneEntry{}
	zoneMu.Unlock()
	oldNow, oldLoad, oldMax := zoneNow, zoneLoad, zonesKeptMax
	zoneNow = func() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now }
	zoneLoad = func(name string) (*time.Location, error) {
		w.loads.Add(1)
		w.mu.Lock()
		failing := w.failing[name]
		w.mu.Unlock()
		if failing {
			return nil, errors.New("the zone file cannot be read")
		}
		return time.LoadLocation(name)
	}
	SetZoneLogger(&zoneLogger{lines: w.log})
	t.Cleanup(func() {
		zoneNow, zoneLoad, zonesKeptMax = oldNow, oldLoad, oldMax
		SetZoneLogger(nil)
		zoneMu.Lock()
		zoneTable = oldTable
		zoneMu.Unlock()
	})
	return w
}

func (w *zoneWorld) advance(d time.Duration) { w.mu.Lock(); w.now = w.now.Add(d); w.mu.Unlock() }

func (w *zoneWorld) fail(name string, on bool) { w.mu.Lock(); w.failing[name] = on; w.mu.Unlock() }

func kept(name string) bool {
	zoneMu.RLock()
	defer zoneMu.RUnlock()
	_, ok := zoneTable[name]
	return ok
}

func TestLoadZone(t *testing.T) {
	t.Run("a zone that loads is the same zone the second time, and what time.LoadLocation says", func(t *testing.T) {
		w := newZoneWorld(t)
		first, err := loadZone("Australia/Brisbane")
		require.NoError(t, err)
		second, err := loadZone("Australia/Brisbane")
		require.NoError(t, err)
		assert.Same(t, first, second)
		assert.Equal(t, int64(1), w.loads.Load(), "the second question did not read the zone")
		direct, err := time.LoadLocation("Australia/Brisbane")
		require.NoError(t, err)
		now := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
		assert.Equal(t, now.In(direct).String(), now.In(first).String())
		assert.True(t, kept("Australia/Brisbane"))
	})

	t.Run("a zone is used for ten minutes at most, and then loaded again", func(t *testing.T) {
		w := newZoneWorld(t)
		_, err := loadZone("Europe/Paris")
		require.NoError(t, err)
		w.advance(10*time.Minute - time.Second)
		_, err = loadZone("Europe/Paris")
		require.NoError(t, err)
		assert.Equal(t, int64(1), w.loads.Load(), "nine minutes fifty-nine: the kept zone")
		w.advance(time.Second)
		_, err = loadZone("Europe/Paris")
		require.NoError(t, err)
		assert.Equal(t, int64(2), w.loads.Load(), "ten minutes: it is read again")
		_, err = loadZone("Europe/Paris")
		require.NoError(t, err)
		assert.Equal(t, int64(2), w.loads.Load(), "and kept for ten minutes more")
	})

	t.Run("a name that does not load fails every time, is not kept, and does not get in after ten minutes either", func(t *testing.T) {
		w := newZoneWorld(t)
		for i := 0; i < 2; i++ {
			loc, err := loadZone("Nowhere/Atlantis")
			assert.Error(t, err)
			assert.Nil(t, loc)
		}
		assert.False(t, kept("Nowhere/Atlantis"))
		w.advance(time.Hour)
		for i := 0; i < 2; i++ {
			loc, err := loadZone("Nowhere/Atlantis")
			assert.Error(t, err, "across a reload as well")
			assert.Nil(t, loc)
		}
		assert.False(t, kept("Nowhere/Atlantis"))
		assert.Equal(t, int64(4), w.loads.Load(), "read every time: a failure is not a zone")
		assert.Empty(t, w.log.all(), "a name that never loaded is the caller's error, not the cache's")
	})

	t.Run("a zone that loaded and cannot be loaded again keeps its last good one, and says so once", func(t *testing.T) {
		w := newZoneWorld(t)
		good, err := loadZone("Asia/Tokyo")
		require.NoError(t, err)

		w.fail("Asia/Tokyo", true)
		w.advance(11 * time.Minute)
		got, err := loadZone("Asia/Tokyo")
		require.NoError(t, err, "the reload failed and the last good zone answers")
		assert.Same(t, good, got)
		assert.Equal(t, []string{"warn time_zone_reload_failed Asia/Tokyo"}, w.log.all(), "a warning on the first failure")

		loads := w.loads.Load()
		for i := 0; i < 3; i++ { // inside the minute it waits before trying again: no read, no line
			got, err = loadZone("Asia/Tokyo")
			require.NoError(t, err)
			assert.Same(t, good, got)
		}
		assert.Equal(t, loads, w.loads.Load())
		for i := 0; i < 3; i++ { // and every minute it tries again, and fails again, and says nothing more
			w.advance(time.Minute)
			got, err = loadZone("Asia/Tokyo")
			require.NoError(t, err)
			assert.Same(t, good, got)
		}
		assert.Greater(t, w.loads.Load(), loads, "it did try again")
		assert.Equal(t, []string{"warn time_zone_reload_failed Asia/Tokyo"}, w.log.all(), "nothing more until it loads again")

		w.fail("Asia/Tokyo", false)
		w.advance(time.Minute)
		back, err := loadZone("Asia/Tokyo")
		require.NoError(t, err)
		assert.NotNil(t, back)
		assert.Equal(t, []string{"warn time_zone_reload_failed Asia/Tokyo", "info time_zone_reload_back Asia/Tokyo"}, w.log.all(), "one line that it is back")
		_, err = loadZone("Asia/Tokyo")
		require.NoError(t, err)
		assert.Len(t, w.log.all(), 2, "and no more")

		// A new failure after that is a new first failure.
		w.fail("Asia/Tokyo", true)
		w.advance(11 * time.Minute)
		_, err = loadZone("Asia/Tokyo")
		require.NoError(t, err)
		assert.Len(t, w.log.all(), 3)
		assert.Equal(t, "warn time_zone_reload_failed Asia/Tokyo", w.log.all()[2])
	})

	t.Run("a failed reload never turns a good zone into a bad one, and a bad name never turns good", func(t *testing.T) {
		w := newZoneWorld(t)
		good, _ := loadZone("Europe/Madrid")
		w.fail("Europe/Madrid", true)
		w.advance(time.Hour)
		for i := 0; i < 3; i++ {
			got, err := loadZone("Europe/Madrid")
			require.NoError(t, err)
			assert.Same(t, good, got)
		}
		_, err := loadZone("Not/A_Zone")
		assert.Error(t, err)
		w.advance(time.Hour)
		_, err = loadZone("Not/A_Zone")
		assert.Error(t, err)
		assert.False(t, kept("Not/A_Zone"))
	})

	t.Run("the ceiling is exact when many goroutines miss at once", func(t *testing.T) {
		newZoneWorld(t)
		zonesKeptMax = 40
		require.Greater(t, len(Timezones), 300, "enough names that load")
		names := Timezones[:300]
		var start, done sync.WaitGroup
		start.Add(1)
		for _, name := range names {
			for repeat := 0; repeat < 3; repeat++ {
				done.Add(1)
				go func(name string) {
					defer done.Done()
					start.Wait()
					loc, err := loadZone(name)
					assert.NoError(t, err)
					assert.NotNil(t, loc, "a zone over the ceiling is loaded all the same, not kept")
				}(name)
			}
		}
		start.Done()
		done.Wait()
		zoneMu.RLock()
		defer zoneMu.RUnlock()
		assert.Equal(t, 40, len(zoneTable), "exactly the ceiling, not one more")
	})

	t.Run("many goroutines at once, for names that load and one that does not", func(t *testing.T) {
		newZoneWorld(t)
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

	t.Run("the night pause keeps its zone, and answers as it did", func(t *testing.T) {
		newZoneWorld(t)
		rule := NightPauseRule{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "Asia/Tokyo"}
		require.False(t, kept("Asia/Tokyo"))
		held, until := NightPauseWindowHolds(rule, time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)) // 02:00 in Tokyo
		assert.True(t, held)
		assert.Equal(t, time.Date(2026, 12, 14, 23, 0, 0, 0, time.UTC), until.UTC())
		assert.True(t, kept("Asia/Tokyo"))
		_ = NightPauseOpenWindows(NightPauseRule{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "America/Sao_Paulo"})
		assert.True(t, kept("America/Sao_Paulo"))
		rule.TimeZone = "Nowhere/Atlantis"
		held, _ = NightPauseWindowHolds(rule, time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC))
		assert.False(t, held, "a rule with an unknown zone holds nothing, every time")
		assert.False(t, kept("Nowhere/Atlantis"))
	})
}

// A load of a zone of my own: every call answers a location that is a different pointer (time.FixedZone makes one each time), and says how many were asked,
// so that a test can tell which load a caller was given.
type zoneLoader struct {
	calls atomic.Int64
	// gate, when set, is waited on by the call with that number (from 1) before it answers; failCalls are the calls that fail.
	mu        sync.Mutex
	gates     map[int64]chan struct{}
	failCalls map[int64]bool
	started   chan int64
}

func newZoneLoader() *zoneLoader {
	return &zoneLoader{gates: map[int64]chan struct{}{}, failCalls: map[int64]bool{}, started: make(chan int64, 64)}
}

func (l *zoneLoader) load(name string) (*time.Location, error) {
	n := l.calls.Add(1)
	l.started <- n
	l.mu.Lock()
	gate, fail := l.gates[n], l.failCalls[n]
	l.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if fail {
		return nil, errors.New("the zone file cannot be read")
	}
	return time.FixedZone(fmt.Sprintf("%s#%d", name, n), int(n)*3600), nil
}

func (l *zoneLoader) gate(n int64) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	g := make(chan struct{})
	l.gates[n] = g
	return g
}

func (l *zoneLoader) fail(n int64) { l.mu.Lock(); l.failCalls[n] = true; l.mu.Unlock() }

func (l *zoneLoader) waitStarted(t *testing.T, n int64) {
	t.Helper()
	select {
	case got := <-l.started:
		require.Equal(t, n, got)
	case <-time.After(5 * time.Second):
		t.Fatalf("load %d never started", n)
	}
}

func TestLoadZone_OneReloadAtATimeAndNeverOlderOverNewer(t *testing.T) {
	t.Run("a successful reload answers the NEW location, and then keeps it", func(t *testing.T) {
		w := newZoneWorld(t)
		loader := newZoneLoader()
		zoneLoad = loader.load
		first, err := loadZone("Mars/Olympus")
		require.NoError(t, err)
		<-loader.started
		w.advance(11 * time.Minute)
		second, err := loadZone("Mars/Olympus")
		require.NoError(t, err)
		<-loader.started
		assert.NotSame(t, first, second, "the reload published the zone it just loaded")
		assert.Equal(t, "Mars/Olympus#2", second.String())
		third, err := loadZone("Mars/Olympus")
		require.NoError(t, err)
		assert.Same(t, second, third, "and the next question has it, with no load")
		assert.Equal(t, int64(2), loader.calls.Load())
	})

	t.Run("only one reload of a name runs at a time: the others keep the entry while it does", func(t *testing.T) {
		w := newZoneWorld(t)
		loader := newZoneLoader()
		zoneLoad = loader.load
		first, err := loadZone("Mars/Olympus")
		require.NoError(t, err)
		<-loader.started
		w.advance(11 * time.Minute)
		release := loader.gate(2)
		reloaded := make(chan *time.Location, 1)
		go func() {
			loc, _ := loadZone("Mars/Olympus")
			reloaded <- loc
		}()
		loader.waitStarted(t, 2)
		for i := 0; i < 20; i++ { // callers while it runs: all of them answer at once with the current entry, and none starts another load
			loc, err := loadZone("Mars/Olympus")
			require.NoError(t, err)
			assert.Same(t, first, loc)
		}
		assert.Equal(t, int64(2), loader.calls.Load(), "one reload")
		close(release)
		assert.Equal(t, "Mars/Olympus#2", (<-reloaded).String())
		current, _ := loadZone("Mars/Olympus")
		assert.Equal(t, "Mars/Olympus#2", current.String())
		assert.Equal(t, int64(2), loader.calls.Load())
	})

	t.Run("a load that started earlier and finishes late puts nothing over a newer one, and its failure moves no fresh entry into the backoff", func(t *testing.T) {
		w := newZoneWorld(t)
		loader := newZoneLoader()
		zoneLoad = loader.load
		// Two first loads of the same name at once: the first (call 1) is slow and fails, the second (call 2) is fast and publishes.
		slow := loader.gate(1)
		loader.fail(1)
		late := make(chan error, 1)
		go func() { _, err := loadZone("Mars/Olympus"); late <- err }()
		loader.waitStarted(t, 1)
		fast, err := loadZone("Mars/Olympus")
		require.NoError(t, err)
		<-loader.started
		require.Equal(t, "Mars/Olympus#2", fast.String())
		close(slow)
		require.NoError(t, <-late, "the failure is of an older moment, and the zone that is published answers")
		zoneMu.RLock()
		entry := *zoneTable["Mars/Olympus"]
		zoneMu.RUnlock()
		assert.False(t, entry.failing, "no backoff for a fresh entry")
		assert.Equal(t, "Mars/Olympus#2", entry.loc.String())
		assert.Empty(t, w.log.all(), "and nothing is said")

		// And the other way: the late one succeeds, and does not replace the newer zone.
		w2 := newZoneWorld(t)
		loader2 := newZoneLoader()
		zoneLoad = loader2.load
		slow2 := loader2.gate(1)
		done := make(chan *time.Location, 1)
		go func() { loc, _ := loadZone("Mars/Tharsis"); done <- loc }()
		loader2.waitStarted(t, 1)
		_, err = loadZone("Mars/Tharsis")
		require.NoError(t, err)
		<-loader2.started
		close(slow2)
		<-done
		zoneMu.RLock()
		kept := zoneTable["Mars/Tharsis"].loc
		zoneMu.RUnlock()
		assert.Equal(t, "Mars/Tharsis#2", kept.String(), "the older load did not replace the newer")
		_ = w2
	})
}

// The lines are not written on the caller's path: a logger that blocks costs the callers nothing, the lines that do not fit in the queue are dropped, and the
// number dropped goes into the next line.
func TestLoadZone_ALoggerThatBlocksCostsTheCallerNothing(t *testing.T) {
	loadZonesBesideABlockedLogger(t) // how long the callers took is ..._Timing's (the cost-tests switch)
}

// The callers' time with the logger blocked: all forty return inside a second. It measures wall-clock time, so it runs only with the cost-tests switch; that they
// return at all while the logger is stuck (the logger is released only after them), and every other fact of the same flow, is asserted without the clock above.
func TestLoadZone_ALoggerThatBlocksCostsTheCallerNothing_Timing(t *testing.T) {
	requireCostTests(t)
	took := loadZonesBesideABlockedLogger(t)
	t.Logf("40 callers with the logger blocked took %s in all (bound: under 1s)", took)
	assert.Less(t, took, time.Second, "every caller returned at once, though the logger is blocked")
}

// loadZonesBesideABlockedLogger loads forty zones whose reload fails while the logger is stuck, and answers how long the callers took.
func loadZonesBesideABlockedLogger(t *testing.T) time.Duration {
	t.Helper()
	w := newZoneWorld(t)
	loader := newZoneLoader()
	zoneLoad = loader.load
	names := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		names = append(names, fmt.Sprintf("Mars/Crater%02d", i))
	}
	for _, name := range names {
		_, err := loadZone(name)
		require.NoError(t, err)
	}
	for len(loader.started) > 0 {
		<-loader.started
	}
	release := make(chan struct{})
	blocked := &blockingZoneLogger{zoneLogger: zoneLogger{lines: w.log}, release: release, entered: make(chan struct{}, 64)}
	SetZoneLogger(blocked)
	// Every one of them fails to reload: forty first failures, forty lines for a logger that is stuck on the first.
	for i := int64(1); i <= 40; i++ {
		loader.fail(40 + i)
	}
	w.advance(11 * time.Minute)
	began := time.Now()
	for _, name := range names {
		loc, err := loadZone(name)
		require.NoError(t, err)
		assert.NotNil(t, loc)
	}
	took := time.Since(began)
	<-blocked.entered // the drain is inside the logger, stuck
	close(release)
	for i := 0; i < 400 && zoneQueued.Load() > 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	lines := w.log.all()
	require.NotEmpty(t, lines)
	assert.Less(t, len(lines), 40, "the lines that did not fit were dropped")
	assert.Positive(t, blocked.dropped.Load(), "and the next line says how many")
	return took
}

type blockingZoneLogger struct {
	zoneLogger
	release chan struct{}
	entered chan struct{}
	dropped atomic.Int64
}

func (b *blockingZoneLogger) WithFields(f map[string]interface{}) logger.Logger {
	if n, ok := f["dropped_lines"].(int64); ok {
		b.dropped.Add(n)
	}
	return &blockingLine{b: b, inner: b.zoneLogger.WithFields(f)}
}

type blockingLine struct {
	b     *blockingZoneLogger
	inner logger.Logger
}

func (l *blockingLine) wait() {
	select {
	case l.b.entered <- struct{}{}:
	default:
	}
	<-l.b.release
}
func (l *blockingLine) Debug(string)    {}
func (l *blockingLine) Fatal(string)    {}
func (l *blockingLine) Error(string)    {}
func (l *blockingLine) Info(msg string) { l.wait(); l.inner.Info(msg) }
func (l *blockingLine) Warn(msg string) { l.wait(); l.inner.Warn(msg) }
func (l *blockingLine) WithField(k string, v interface{}) logger.Logger {
	return &blockingLine{b: l.b, inner: l.inner.WithField(k, v)}
}
func (l *blockingLine) WithFields(f map[string]interface{}) logger.Logger {
	return &blockingLine{b: l.b, inner: l.inner.WithFields(f)}
}
