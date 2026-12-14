package domain

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/pkg/logger"
)

// Time zones that loaded are kept in memory, by the name they were asked by. time.LoadLocation reads the zone's file every time it is called, and the send
// decision asks it for every email it is asked about. The one deliberate change to what the server did before: a change of the zone database on disk
// (a new tzdata) is taken up within zoneMaxAge instead of at the next question, because a zone is loaded again once it is that old.
//
//   - A zone that does not load is never kept: a name that never loaded is an error every time, as it was, also when it is asked again after zoneMaxAge.
//   - A zone that loaded and then fails to load again keeps its last good value, says so once in the log (a warning on the first failure, nothing more
//     until it loads again, then one line that it is back), and is tried again after zoneRetryAfter.
//   - Only names that load can get in, so the table is bounded by the zones that exist spelt in the ways they are asked, and by zonesKeptMax in any case:
//     inserts are made under the table's lock, so the ceiling is exact however many goroutines miss at once.
const (
	zoneMaxAge     = 10 * time.Minute
	zoneRetryAfter = time.Minute
)

// zonesKeptMax is more than there are zones in the database a server loads from, spelt more than one way. A variable so that a test can lower it.
var zonesKeptMax = 2048

// zoneNow and zoneLoad are the clock and the load of loadZone, replaced by the tests.
var (
	zoneNow  = time.Now
	zoneLoad = time.LoadLocation
)

type zoneEntry struct {
	loc      *time.Location
	loadedAt time.Time
	// gen is the generation of the load that published loc: every load takes the next generation when it starts, and publishes only if its generation is
	// newer than the entry's, so that an older load that finishes late never puts its zone over a newer one, nor its failure into the retry backoff of a fresh one.
	gen uint64
	// reloading says a load of this name is running: only one runs at a time, and the others keep the current entry while it does.
	reloading bool
	// failing says the last reload failed, and was said in the log; retryAt is when it is tried again.
	failing bool
	retryAt time.Time
}

var (
	zoneMu    sync.RWMutex
	zoneTable = map[string]*zoneEntry{}
	zoneGen   uint64 // the generation the last load took, under zoneMu
	zoneLog   atomic.Pointer[logger.Logger]
)

// The lines the cache says are not written on the caller's path: they go into a buffered channel that one goroutine drains into the logger, so a logger that is
// slow or blocked costs the caller nothing. When the channel is full the line is dropped, and the number dropped goes into the next line that is written.
const zoneLineBuffer = 16

type zoneLine struct {
	level, event, name, msg string
	err                     error
}

var (
	zoneQueue     = make(chan zoneLine, zoneLineBuffer)
	zoneDropped   atomic.Int64
	zoneQueued    atomic.Int64 // lines in the channel or being written: for the tests, which wait for it to reach 0
	zoneDrainOnce sync.Once
)

// SetZoneLogger gives the zone cache the logger it says a failed reload in. Without one it says nothing.
func SetZoneLogger(log logger.Logger) {
	if log == nil {
		zoneLog.Store(nil)
		return
	}
	zoneLog.Store(&log)
	zoneDrainOnce.Do(func() { go zoneDrain() })
}

func zoneDrain() {
	for line := range zoneQueue {
		if logged := zoneLog.Load(); logged != nil {
			fields := map[string]interface{}{"event": line.event, "time_zone": line.name}
			if line.err != nil {
				fields["error"] = line.err.Error()
			}
			if n := zoneDropped.Swap(0); n > 0 {
				fields["dropped_lines"] = n
			}
			out := (*logged).WithFields(fields)
			if line.level == "warn" {
				out.Warn(line.msg)
			} else {
				out.Info(line.msg)
			}
		}
		zoneQueued.Add(-1)
	}
}

// zoneSay queues a line for the logger and returns at once: when the queue is full the line is dropped and counted.
func zoneSay(level, event, name string, err error, msg string) {
	if zoneLog.Load() == nil {
		return
	}
	zoneQueued.Add(1)
	select {
	case zoneQueue <- zoneLine{level: level, event: event, name: name, err: err, msg: msg}:
	default:
		zoneQueued.Add(-1)
		zoneDropped.Add(1)
	}
}

// loadZone is time.LoadLocation with the zones that loaded kept in memory for zoneMaxAge. A *time.Location is never changed after it is made, so one is
// shared by every goroutine. Only one load of a name runs at a time once the name has an entry (the others keep the entry while it does), and a load
// publishes only if it started after the load that published the entry.
func loadZone(name string) (*time.Location, error) {
	now := zoneNow()
	zoneMu.RLock()
	kept := zoneTable[name]
	if kept != nil && (now.Sub(kept.loadedAt) < zoneMaxAge || kept.failing && now.Before(kept.retryAt) || kept.reloading) {
		loc := kept.loc
		zoneMu.RUnlock()
		return loc, nil
	}
	zoneMu.RUnlock()

	zoneMu.Lock()
	entry := zoneTable[name]
	tookReload := false
	if entry != nil {
		// Somebody may have taken the reload, or published, while the lock was given up.
		if now.Sub(entry.loadedAt) < zoneMaxAge || entry.failing && now.Before(entry.retryAt) || entry.reloading {
			loc := entry.loc
			zoneMu.Unlock()
			return loc, nil
		}
		entry.reloading, tookReload = true, true
	}
	zoneGen++
	started := zoneGen
	zoneMu.Unlock()

	loc, err := zoneLoad(name)

	zoneMu.Lock()
	entry = zoneTable[name]
	if entry != nil && tookReload {
		entry.reloading = false
	}
	if err != nil {
		if entry == nil {
			zoneMu.Unlock()
			return nil, err
		}
		last := entry.loc
		if started < entry.gen {
			// A load that started later has published since: this failure is of an older moment, and does not move a fresh entry into the backoff.
			zoneMu.Unlock()
			return last, nil
		}
		first := !entry.failing
		entry.failing, entry.retryAt = true, now.Add(zoneRetryAfter)
		zoneMu.Unlock()
		if first {
			zoneSay("warn", "time_zone_reload_failed", name, err, "A time zone could not be loaded again; the last one that loaded stays in use until it can")
		}
		return last, nil
	}
	if entry == nil {
		if len(zoneTable) >= zonesKeptMax {
			zoneMu.Unlock()
			return loc, nil
		}
		entry = &zoneEntry{}
		zoneTable[name] = entry
	} else if started < entry.gen {
		// An older load must not put its zone over a newer one.
		last := entry.loc
		zoneMu.Unlock()
		return last, nil
	}
	wasFailing := entry.failing
	entry.loc, entry.loadedAt, entry.failing, entry.gen = loc, now, false, started
	zoneMu.Unlock()
	if wasFailing {
		zoneSay("info", "time_zone_reload_back", name, nil, "The time zone loads again")
	}
	return loc, nil
}
