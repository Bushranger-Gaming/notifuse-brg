package domain

import (
	"sync"
	"sync/atomic"
	"time"
)

// zones keeps the time zones that loaded, by the name they were asked by. time.LoadLocation reads the zone's file every time it is called, and the
// send decision asks it for every email it is asked about. Only a zone that loads is kept, so a name that does not load is an error every time, as it
// was; the names that can get in are the names of zones that exist, and the count is capped all the same, so that no flood of names can grow it.
var (
	zones     sync.Map // name -> *time.Location
	zonesKept atomic.Int64
)

// zonesKeptMax is more than there are zones in the database a server loads from, spelt more than one way.
const zonesKeptMax = 2048

// loadZone is time.LoadLocation with the zones that loaded kept in memory. A *time.Location is never changed after it is made, so one is shared by
// every goroutine.
func loadZone(name string) (*time.Location, error) {
	if kept, ok := zones.Load(name); ok {
		return kept.(*time.Location), nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	if zonesKept.Load() < zonesKeptMax {
		if _, loaded := zones.LoadOrStore(name, loc); !loaded {
			zonesKept.Add(1)
		}
	}
	return loc, nil
}
