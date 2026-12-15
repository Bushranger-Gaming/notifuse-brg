package domain

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// SenderPoolMode says how a sender pool spreads an email's recipients across its senders.
type SenderPoolMode string

const (
	// SenderPoolModeSequential takes the senders in turns, in proportion to their weights
	// (a deterministic proportional share), so the split tracks the weights within one send.
	SenderPoolModeSequential SenderPoolMode = "sequential"
	// SenderPoolModeRandom picks a sender at random for each recipient, in proportion to the weights.
	SenderPoolModeRandom SenderPoolMode = "random"
	// SenderPoolModeSticky gives a recipient the same sender every time, whatever the email.
	SenderPoolModeSticky SenderPoolMode = "sticky"
)

// SenderPoolWhenFull says what a sticky pool does with a recipient whose own sender cannot send now
// because its domain is held or its day cap is spent.
type SenderPoolWhenFull string

const (
	// SenderPoolWhenFullMove places the recipient among the other senders for this send, as the pool
	// always did. It is also what an absent value means.
	SenderPoolWhenFullMove SenderPoolWhenFull = "move"
	// SenderPoolWhenFullWait keeps the recipient on their own sender: a flow's email step holds the
	// journey and looks again in an hour. Only the flow's step reads it.
	SenderPoolWhenFullWait SenderPoolWhenFull = "wait"
)

const (
	// SenderPoolMinSenders and SenderPoolMaxSenders bound the number of senders of one pool.
	SenderPoolMinSenders = 2
	SenderPoolMaxSenders = 50
	// SenderPoolTotalWeight is what the weights of one pool add up to: percent of the volume.
	SenderPoolTotalWeight = 100
)

// SenderPoolEntry is one sender of a pool and its share of the volume, in percent, with the
// mailbox providers it may be limited to: OnlyGroups the only groups it serves, ExceptGroups
// the groups it does not. An entry that lists neither serves every group, as every entry did
// before the lists existed.
type SenderPoolEntry struct {
	SenderID     string             `json:"sender_id"`
	Weight       int                `json:"weight"`
	OnlyGroups   []DestinationGroup `json:"only_groups,omitempty"`
	ExceptGroups []DestinationGroup `json:"except_groups,omitempty"`
}

// ServesGroup reports whether the entry's sender may take a recipient of the destination group.
func (e *SenderPoolEntry) ServesGroup(group DestinationGroup) bool {
	if len(e.OnlyGroups) > 0 && !listsGroup(e.OnlyGroups, group) {
		return false
	}
	return !listsGroup(e.ExceptGroups, group)
}

// listsGroup reports whether groups names group.
func listsGroup(groups []DestinationGroup, group DestinationGroup) bool {
	for _, listed := range groups {
		if listed == group {
			return true
		}
	}
	return false
}

// validateGroups checks the groups an entry is limited to: known groups, at most one of the two
// lists, and no group listed twice. The errors name the sender's entry, as the weight errors do.
func (e *SenderPoolEntry) validateGroups() error {
	if len(e.OnlyGroups) > 0 && len(e.ExceptGroups) > 0 {
		return fmt.Errorf("has both only_groups and except_groups")
	}
	lists := []struct {
		name   string
		groups []DestinationGroup
	}{
		{"only_groups", e.OnlyGroups},
		{"except_groups", e.ExceptGroups},
	}
	for _, list := range lists {
		seen := make(map[DestinationGroup]bool, len(list.groups))
		for _, group := range list.groups {
			if !group.IsValid() {
				return fmt.Errorf("%s names an unknown group %q: use %s", list.name, group, joinGroups())
			}
			if seen[group] {
				return fmt.Errorf("%s lists %s twice", list.name, group)
			}
			seen[group] = true
		}
	}
	return nil
}

