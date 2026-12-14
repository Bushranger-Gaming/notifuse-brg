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
	// failing says the last reload failed, and was said in the log; retryAt is when it is tried again.
	failing bool
	retryAt time.Time
}

var (
	zoneMu    sync.RWMutex
	zoneTable = map[string]*zoneEntry{}
	zoneLog   atomic.Pointer[logger.Logger]
)

// SetZoneLogger gives the zone cache the logger it says a failed reload in. Without one it says nothing.
func SetZoneLogger(log logger.Logger) {
	if log == nil {
		zoneLog.Store(nil)
		return
	}
	zoneLog.Store(&log)
}

func zoneSay(level, event, name string, err error, msg string) {
	logged := zoneLog.Load()
	if logged == nil {
		return
	}
	fields := map[string]interface{}{"event": event, "time_zone": name}
	if err != nil {
		fields["error"] = err.Error()
	}
	line := (*logged).WithFields(fields)
	if level == "warn" {
		line.Warn(msg)
		return
	}
	line.Info(msg)
}

// loadZone is time.LoadLocation with the zones that loaded kept in memory for zoneMaxAge. A *time.Location is never changed after it is made, so one is
// shared by every goroutine.
func loadZone(name string) (*time.Location, error) {
	now := zoneNow()
	zoneMu.RLock()
	kept := zoneTable[name]
	if kept != nil && (now.Sub(kept.loadedAt) < zoneMaxAge || kept.failing && now.Before(kept.retryAt)) {
		loc := kept.loc
		zoneMu.RUnlock()
		return loc, nil
	}
	zoneMu.RUnlock()

	loc, err := zoneLoad(name)

	zoneMu.Lock()
	entry := zoneTable[name]
	if err != nil {
		if entry == nil {
			zoneMu.Unlock()
			return nil, err
		}
		first := !entry.failing
		entry.failing, entry.retryAt = true, now.Add(zoneRetryAfter)
		last := entry.loc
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
	}
	wasFailing := entry.failing
	entry.loc, entry.loadedAt, entry.failing = loc, now, false
	zoneMu.Unlock()
	if wasFailing {
		zoneSay("info", "time_zone_reload_back", name, nil, "The time zone loads again")
	}
	return loc, nil
}
