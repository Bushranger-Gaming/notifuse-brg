package logger

import "sync"

// maxOnceKeys bounds what a Once remembers. A process that has seen this many
// distinct keys forgets them all, so a message may be logged again after that,
// which costs a repeated line, never memory.
const maxOnceKeys = 4096

// Once tells a caller whether it has already seen a key, so a message that
// would repeat for every recipient of a send is logged on the first only. The
// zero value is ready to use and safe for concurrent use.
type Once struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

// First reports whether key is new to this Once, and remembers it.
func (o *Once) First(key string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()

	if _, ok := o.seen[key]; ok {
		return false
	}
	if o.seen == nil || len(o.seen) >= maxOnceKeys {
		o.seen = make(map[string]struct{})
	}
	o.seen[key] = struct{}{}
	return true
}