// SenderPool spreads one email's recipients across several senders, each of which goes out
// through the integration that owns it (Workspace.ResolveSenderRoute). It sits next to the
// single sender of a broadcast variation or an automation email step and, when present, takes
// precedence over it. The weights are whole percents and add up to 100.
//
// WhenFull is for a sticky pool on a flow's email step: "wait" keeps a recipient on their own sender
// when that sender is only held or at its day cap, "move" (or nothing) places them among the other
// senders as before. Waiting costs throughput: the people of a full sender slip to the next free hour
// or day, so the weights should follow the senders' day limits, or one sender starves while another
// queues.
//
// One rule: the field is optional, and a missing key, a JSON null and an empty string are all the same as
// no field (move), valid with any mode: a pool is validated on every execution of a step, and the step's
// stored config keeps whatever was saved, so a stored empty value must never fail a journey. A value that
// says something must be "move" or "wait", and only a sticky pool may say it.
type SenderPool struct {
	Mode     SenderPoolMode      `json:"mode"`
	Senders  []SenderPoolEntry   `json:"senders"`
	WhenFull *SenderPoolWhenFull `json:"when_full,omitempty"`
}

// WaitsWhenFull says whether a sticky pool keeps a recipient on their own sender when it is only held
// or full (when_full "wait").
func (p *SenderPool) WaitsWhenFull() bool {
	return p != nil && p.Mode == SenderPoolModeSticky && p.WhenFull != nil && *p.WhenFull == SenderPoolWhenFullWait
}

// Validate checks the shape of the pool: a known mode, two to fifty distinct senders, each with
// a whole-percent weight from 1 to 100, adding up to exactly 100. Whether the senders exist and
// can serve marketing is the workspace's to say, at save and again at send.
func (p *SenderPool) Validate() error {
	switch p.Mode {
	case SenderPoolModeSequential, SenderPoolModeRandom, SenderPoolModeSticky:
	default:
		return fmt.Errorf("sender_pool: mode must be %q, %q or %q", SenderPoolModeSequential, SenderPoolModeRandom, SenderPoolModeSticky)
	}
	if p.WhenFull != nil {
		switch *p.WhenFull {
		case "":
			// read as no field
		case SenderPoolWhenFullMove, SenderPoolWhenFullWait:
			if p.Mode != SenderPoolModeSticky {
				return fmt.Errorf("sender_pool: when_full is only for a %q pool, this one is %q", SenderPoolModeSticky, p.Mode)
			}
		default:
			return fmt.Errorf("sender_pool: when_full must be %q or %q, or left out", SenderPoolWhenFullMove, SenderPoolWhenFullWait)
		}
	}
	if len(p.Senders) < SenderPoolMinSenders || len(p.Senders) > SenderPoolMaxSenders {
		return fmt.Errorf("sender_pool: it needs between %d and %d senders, got %d", SenderPoolMinSenders, SenderPoolMaxSenders, len(p.Senders))
	}
	seen := make(map[string]struct{}, len(p.Senders))
	total := 0
	for i, entry := range p.Senders {
		if strings.TrimSpace(entry.SenderID) == "" {
			return fmt.Errorf("sender_pool: sender %d has no sender_id", i+1)
		}
		if _, dup := seen[entry.SenderID]; dup {
			return fmt.Errorf("sender_pool: sender %s is listed twice", entry.SenderID)
		}
		seen[entry.SenderID] = struct{}{}
		if entry.Weight < 1 || entry.Weight > SenderPoolTotalWeight {
			return fmt.Errorf("sender_pool: the weight of sender %s must be a whole percent from 1 to %d, got %d", entry.SenderID, SenderPoolTotalWeight, entry.Weight)
		}
		if err := entry.validateGroups(); err != nil {
			return fmt.Errorf("sender_pool: sender %s %s", entry.SenderID, err)
		}
		total += entry.Weight
	}
	if total != SenderPoolTotalWeight {
		return fmt.Errorf("sender_pool: the weights must add up to %d, they add up to %d", SenderPoolTotalWeight, total)
	}
	return nil
}

// ID names the pool for the sticky hash: its senders, in order, whatever their weights. A
// recipient's place in the pool therefore follows the senders and not the email that uses the
// pool, so the same pool on another email, or one more broadcast, gives the same recipient the
// same sender, and a change of weights leaves everyone whose hash stays inside the same
// sender's range where they were.
func (p *SenderPool) ID() string {
	ids := make([]string, len(p.Senders))
	for i, entry := range p.Senders {
		ids[i] = entry.SenderID
	}
	return strings.Join(ids, ",")
}

