package domain

import "time"

// The checker's own gate is a bucket, not a count of any rolling sixty seconds (nginx limit_req, rate=4r/m burst=1 nodelay, in
// email-validator/gate/default.conf of brg-crm): a start is let through while the gate's "excess" stays at most one, the excess grows by one with
// every start and drains at the rate. So two starts at once are let through, and then one each 15 seconds. A rolling count of four starts in any
// 60 seconds lets three go within eight seconds, and the gate answers 429 and holds the whole port-25 lane for 30 seconds (measured on live, 13 Dec,
// 20:57 to 21:57Z: 225 starts in the hour, 42 of them 429, 174 people served: 2.9 a minute at a pace of 4).
//
// This is that bucket, in ONE place, as a pure function over the starts of one server's port-25 slot: the same integer arithmetic as the gate's (the
// rate is the pace a minute in thousandths of a start a second, rounded down as nginx rounds it, so 4 a minute drains as 66 and not 66.67; the
// time in milliseconds; the excess in thousandths of a start), excess 0 at the first start, and at every next one
//
//	excess = max(excess - rate * milliseconds since the last start / 1000 + 1000, 0)
//
// A start is allowed while its new excess is at most 1000 less EmailValidationBucketMarginMilli (0.05 of a start, for the way to the gate). The
// rolling count of AcquireProbeSlot stays beside it as the hard ceiling; the status and the estimates read the same function for the next start.
const (
	// EmailValidationBucketBurstMilli is the gate's burst of one start, in thousandths.
	EmailValidationBucketBurstMilli = 1000
	// EmailValidationBucketMarginMilli is what is kept back of the burst for the way to the gate: 0.05 of a start.
	EmailValidationBucketMarginMilli = 50
	// EmailValidationBucketLookback is how far back the starts are replayed: all the slot keeps (the pace window at most, an hour).
	EmailValidationBucketLookback = EmailValidationMaxPaceWindow
)

// The excess is a chain: what a start leaves is what the one before left, less what drained, plus the start itself, and it is cut (clamped to 0)
// only by a gap long enough to drain the most it can be. The replay starts at the oldest start the slot still holds, whose own excess is not known
// when an older start may have been forgotten a short gap before it: then the most the bucket lets it be is assumed (the burst less the margin),
// which can only make the next start wait a little longer, never be refused by the gate. A gap of the longest a start can need to be forgotten
// (the burst and the most the excess can be, over the rate) before the oldest start means nothing older can have been in the chain: its excess is 0.
func bucketInitialExcess(oldest, now time.Time, rate int64) int64 {
	gap := time.Duration((EmailValidationBucketBurstMilli+EmailValidationBucketBurstMilli-EmailValidationBucketMarginMilli)*1000/rate+1) * time.Millisecond
	if now.Sub(oldest) <= EmailValidationBucketLookback-gap {
		return 0
	}
	return EmailValidationBucketBurstMilli - EmailValidationBucketMarginMilli
}

// bucketRateMilli is the drain of the bucket at a pace, in thousandths of a start a second, as the gate rounds it.
func bucketRateMilli(pace int) int64 {
	return int64(EmailValidationLaneCeiling(pace)) * 1000 / 60
}

// bucketStep is the excess after a start that comes ms milliseconds after the last one, when the excess was excess.
func bucketStep(excess, ms, rate int64) int64 {
	if ms < 0 {
		ms = -ms
	}
	next := excess - rate*ms/1000 + 1000
	if next < 0 {
		next = 0
	}
	return next
}

// EmailValidationBucketExcess replays the starts of the slot (oldest first) and answers the excess after the last one, in thousandths: 0 at the
// first (see bucketInitialExcess for the oldest start the slot holds), and 0 when there is none.
func EmailValidationBucketExcess(starts []time.Time, pace int, now time.Time) int64 {
	if len(starts) == 0 {
		return 0
	}
	rate := bucketRateMilli(pace)
	excess := bucketInitialExcess(starts[0], now, rate)
	for i := 1; i < len(starts); i++ {
		excess = bucketStep(excess, starts[i].Sub(starts[i-1]).Milliseconds(), rate)
	}
	return excess
}

// EmailValidationBucketAllows says whether a start at now may be made after these starts of the slot at this pace a minute.
func EmailValidationBucketAllows(starts []time.Time, pace int, now time.Time) bool {
	return bucketAllows(starts, pace, now, EmailValidationBucketMarginMilli)
}

// EmailValidationBucketAllowsAtTheGate is the same with the gate's own limit exactly (excess at most the burst, none of the margin kept back for the way to
// the gate): what the control inbox may BORROW after a person's "invalid" (one start only: the start it records leaves the excess above what the margin
// allows, so the replay itself refuses a second borrow, and the next start of anybody comes when the bucket has drained, as it does after any start). It
// never asks more than the gate lets through.
func EmailValidationBucketAllowsAtTheGate(starts []time.Time, pace int, now time.Time) bool {
	return bucketAllows(starts, pace, now, 0)
}

func bucketAllows(starts []time.Time, pace int, now time.Time, margin int64) bool {
	if len(starts) == 0 {
		return true
	}
	excess := EmailValidationBucketExcess(starts, pace, now)
	next := bucketStep(excess, now.Sub(starts[len(starts)-1]).Milliseconds(), bucketRateMilli(pace))
	return next <= EmailValidationBucketBurstMilli-margin
}

// EmailValidationBucketOpensAt is the earliest moment a start may be made after these starts: now when it may be made now. The status's and the
// estimates' next start read it.
func EmailValidationBucketOpensAt(starts []time.Time, pace int, now time.Time) time.Time {
	if len(starts) == 0 || EmailValidationBucketAllows(starts, pace, now) {
		return now
	}
	last := starts[len(starts)-1]
	rate := bucketRateMilli(pace)
	need := EmailValidationBucketExcess(starts, pace, now) + EmailValidationBucketMarginMilli // what the drain has to take off before the next start
	ms := (need*1000 + rate - 1) / rate
	opens := last.Add(time.Duration(ms) * time.Millisecond)
	if opens.Before(now) {
		return now
	}
	return opens
}
