package queue

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// LiveState is everything the live sending keeps in the worker's memory between rounds, written out field by field in
// one fixed order: the throttle's buckets and the marks of the ones started from the sends already made, the
// breakers, the snapshots of the reads (records, limits, night pause), the log marks and the base of the unchecked
// share. Two workers that sent the same emails the same way have the same text; the tests of the shadow
// compare it after every round, with the shadow on and off. The moment of a place is kept to the second: the rate limiter's tokens
// run on the real clock, and two runs of the same weeks differ by the nanoseconds a token took. The seeds that count the throttle's places
// (seq) are in it too: a place taken by anything but a send would show.
func (w *EmailQueueWorker) LiveState() string {
	var b strings.Builder

	w.destThrottle.mu.Lock()
	ids := make([]destBucketID, 0, len(w.destThrottle.buckets))
	for id := range w.destThrottle.buckets {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if ids[i].integrationID != ids[j].integrationID {
			return ids[i].integrationID < ids[j].integrationID
		}
		return ids[i].key < ids[j].key
	})
	fmt.Fprintf(&b, "seq=%d\n", w.destThrottle.seq)
	for _, id := range ids {
		// The places of a bucket as a set: two sends handed over at the same moment may be in either order.
		var slots []string
		for _, slot := range w.destThrottle.buckets[id].slots {
			slots = append(slots, fmt.Sprintf("%d/%v/%d", slot.at.Truncate(time.Second).Unix(), slot.sent, slot.gap))
		}
		sort.Strings(slots)
		fmt.Fprintf(&b, "bucket %s|%s %v\n", id.integrationID, id.key, slots)
	}
	var seeded []string
	for id := range w.destThrottle.seeded {
		seeded = append(seeded, id.integrationID+"|"+id.key)
	}
	sort.Strings(seeded)
	fmt.Fprintf(&b, "seeded %v\n", seeded)
	w.destThrottle.mu.Unlock()

	var breakers []string
	w.circuitBreaker.breakers.Range(func(key, value any) bool {
		cb := value.(*CircuitBreaker)
		cb.mutex.RLock()
		breakers = append(breakers, fmt.Sprintf("%v failures=%d open=%v epoch=%d probe=%v", key, cb.failures, cb.isOpen, cb.epoch, cb.probeInFlight))
		cb.mutex.RUnlock()
		return true
	})
	sort.Strings(breakers)
	fmt.Fprintf(&b, "breakers %v\n", breakers)

	w.recordsMu.Lock()
	for _, id := range sortedKeys(w.recordsSnapshot) {
		snapshot := w.recordsSnapshot[id]
		fmt.Fprintf(&b, "records %s at=%d %s\n", id, snapshot.at.UnixNano(), asJSON(snapshot.records))
	}
	for _, id := range sortedKeys(w.capsSnapshot) {
		snapshot := w.capsSnapshot[id]
		fmt.Fprintf(&b, "caps %s at=%d %s\n", id, snapshot.at.UnixNano(), asJSON(snapshot.caps))
	}
	w.recordsMu.Unlock()

	w.nightMu.Lock()
	for _, id := range sortedKeys(w.nightSnapshot) {
		snapshot := w.nightSnapshot[id]
		var rows []string
		for _, row := range snapshot.rows {
			// Not when the database wrote it: that is its own clock.
			rows = append(rows, fmt.Sprintf("%s/%s/%s/%v/%v", row.Kind, row.Ref, row.Mode, asJSON(row.From), asJSON(row.To)))
		}
		fmt.Fprintf(&b, "night %s at=%d %v\n", id, snapshot.at.UnixNano(), rows)
	}
	for _, id := range sortedKeys(w.nightLogged) {
		fmt.Fprintf(&b, "night logged %s %d\n", id, w.nightLogged[id].UnixNano())
	}
	w.nightMu.Unlock()

	w.refusalMu.Lock()
	for _, id := range sortedKeys(w.refusalLogged) {
		fmt.Fprintf(&b, "refusal logged %s %d\n", id, w.refusalLogged[id].UnixNano())
	}
	w.refusalMu.Unlock()

	w.uncheckedMu.Lock()
	for _, workspace := range sortedKeys(w.uncheckedBase) {
		for _, name := range sortedKeys(w.uncheckedBase[workspace]) {
			entry := w.uncheckedBase[workspace][name]
			// The number itself is not written: the lane reads it again for its second fetch while the last sends of the round are still writing their
			// history, so it is a race with the shadow off as well (two worlds with it off differ by one send in it).
			fmt.Fprintf(&b, "unchecked base %s/%s at=%d\n", workspace, name, entry.at.UnixNano())
		}
	}
	w.uncheckedMu.Unlock()

	return b.String()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// asJSON writes a value in a form that holds what a pointer points at, not where it is.
func asJSON(v any) string {
	out, err := json.Marshal(v)
	if err != nil {
		return "unwritable: " + err.Error()
	}
	return string(out)
}