// SenderPoolCursors keeps the position of each sequential pool, so the turns carry on where they
// were after a restart. A scope names one sequential pool: a broadcast variation or an automation
// email step (BroadcastSenderPoolScope, AutomationSenderPoolScope).
type SenderPoolCursors interface {
	// GetSenderPoolPosition returns the number of picks made in the scope so far, 0 for a new one.
	GetSenderPoolPosition(ctx context.Context, workspaceID, scope string) (int64, error)
	// AdvanceSenderPoolPosition adds by to the scope's position in one atomic step and returns the
	// position before the addition, which is the first of the by positions the caller now holds.
	AdvanceSenderPoolPosition(ctx context.Context, workspaceID, scope string, by int64) (int64, error)
}

// ErrSenderPoolPositionMoved is returned when the position of a sequential pool is no longer where a
// batch read it: another writer took turns from the same pool while the batch was being built.
var ErrSenderPoolPositionMoved = errors.New("sender pool position moved")

// SenderPoolMove is the turns a batch took from one sequential pool: By turns from position From.
// It is applied in the transaction that queues the batch, and only while the pool is still at From.
type SenderPoolMove struct {
	Scope string
	From  int64
	By    int64
}

// BroadcastSenderPoolScope is the scope of the sequential pool of the variation that sends a template.
// Only the broadcast's own batches take turns from it.
func BroadcastSenderPoolScope(broadcastID, templateID string) string {
	return "broadcast:" + broadcastID + ":" + templateID
}

// BroadcastTestSenderPoolScope is the scope of the turns of the test sends an operator makes of a
// variation (broadcasts.sendToIndividual). It is not the broadcast's own scope, so a test send never
// moves the sequence the broadcast's recipients are spread by.
func BroadcastTestSenderPoolScope(broadcastID, templateID string) string {
	return "broadcast-test:" + broadcastID + ":" + templateID
}

// AutomationSenderPoolScope is the scope of the sequential pool of an automation's email step.
func AutomationSenderPoolScope(automationID, nodeID string) string {
	return "automation:" + automationID + ":" + nodeID
}

// AutomationSenderPoolGroupScope is the scope of the sequential turns an automation email step
// takes for the recipients of one destination group, when the step's pool limits some of its
// entries to groups. Each group is a pool of its own — the entries that serve it — so it keeps
// its own position: recipients of two groups that arrive interleaved would otherwise take every
// other turn of one shared position, and the same sender of each group's pool would get all of
// that group's sends. The prefix differs from AutomationSenderPoolScope's, so no step id can
// make the two meet.
func AutomationSenderPoolGroupScope(automationID, nodeID string, group DestinationGroup) string {
	return "automation-group:" + string(group) + ":" + automationID + ":" + nodeID
}

// SenderPoolEntryState is one configured sender of a pool at send time: Live when its sender
// still exists on an integration that can serve marketing.
type SenderPoolEntryState struct {
	SenderID string
	Weight   int
	Live     bool
}

// ResolvedSenderPool is a pool looked at against the workspace as it is now: the senders that
// vanished, or that only an integration too transactional for marketing owns, are out of it and
// the weights of the others carry on in proportion, which renormalises them. It is built once for a
// batch or a send and used for every recipient.
type ResolvedSenderPool struct {
	Mode    SenderPoolMode
	Entries []SenderPoolEntryState

	id          string
	liveIndexes []int
	liveWeights []int
	allWeights  []int
	liveFlags   []bool
	schedule    []int
}

// ResolveSenderPool resolves pool against usable, which says whether a sender can serve a marketing
// send now.
func ResolveSenderPool(pool *SenderPool, usable func(senderID string) bool) *ResolvedSenderPool {
	resolved := &ResolvedSenderPool{
		Mode:       pool.Mode,
		id:         pool.ID(),
		Entries:    make([]SenderPoolEntryState, len(pool.Senders)),
		allWeights: make([]int, len(pool.Senders)),
		liveFlags:  make([]bool, len(pool.Senders)),
	}
	for i, entry := range pool.Senders {
		// A weight that is not positive never takes a turn; a saved pool cannot have one
		live := entry.Weight > 0 && usable(entry.SenderID)
		resolved.Entries[i] = SenderPoolEntryState{SenderID: entry.SenderID, Weight: entry.Weight, Live: live}
		resolved.allWeights[i], resolved.liveFlags[i] = entry.Weight, live
		if live {
			resolved.liveIndexes = append(resolved.liveIndexes, i)
			resolved.liveWeights = append(resolved.liveWeights, entry.Weight)
		}
	}
	if pool.Mode == SenderPoolModeSequential {
		resolved.schedule = ProportionalSchedule(resolved.liveWeights)
	}
	return resolved
}

