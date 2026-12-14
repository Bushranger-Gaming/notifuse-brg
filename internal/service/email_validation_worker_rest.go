package service

import (
	"context"
	"errors"
	"slices"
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

// stallDecides says the answer of a check that was a stall is still an answer that decides (F4): safe, or risky, that came back slowly is an answer about
// the address, and it decides as any other. What does not decide is no answer at all, an "invalid" or a refusal in disguise (slowRefusal), an unknown
// that says nothing, and what the probe could not judge: the check leaves its row as it was, and costs the person no try.
func stallDecides(lane string, res reacher.Result) bool {
	if res.ProberTrouble != "" || slowRefusal(lane, res) {
		return false
	}
	switch res.Outcome {
	case reacher.OutcomeSafe, reacher.OutcomeRisky:
		return true
	case reacher.OutcomeUnknown:
		// Microsoft's special answer (a real mailbox answers with it) is an answer of the mail-server lane.
		return lane == domain.EmailValidationLaneMicrosoftMail && res.ErrorText != ""
	}
	return false
}

// proxyFault says a failed call is what stands in front of the checker saying it can not be reached (F5): a proxy that could not reach it (504, which is no
// stall of port 25 either), or answered 502 or 503, or Cloudflare's 530. A 500 is the checker's own, and what a 524 or the call's deadline says is a
// check that got no answer at all (a stall): neither is this.
func proxyFault(err error) bool {
	if errors.Is(err, reacher.ErrGatewayTimedOut) {
		return true
	}
	var statusErr *reacher.StatusError
	if errors.As(err, &statusErr) {
		switch statusErr.Code {
		case 502, 503, 530:
			return true
		}
	}
	return false
}

// withServer is the servers kept on a row with this one added once (P1).
func withServer(kept []int, id int) []int {
	if slices.Contains(kept, id) {
		return kept
	}
	return append(slices.Clone(kept), id)
}

// coversServers says every server that can ask is among those kept (P1). With none told, none is missing.
func coversServers(kept, able []int) bool {
	for _, id := range able {
		if !slices.Contains(kept, id) {
			return false
		}
	}
	return true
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
func (w *EmailValidationWorker) noteStall(ctx context.Context, workspaceID string, vc *validationContext) bool {
	return w.noteStallOf(ctx, workspaceID, vc, nil)
}

// noteStallOf is noteStall for a check of a person's row that is no answer about him (F4, G1): when this stall is the one that begins the rest, the person
// is kept with it, with his tries, and is charged the check as one try when the first question after the rest is good (chargeRestRow).
func (w *EmailValidationWorker) noteStallOf(ctx context.Context, workspaceID string, vc *validationContext, row *domain.EmailValidationClaimedRow) bool {
	if w.restBegun.Load() {
		return true
	}
	// F7: a stall of a check that was asked at the old address of the server counts for nothing at the new one (the same test as every answer: the row
	// last asked through another address, and what it learned is forgotten), so it never rests the server in its new address.
	began, until, err := w.asked(vc).NoteStall(ctx, workspaceID, w.now())
	if err != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not note a stall of its server's port 25")
		return false
	}
	if began {
		w.logger.WithField("workspace_id", workspaceID).WithField("rests_until", until.UTC().Format(time.RFC3339)).Warn(
			"Email validation: port 25 of the checker stalled twice within 10 minutes: it rests for 5 minutes, then is asked one question; the others go on")
		if row != nil {
			if err := w.asked(vc).NoteRestRow(ctx, workspaceID, until, row.ID, row.Attempts); err != nil {
				w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not keep the person whose check began the rest of its server")
			}
		}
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
	if err != nil {
		// G3: a pass that can not tell whether its server rests must not ask a checker whose port 25 may be stalling: it rests for this pass (nothing is
		// asked, controls included) and reads again at the next. Never "go on" on a read that failed.
		logged.WithField("error", err.Error()).Warn("Email validation could not read whether its server rests: nothing is asked of it in this pass")
		w.restBegun.Store(true)
		return true
	}
	if gate.RestingUntil == nil {
		return false
	}
	if now.Before(*gate.RestingUntil) {
		w.restBegun.Store(true)
		return true
	}
	readUntil := *gate.RestingUntil
	answer, asked := w.restTry(ctx, workspaceID, vc)
	if !asked {
		w.restBegun.Store(true)
		return true // no slot just now, or the gate was busy: the next pass
	}
	bad, applied, err := w.asked(vc).RestTried(ctx, workspaceID, readUntil, answer, w.now())
	if err != nil && answer == domain.EmailValidationRestAnswerGood {
		// F3: no "good" without its proof written. The control inbox's answer is written with the end of the rest in one transaction, and it was not: the
		// try is a bad one (the server rests again, and nothing is recorded about its control inbox).
		logged.WithField("error", err.Error()).Warn("Email validation could not record the control inbox's answer after a rest: the try is a bad one")
		answer = domain.EmailValidationRestAnswerNone
		bad, applied, err = w.asked(vc).RestTried(ctx, workspaceID, readUntil, answer, w.now())
	}
	switch {
	case err != nil:
		logged.WithField("error", err.Error()).Warn("Email validation could not write the end of the question after the rest of its server")
	case !applied:
		// Another process ended or moved this rest while the question was asked: its result stands, this one changes nothing.
	case answer == domain.EmailValidationRestAnswerGood:
		logged.Info("Email validation: port 25 of the checker answered the control inbox in time after its rest: it goes on")
		if gate.RestBadTries == 0 && gate.RestRowID != 0 {
			// F4: the first question after the rest was good: port 25 was fine, so the check that began the rest was this person's own. A rest that needed
			// more than one question was a real fault of port 25: nobody is charged for it.
			w.chargeRestRow(ctx, workspaceID, vc, gate.RestRowID, gate.RestRowTries)
		}
		return false
	case bad == domain.EmailValidationRestBadTriesLogged:
		logged.WithField("bad_tries", bad).Warn("Email validation: port 25 of the checker is still not good after its rest; it rests 5 minutes at a time and is tried again, without end")
	}
	w.restBegun.Store(true)
	return true
}

// restTry is the one question after a rest: the control inbox, in the server's own slot, by port 25. It says what the question came to (the answer
// RestTried writes with the end of the rest: good only for a safe answer within EmailValidationStallAfter, checked here BEFORE anything is recorded,
// not safe for any other answer, a safe one that was too slow included, none for no answer or an error on our side); asked says it was asked at all (no
// slot just now, and a gate that is busy, are not).
func (w *EmailValidationWorker) restTry(ctx context.Context, workspaceID string, vc *validationContext) (answer string, asked bool) {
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
		return domain.EmailValidationRestAnswerNone, true // an error on our side is a bad try
	}
	if !slot.Acquired {
		return "", false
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
		return "", false
	}
	if checkErr != nil {
		return domain.EmailValidationRestAnswerNone, true
	}
	if res.Outcome == reacher.OutcomeSafe && res.ProberTrouble == "" && took <= domain.EmailValidationStallAfter {
		return domain.EmailValidationRestAnswerGood, true
	}
	return domain.EmailValidationRestAnswerNotSafe, true
}

// chargeRestRow charges the person whose check began a rest that the first question after it proved a good one (port 25 answers the control inbox well)
// that check as one try (F4, G1): the same as a timeout of his check would have cost him with the checker proved good, so the retry policy ends him as
// no answer after his tries, and a check that is a stall never ends in anything else (never in "invalid" from a slow answer).
func (w *EmailValidationWorker) chargeRestRow(ctx context.Context, workspaceID string, vc *validationContext, rowID int64, tries int) {
	_, err := w.asked(vc).ChargeRestRow(ctx, workspaceID, rowID, tries, func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
		group, lane := row.ProviderGroup, row.Lane
		if group == "" {
			group = domain.EmailValidationGroupOther
		}
		w.noteNoAnswer(ctx, workspaceID, vc)
		stop := w.noteLaneCheck(ctx, workspaceID, vc, lane, row, false)
		if lane == domain.EmailValidationLaneMicrosoftMail {
			// As after any check of this lane without an answer: the control inbox is asked afresh before its next check.
			if err := w.repo.SetCanaryWanted(ctx, workspaceID, true); err != nil {
				return domain.EmailValidationDecision{}, err
			}
		}
		at := w.now()
		d := afterLaneRest(w.noAnswerDecision(vc.settings, row, group, lane, at, vc.day(at), "The checker gave no answer about this address"), stop)
		d.Server, d.Answered = w.serverID(), true
		return d, nil
	})
	if err != nil {
		w.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Warn("Email validation could not charge the check that began the rest of its server")
	}
}
