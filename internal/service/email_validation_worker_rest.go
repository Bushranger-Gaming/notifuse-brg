package service

import (
	"context"
	"errors"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/reacher"
)

// R14 (the owner, 14 Dec 2026): a checker whose port 25 stalls rests and is tried again by itself, with the same meaning as the router in front of the
// checkers (brg-crm email-validator/router/router.py), so that the two never disagree. The state is on the server's own row (stalls_at, resting_until,
// rest_bad_tries), so a restart changes nothing; the worker's passes do the rest and the try, no thread of its own. The rest makes the server one that can
// not ask (EmailValidationServerFact.StrandedWhy): the others go on at their own pace, R12 holds nobody back for it, and the people who wait on an answer
// of it are given back at once (releaseStranded). With one server configured the same rest holds, and nobody else could take the people who wait.

// stalledCheck says a port-25 check was a stall: it got no answer at all (the call's own deadline, or Cloudflare's 524; not a proxy's 504, which is a
// checker that can not be reached), or it was answered after more than EmailValidationStallAfter. A 429, a refused connection and the like are no
// stalls: they have their own wait.
func stalledCheck(took time.Duration, err error) bool {
	if err != nil {
		return errors.Is(err, reacher.ErrTimedOut) && !errors.Is(err, reacher.ErrGatewayTimedOut)
	}
	return took > domain.EmailValidationStallAfter
}

// slowRefusal says an answer that came back slowly is a refusal of the address (or of us): what it answered "invalid" in a check that was itself a stall
// is no refusal, so it counts nowhere (no wait, no note, no count, no reject).
func slowRefusal(lane string, res reacher.Result) bool {
	if res.Outcome == reacher.OutcomeInvalid {
		return true
	}
	if lane != domain.EmailValidationLaneMicrosoftMail {
		return false
	}
	return mailRefusalInDisguise(res) || (res.Outcome == reacher.OutcomeUnknown && domain.EmailValidationRefusalMarkerIn(res.ErrorText) != "")
}

// noteStall records a stall of this server's port 25 and says whether the server rests now (this stall began the rest, or it rested already). The
// worker's own mark says it for the rest of the pass: nothing more is asked of the server, whichever lane asks.
func (w *EmailValidationWorker) noteStall(ctx context.Context, workspaceID string) bool {
	if w.restBegun.Load() {
		return true
	}
	began, until, err := w.repo.NoteStall(ctx, workspaceID, w.now())
	if err != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not note a stall of its server's port 25")
		return false
	}
	if began {
		w.logger.WithField("workspace_id", workspaceID).WithField("rests_until", until.UTC().Format(time.RFC3339)).Warn(
			"Email validation: port 25 of the checker stalled twice within 10 minutes: it rests for 5 minutes, then is asked one question; the others go on")
	}
	if began || !until.IsZero() {
		w.restBegun.Store(true)
		return true
	}
	return false
}

// resting is the first thing a server's pass does (R14): it says whether the server rests, so that nothing is asked of it, controls included, and makes
// the one question after a rest. The rest ends when the question was answered safe within EmailValidationStallAfter: the server goes on at once, in
// this pass, and the stalls start from zero. Anything else (slow, refused, no answer, an error on our side) rests it another EmailValidationStallRest,
// and so on without end, with one line in the log after the third bad try in a row. Its gate busy (429), or no slot just now, is tried again at the next
// pass and is no bad try.
func (w *EmailValidationWorker) resting(ctx context.Context, workspaceID string, vc *validationContext, logged logger.Logger) bool {
	now := w.now()
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(now))
	if err != nil || gate.RestingUntil == nil {
		return false
	}
	if now.Before(*gate.RestingUntil) {
		w.restBegun.Store(true)
		return true
	}
	readUntil := *gate.RestingUntil
	good, asked, err := w.restTry(ctx, workspaceID, vc)
	switch {
	case !asked:
		w.restBegun.Store(true)
		return true // no slot just now, or the gate was busy: the next pass
	case good:
		_, applied, err := w.repo.RestTried(ctx, workspaceID, readUntil, true, w.now())
		if err != nil {
			logged.WithField("error", err.Error()).Warn("Email validation could not end the rest of its server")
			w.restBegun.Store(true)
			return true
		}
		if !applied {
			// Another process ended or moved this rest while the question was asked: its result stands, this one changes nothing.
			w.restBegun.Store(true)
			return true
		}
		logged.Info("Email validation: port 25 of the checker answered the control inbox in time after its rest: it goes on")
		return false
	}
	bad, applied, recordErr := w.repo.RestTried(ctx, workspaceID, readUntil, false, w.now())
	if recordErr != nil {
		logged.WithField("error", recordErr.Error()).Warn("Email validation could not rest its server again")
	} else if applied && bad == domain.EmailValidationRestBadTriesLogged {
		logged.WithField("bad_tries", bad).Warn("Email validation: port 25 of the checker is still not good after its rest; it rests 5 minutes at a time and is tried again, without end")
	}
	w.restBegun.Store(true)
	return true
}

// restTry is the one question after a rest: the control inbox, in the server's own slot, by port 25. good says it answered safe within
// EmailValidationStallAfter; asked says it was asked at all (no slot just now, and a gate that is busy, are not).
func (w *EmailValidationWorker) restTry(ctx context.Context, workspaceID string, vc *validationContext) (good, asked bool, err error) {
	settings := vc.settings
	address := settings.ControlAddressOf()
	group := domain.EmailValidationGroupOf(address, nil)
	pace := settings.GroupPaceOf(group)
	if pace < emailValidationControlMinPace {
		pace = emailValidationControlMinPace
	}
	now := w.now()
	token := w.service.newToken()
	slot, err := w.repo.AcquireProbeSlot(ctx, workspaceID, domain.EmailValidationSlotRequest{
		Now: now, Lane: domain.EmailValidationLanePort25, LanePace: settings.MailLanePerMinuteOf(), Group: settings.ControlPaceGroup(group), GroupPace: pace,
		Lease: w.probeTimeout + emailValidationLeaseMargin, Day: vc.day(now), Token: token, DontCount: true,
	})
	if err != nil {
		return false, true, err // an error on our side is a bad try
	}
	if !slot.Acquired {
		return false, false, nil
	}
	held := false
	defer func() {
		if !held {
			_ = w.repo.ReleaseProbeSlot(ctx, workspaceID, token, false)
		}
	}()
	client := w.service.reacherClient(settings)
	client.Timeout = w.probeTimeout
	started := w.now()
	res, checkErr := client.CheckAs(ctx, address, reacher.SMTPMethods(), reacher.CheckKindKnownGood)
	took := w.now().Sub(started)
	var statusErr *reacher.StatusError
	if errors.As(checkErr, &statusErr) && statusErr.RateLimited() {
		wait := emailValidationRateLimitWait
		if statusErr.RetryAfter > 0 {
			wait = statusErr.RetryAfter
		}
		if holdErr := w.repo.HoldProbeSlot(ctx, workspaceID, token, w.now().Add(wait), false); holdErr == nil {
			held = true
		}
		return false, false, nil
	}
	if checkErr != nil {
		return false, true, nil
	}
	ok := res.Outcome == reacher.OutcomeSafe && res.ProberTrouble == ""
	if recordErr := w.asked(vc).RecordCanary(ctx, workspaceID, w.now(), ok); recordErr != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record the control inbox's answer")
	}
	return ok && took <= domain.EmailValidationStallAfter, true, nil
}