// ResolveSenderPoolRoutes resolves pool against the integrations of a send: a sender is live when
// the router resolves it for a marketing send from provider and integrationID without error and
// without falling back to the default sender (SenderRoute.Blocked).
func ResolveSenderPoolRoutes(pool *SenderPool, router SenderRouter, provider *EmailProvider, integrationID string) *ResolvedSenderPool {
	return ResolveSenderPool(pool, func(senderID string) bool {
		route, err := router.ResolveSenderRoute(provider, integrationID, senderID, "")
		return err == nil && !route.Blocked
	})
}

// Has reports whether senderID is a sender of the pool that can send now.
func (r *ResolvedSenderPool) Has(senderID string) bool {
	for _, entry := range r.Entries {
		if entry.Live && entry.SenderID == senderID {
			return true
		}
	}
	return false
}

// LiveCount is the number of senders that can still send.
func (r *ResolvedSenderPool) LiveCount() int { return len(r.liveIndexes) }

// Skipped lists the configured senders that can no longer send, in the pool's order.
func (r *ResolvedSenderPool) Skipped() []string {
	var skipped []string
	for _, entry := range r.Entries {
		if !entry.Live {
			skipped = append(skipped, entry.SenderID)
		}
	}
	return skipped
}

// Choose picks the sender for one recipient, or "" when no sender of the pool can send, which the
// caller must answer by not sending: a flow's email step waits and a broadcast pauses, and neither
// falls back to the email's own sender, which may be one the pool never chose. A pool down to one
// live sender sends through it whatever its mode, without asking for a position. position returns
// the next position of a sequential pool and is called only for that mode; intn returns a random
// number from 0 to n-1 and is called only for the random one.
func (r *ResolvedSenderPool) Choose(workspaceID, email string, position func() (int64, error), intn func(n int) int) (string, error) {
	switch len(r.liveIndexes) {
	case 0:
		return "", nil
	case 1:
		return r.Entries[r.liveIndexes[0]].SenderID, nil
	}
	entry := -1
	switch r.Mode {
	case SenderPoolModeSequential:
		at, err := position()
		if err != nil {
			return "", err
		}
		if turn := PickSequential(r.schedule, at); turn >= 0 {
			entry = r.liveIndexes[turn]
		}
	case SenderPoolModeRandom:
		if draw := PickWeightedRandom(r.liveWeights, intn); draw >= 0 {
			entry = r.liveIndexes[draw]
		}
	case SenderPoolModeSticky:
		first, second := StickyPositions(workspaceID, email, r.id)
		entry = PickSticky(r.allWeights, r.liveFlags, first, second)
	default:
		return "", fmt.Errorf("sender_pool: unknown mode %q", r.Mode)
	}
	if entry < 0 {
		return "", fmt.Errorf("sender_pool: no sender could be picked")
	}
	return r.Entries[entry].SenderID, nil
}

// StickyOwner is the index of the entry (in the pool's order, live or not) whose stretch of the weights
// a recipient's first sticky position falls on: the sender the recipient stays with for as long as it can
// send. It is -1 for a pool that is not sticky, and for one with no weight. A step that waits for the
// owner (WhenFull) asks this before Choose, which places a recipient whose owner cannot send among the
// others.
func (r *ResolvedSenderPool) StickyOwner(workspaceID, email string) int {
	if r.Mode != SenderPoolModeSticky {
		return -1
	}
	everyone := make([]bool, len(r.allWeights))
	for i := range everyone {
		everyone[i] = true
	}
	first, _ := StickyPositions(workspaceID, email, r.id)
	return PickSticky(r.allWeights, everyone, first, 0)
}

// gcd is the greatest common divisor of two positive numbers.
func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// ProportionalSchedule is the turn order of one cycle of a deterministic proportional share: entry i
// takes weights[i]/gcd of the sum/gcd turns of a cycle, and the cycle starts over when it ends. The
// turns are given by earliest deadline first over the pseudo-windows of proportionate fairness: the
// j-th turn of an entry is released at turn floor((j-1)*sum/weight) and due before turn
// ceil(j*sum/weight), and of the turns released the one due first goes first. When the weights fill the
// cycle, as they do, every turn meets its deadline, which keeps the number of turns each entry has had
// strictly within one of its exact share, weight*n/sum, after any number n of turns, whatever the
// number of entries; a plain smooth weighted round-robin (nginx) strays a little past one with many.
// The schedule depends on the weights alone, so a position is enough to know whose turn it is, and a
// position kept in the database carries the turns over a restart.
func ProportionalSchedule(weights []int) []int {
	divisor := 0
	for _, weight := range weights {
		if weight <= 0 {
			return nil
		}
		divisor = gcd(divisor, weight)
	}
	if divisor == 0 {
		return nil
	}
	reduced := make([]int, len(weights))
	total := 0
	for i, weight := range weights {
		reduced[i] = weight / divisor
		total += reduced[i]
	}
	taken := make([]int, len(weights))
	schedule := make([]int, total)
	for turn := range schedule {
		best, bestDeadline := -1, 0
		for i := range reduced {
			if taken[i]*total/reduced[i] > turn {
				continue // its next turn is not released yet
			}
			deadline := ((taken[i]+1)*total + reduced[i] - 1) / reduced[i]
			if best < 0 || deadline < bestDeadline {
				best, bestDeadline = i, deadline
			}
		}
		if best < 0 {
			// Cannot happen while the weights fill the cycle: the turns released by now outnumber the turns taken
			return nil
		}
		taken[best]++
		schedule[turn] = best
	}
	return schedule
}

// PickSequential returns the entry whose turn it is at position (0, 1, 2, ...) of a schedule from
// ProportionalSchedule, or -1 for an empty one.
func PickSequential(schedule []int, position int64) int {
	if len(schedule) == 0 || position < 0 {
		return -1
	}
	return schedule[position%int64(len(schedule))]
}

// PickWeightedRandom returns the index of one of the weights, chosen with a probability
// proportional to it. intn returns a random number from 0 to n-1. It returns -1 when no weight is
// positive.
func PickWeightedRandom(weights []int, intn func(n int) int) int {
	total := 0
	for _, weight := range weights {
		if weight > 0 {
			total += weight
		}
	}
	if total == 0 {
		return -1
	}
	roll := intn(total)
	for i, weight := range weights {
		if weight <= 0 {
			continue
		}
		if roll < weight {
			return i
		}
		roll -= weight
	}
	return -1
}

// StickyPositions hashes a recipient to two positions in [0,1), the same two for the same
// workspace, address (compared in lower case, without surrounding spaces) and pool for ever:
// SHA-256 over the three parts, the first eight bytes of the digest for the first and the next eight
// for the second. Only 53 bits of each are used, which is what a float64 holds exactly.
func StickyPositions(workspaceID, email, poolID string) (first, second float64) {
	sum := sha256.Sum256([]byte(workspaceID + "\x00" + strings.ToLower(strings.TrimSpace(email)) + "\x00" + poolID))
	unit := func(raw uint64) float64 { return float64(raw>>11) / (1 << 53) }
	return unit(binary.BigEndian.Uint64(sum[0:8])), unit(binary.BigEndian.Uint64(sum[8:16]))
}

// PickSticky places a recipient on the pool: first, a position in [0,1), is laid over the cumulative
// weights of every configured sender, in order, so each sender owns a stretch of the 100 percent as
// long as its weight and a recipient stays with the sender whose stretch holds their position. A change of
// weights therefore moves only the recipients whose position falls between the old and the new
// boundary. When the recipient's sender is not live, second, a position in [0,1) too, places them among
// the live senders in proportion to their weights, so everyone else stays where they were. It returns the
// index of the entry, or -1 when no entry is live.
func PickSticky(weights []int, live []bool, first, second float64) int {
	total, liveTotal := 0, 0
	for i, weight := range weights {
		total += weight
		if live[i] {
			liveTotal += weight
		}
	}
	if liveTotal == 0 {
		return -1
	}
	at := func(position float64, counted func(i int) bool, sum int) int {
		target := position * float64(sum)
		cumulative := 0.0
		last := -1
		for i, weight := range weights {
			if !counted(i) {
				continue
			}
			cumulative += float64(weight)
			last = i
			if target < cumulative {
				return i
			}
		}
		return last
	}
	if chosen := at(first, func(int) bool { return true }, total); chosen >= 0 && live[chosen] {
		return chosen
	}
	return at(second, func(i int) bool { return live[i] }, liveTotal)
}
