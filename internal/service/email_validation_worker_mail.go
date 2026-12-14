package service

import (
	"context"
	"crypto/rand"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/reacher"
)

// The mail-server lane of Microsoft (ms_mail): what is its own. Its stop and its slot are the lanes' (see
// probeLane, probePhysical); here are the "invalid" answers that wait for a good one, the rows decided without
// a check, and the mailbox that is asked again at the end of an import.

const (
	// emailValidationMailDrain is how many rows one pass decides without a check at most: they cost no slot and
	// no pace, but one pass is not to be taken up by thousands of them.
	emailValidationMailDrain = 50
)

// mailErrorText reads the text of a temporary error of Microsoft's mail server (an unknown with an error) for what it
// says. handled is true when the answer is decided here; false leaves it to the ordinary unknown, as any other
// unknown is.
//
//   - Microsoft's special answer (4.5.3 and the setting's words) is the special answer's: see mailSpecial.
//   - A refusal text (5.7., blocked, S3140, S3150, RP-00, rate limit, not inside the special answer) is not about
//     the mailbox: the row keeps its tries and its place, nothing about it is decided and no try is used, and the
//     lane rests at once by the same rests as after any stop. The text is never logged or stored.
func (w *EmailValidationWorker) mailErrorText(ctx context.Context, workspaceID string, vc *validationContext, row domain.EmailValidationClaimedRow, group string, res reacher.Result, askedAt time.Time, release func(bool)) (domain.EmailValidationDecision, bool, error) {
	settings := vc.settings
	if settings.SpecialAnswerShaped(res.ErrorText) {
		return w.mailSpecial(ctx, workspaceID, vc, row, group, res, askedAt)
	}
	marker := domain.EmailValidationRefusalMarkerIn(res.ErrorText)
	if marker == "" {
		return domain.EmailValidationDecision{}, false, nil
	}
	release(false)
	if err := w.stopMailLaneRefused(ctx, workspaceID, vc, marker); err != nil {
		return domain.EmailValidationDecision{}, true, err
	}
	return domain.EmailValidationDecision{LastError: "Microsoft's mail server refused this check; it is asked again after the lane's rest"}, true, nil
}

// stopMailLaneRefused rests the mail-server lane at once because its server refused a check in words that are not about a
// mailbox (marker is the refusal text's marker, which is all that is logged): the same rests as after any stop, and the
// "invalid" answers that wait are ordinary again. The text itself is never logged or stored.
func (w *EmailValidationWorker) stopMailLaneRefused(ctx context.Context, workspaceID string, vc *validationContext, marker string) error {
	settings := vc.settings
	stop, err := w.asked(vc).StopLane(ctx, workspaceID, domain.EmailValidationLaneMicrosoftMail, w.now(), domain.EmailValidationMailStopRefused, settings.MailRestsOf())
	if err != nil {
		return err
	}
	if stop.Stopped {
		w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).WithField("marker", marker).Error(
			"Email validation stopped the Microsoft mail-server lane: its mail server refused a check in words that are not about the mailbox; it rests " +
				strconv.Itoa(stop.RestHours) + " hours and goes on by itself at " + stop.RestUntil.UTC().Format(time.RFC3339) + rejectedBeforeSaid(stop.RejectedBefore))
	}
	return nil
}

// mailInvalid is what an "invalid" answer of the mail-server lane comes to: no reject and no try used. The row
// waits undecided, keeping its tries and its place, marked so that nobody claims it, until a good answer of the
// lane confirms it (mailConfirm) or 24 hours pass (releaseWaiting). The sixth "invalid" in a row without a good
// answer between them is the last: none of them is ever confirmed, the lane rests as after a stop, with a reason of its
// own, and when the rest is over each is a second check, behind the first ones (the second time it ends in doubt).
// Before it comes to that a mailbox that passed before is asked (mailProof).
func (w *EmailValidationWorker) mailInvalid(ctx context.Context, workspaceID string, settings *domain.EmailValidationSettings, row domain.EmailValidationClaimedRow, group, day string, at time.Time) (domain.EmailValidationDecision, error) {
	limit := settings.MailRefusalsInARowOf()
	// The read before the decision; the write (the streak, and the stop when this is the refusal that reaches the limit) rides with the row's
	// own write in ONE transaction (see EmailValidationDecisionRefusal), so a count never runs ahead of its row: a refusal stored by a worker
	// killed before its row was committed would make a stop out of nobody (a real case of the day-1 script, 13 Dec).
	result, err := w.repo.ReadMailInvalid(ctx, workspaceID, at, limit, settings.MailRestsOf())
	if err != nil {
		return domain.EmailValidationDecision{}, err
	}
	d := domain.EmailValidationDecision{
		State: domain.EmailValidationRowWaiting, Attempts: row.Attempts, Doubts: row.Doubts,
		ProviderGroup: group, Lane: domain.EmailValidationLaneMicrosoftMail,
		// The answer's own moment and day: the refusal's write (and the stop it may make) rides with
		// this decision, and both need them.
		CheckedAt: at, Day: day,
	}
	if result.Released {
		// It came in while the lane rests: an ordinary waiting row, the tries kept. The second check of a person who was
		// refused once is again a second check with the first refusal remembered (that was confirmed and stays true), behind
		// the rest like the others.
		if row.ReasonCode == domain.EmailValidationReasonMSInvalidOnce {
			retryAt := at
			if !result.RestUntil.IsZero() {
				retryAt = result.RestUntil.Add(domain.EmailValidationLaneRetryAfterRest)
			}
			d.State, d.ReasonCode, d.RetryAt = domain.EmailValidationRowRetry, domain.EmailValidationReasonMSInvalidOnce, &retryAt
			return d, nil
		}
		d.ClearReasonCode = true
		return d, nil
	}
	until := at.Add(domain.EmailValidationMailInvalidWait)
	if result.Stopped {
		// The line itself is written only after the transaction has committed (logStopIfItHappened): a stop lost with its transaction
		// is never announced.
		w.stopToLog = true
		until = result.RestUntil
	}
	d.Refusal = &domain.EmailValidationDecisionRefusal{Limit: limit, Rests: settings.MailRestsOf()}
	d.ReasonCode, d.RetryAt = domain.EmailValidationReasonMSInvalidWaiting, &until
	if row.ReasonCode == domain.EmailValidationReasonMSInvalidOnce {
		// The second check of a person who was refused once says "invalid" again: the second round of the wait.
		d.ReasonCode = domain.EmailValidationReasonMSInvalidWaitingAgain
	}
	return d, nil
}

// logMailRefusals logs that refusals in a row stopped the mail-server lane, and how many different people they came from: a spell that kept
// asking the same few is not read as a wide one. No address.
func (w *EmailValidationWorker) logMailRefusals(workspaceID string, refusals, hours int, until time.Time, rejectedBefore, refusalPeople int) {
	w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).Error(
		"Email validation stopped the Microsoft mail-server lane: " + domain.EmailValidationMailStopRefusalsText(refusals) +
			" from " + strconv.Itoa(refusalPeople) + " people; none of them counts, nobody is rejected, it rests " + strconv.Itoa(hours) + " hours and goes on by itself at " + until.UTC().Format(time.RFC3339) +
			rejectedBeforeSaid(rejectedBefore))
}

// rejectedBeforeSaid is the end of a log line of a proven spell of refusals that says how many people were rejected on a second confirmation in
// the 12 hours before it ("" when none were). No address is in it.
func rejectedBeforeSaid(n int) string {
	if n <= 0 {
		return ""
	}
	return "; " + strconv.Itoa(n) + " people were rejected on a second confirmation in the 12 hours before; look at them"
}

// mailConfirm is what a good answer of the mail-server lane does: every "invalid" answer that waits for one is
// confirmed, the rows become due at once and are decided without being asked again (decideConfirmed). askedAt is when
// the check with the good answer began: an "invalid" that came in after it waits for the next one.
func (w *EmailValidationWorker) mailConfirm(ctx context.Context, workspaceID string, vc *validationContext, askedAt time.Time) {
	if _, err := w.asked(vc).ConfirmMailInvalid(ctx, workspaceID, askedAt); err != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not confirm the answers that wait for a good one")
	}
}

// mailHousekeeping decides the rows of the mail-server lane that need no check of their own: the ones whose "invalid"
// answer was confirmed by a good answer since, through the whole trust guard as for any "invalid" (the control
// inbox, our IP on the block list, the brake), and the ones that waited 24 hours for a confirmation that did not
// come. Both go through ProcessNextProbe and so through the same decision as any check, which keeps the job's counters
// right. Neither takes a slot or a pace. Nothing is decided while Microsoft is paused or switched off, nor while a
// fault stops the worker.
func (w *EmailValidationWorker) mailHousekeeping(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate, logged logger.Logger) {
	if gate.BlockedReason != "" || switchedOff(vc.settings, domain.EmailValidationGroupMicrosoft) {
		return
	}
	for _, step := range []struct {
		lane   string
		decide func(domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error)
	}{
		{domain.EmailValidationLaneMailConfirmed, func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
			return w.decideConfirmed(ctx, workspaceID, vc, row)
		}},
		{domain.EmailValidationLaneMailReleased, func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
			return w.releaseWaiting(vc, row), nil
		}},
	} {
		for i := 0; i < emailValidationMailDrain; i++ {
			undecided := false
			found, err := w.repo.ProcessNextProbe(ctx, workspaceID, w.now(), step.lane, nil, func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
				d, err := step.decide(row)
				undecided = d.State == ""
				if !undecided {
					// G7: the row is this server's own (only its own rows are claimed here), and the decision says so: a final "no" is counted in this server's
					// day (noes, with the provider), as one decided by a check of the server is. It is no answer of a check, so no answer is counted.
					d.Server = w.serverID()
				}
				return d, err
			})
			if err != nil {
				logged.WithField("error", err.Error()).Error("Email validation probe step failed")
				return
			}
			if !found || undecided {
				// None left, or the guard holds this one back (and the next would meet the same): the next pass again.
				break
			}
		}
	}
}

// decideConfirmed decides a row whose "invalid" answer a later good answer confirmed, without asking again.
//
// Nobody is rejected on one refusal: a spell of refusals shorter than five checks can't be seen (it never makes five in a
// row), so the FIRST time a good answer confirms a row it is not rejected but becomes a second check, due
// the setting ask_again_hours (12 hours without one) later, with its tries kept and the fact remembered on the row (ms_invalid_once).
// What the second check says is decided by probeRow: "invalid" again is the second round of the wait (mailInvalid:
// ms_invalid_waiting_again), anything else decides the row on that answer and the memory is gone. The SECOND time a good
// answer confirms it (ms_invalid_confirmed_again) it is rejected, through the whole trust guard as any "invalid" is - rejected
// as invalid, or whatever the guard says (the row waits, owed a control check, held back by a listed IP or by the brake).
// Its check was the try it was asked with.
//
// Why a row cannot go round for ever: the second round has no third. It ends in a reject when a good answer confirms it;
// when none does it ends after 24 hours (releaseWaiting: one try used, the second time in doubt); any answer that is not
// "invalid" decides the row. A first refusal that WAS confirmed is true through a stop by silence, a stop by the made-up
// control at hotmail.com, a pause, a start by hand and the end of a rest: they do not forget it (only a move to another lane does:
// the browser decides there by its own answer alone, and when the row comes back it is an ordinary row). The exception is a stop
// that proves a spell of refusals (refusals in a row, a refusal text) or the first refusal of the mailbox that proves the lane (which does it at
// that moment, not only at the stop): the confirmations made less than ask_again_hours before it, whose second check is not due yet, may have
// been made inside that spell, so the note is taken back (takeBackYoungNotes: the row stays a second check with its tries, and a refusal it
// gets is the first again); a first confirmation that is no note yet (a paused job, a held worker) is an ordinary waiting row again; a note
// that was due already is from before the spell and stays. A second confirmation that is not decided yet (ms_invalid_confirmed_again, a paused
// job or a held worker) is a second check again at that moment, with the first refusal remembered and due behind the rest (EmailValidationLaneRetryAfterRest
// after the moment when no rest follows): its first refusal is from before, but the second one and the good answer that confirmed it
// are from the spell, so nobody is rejected on them without another question. Only the answers that still wait for their
// confirmation are released: a first one is an ordinary waiting row, a second one is a second check again with the first
// refusal remembered. The tries are never forgotten. The people housekeeping had rejected as invalid in the 12 hours before a proven spell are
// counted and said (the log line of the stop, the status's rejected_before): they were rejected on a second confirmation that may have been the spell's.
func (w *EmailValidationWorker) decideConfirmed(ctx context.Context, workspaceID string, vc *validationContext, row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
	at := w.now()
	group := domain.EmailValidationGroupMicrosoft
	if row.ReasonCode != domain.EmailValidationReasonMSInvalidConfirmedAgain {
		retryAt := at.Add(vc.settings.MailAskAgainAfter())
		// The first refusal is confirmed: the note is made, and it remembers the server whose refusal it was (the row's own server: a
		// refusal is confirmed only by a good answer of the same server).
		return domain.EmailValidationDecision{
			State: domain.EmailValidationRowRetry, Attempts: row.Attempts, Doubts: row.Doubts, RetryAt: &retryAt,
			ProviderGroup: group, Lane: domain.EmailValidationLaneMicrosoftMail, ReasonCode: domain.EmailValidationReasonMSInvalidOnce,
			FirstServer: w.serverID(),
		}, nil
	}
	d := domain.EmailValidationDecision{
		Stage: domain.EmailValidationStageProbe, Attempts: row.Attempts + 1, CheckedAt: at, Day: vc.day(at),
		ProviderGroup: group, Lane: domain.EmailValidationLaneMicrosoftMail, Doubts: row.Doubts,
	}
	return w.invalidThroughGuard(ctx, workspaceID, vc, row, group, domain.EmailValidationLaneMicrosoftMail, d, at, "The mail server says this mailbox does not exist")
}

// releaseWaiting is what 24 hours of waiting for a confirmation that did not come comes to. The first time the row is
// an ordinary row again with one try used (a second check, behind the first ones); the second time it ends as in_doubt,
// like an "invalid" the brake never let through: never as invalid, which nobody could confirm. By default it is never
// added as not checked either, because cold emails go to checked people only; an owner who set
// microsoft_mail_server.unconfirmed to add_unchecked has chosen that, and the person is added without a check. A row of
// the second round (ms_invalid_waiting_again) keeps the memory of its first refusal through the release: it is a second
// check again, with that refusal remembered.
func (w *EmailValidationWorker) releaseWaiting(vc *validationContext, row domain.EmailValidationClaimedRow) domain.EmailValidationDecision {
	at := w.now()
	d := domain.EmailValidationDecision{
		Stage: domain.EmailValidationStageProbe, CheckedAt: at, Day: vc.day(at), ProviderGroup: domain.EmailValidationGroupMicrosoft,
		Lane: domain.EmailValidationLaneMicrosoftMail, Doubts: row.Doubts, Attempts: row.Attempts + 1, ClearReasonCode: true,
	}
	if row.Attempts == 0 {
		d.State, d.RetryAt = domain.EmailValidationRowRetry, &at
		if row.ReasonCode == domain.EmailValidationReasonMSInvalidWaitingAgain {
			// A second refusal that was never confirmed: the second check again, the first refusal (which was confirmed) remembered.
			d.ReasonCode, d.ClearReasonCode = domain.EmailValidationReasonMSInvalidOnce, false
		}
		d.Reason = "Microsoft's mail server's refusal could not be confirmed; it will be asked again later"
		return d
	}
	if vc.settings.MailUnconfirmedOf() == domain.EmailValidationUnconfirmedAddUnchecked {
		// The owner chose to add them: a person added without a check, as any other (unconfirmed: add_unchecked).
		d.State, d.Result, d.ReasonCode = passState(row.JobKind), domain.EmailValidationResultNotChecked, domain.EmailValidationReasonNotChecked
		d.Reason = domain.EmailValidationUnconfirmedAddedReason
		d.ClearReasonCode = false
		return d
	}
	d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, domain.EmailValidationReasonInDoubt, domain.EmailValidationUnconfirmedReason
	d.ClearReasonCode = false
	return d
}

// mailConfirmAsk is the end of an import: somebody waits for a confirmation and no other row of the mail-server lane
// is due, so nobody would ever ask. One mailbox that passed before (provenMailbox) is asked again, and a good answer
// confirms. At most once an hour; with none to ask, or with no good answer, the people wait their 24 hours and are
// ordinary waiting rows again; when that mailbox is refused, Microsoft refuses us and the lane rests (stopMailLaneRefusals). It takes a slot like any check, is no row and its answers count in no window and no figure.
func (w *EmailValidationWorker) mailConfirmAsk(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate, logged logger.Logger) error {
	now := w.now()
	// A first refusal of the mailbox that proves the lane waits for the next one's answer (MailProofPending): it is asked at once, whoever waits.
	if !gate.MailProofPending && gate.MailConfirmAskedAt != nil && now.Sub(*gate.MailConfirmAskedAt) < domain.EmailValidationMailConfirmEvery {
		return nil
	}
	if w.probeIPListed(ctx, workspaceID, vc, gate, now) {
		return nil // a listed IP should be quiet: nothing new is asked
	}
	waiting, err := w.repo.HasMailInvalidWaiting(ctx, workspaceID)
	if err != nil || (!waiting && !gate.MailProofPending) {
		return err
	}
	if gate.CanaryWanted {
		// Nobody is due, so no lane asks the control inbox that is owed after a check that was cut or failed: it comes
		// first here too, or a checker that is down for hours would be counted as a Microsoft that stays silent.
		if w.askCanary(ctx, workspaceID, vc) != controlSafe {
			return nil
		}
		if err := w.repo.SetCanaryWanted(ctx, workspaceID, false); err != nil {
			return err
		}
	}
	email, need, err := w.provenMailbox(ctx, workspaceID, vc, gate)
	switch {
	case err != nil:
		return err
	case email == "" && gate.MailProofPending:
		return w.stopMailLaneRefusals(ctx, workspaceID, vc) // the first one was refused and no other exists
	case email == "":
		return w.repo.SetMailConfirmAsked(ctx, workspaceID, now)
	case need != controlNone:
		return w.askControl(ctx, workspaceID, vc, need) // the hour's mark is left as it is
	}
	return w.askProof(ctx, workspaceID, vc, gate, email)
}

// mailProof asks a mailbox that passed before when one more "invalid" in a row would stop the lane: a good answer confirms
// the ones that wait (they are dead mailboxes, and the lane goes on), an "invalid" for a mailbox that exists shows that
// Microsoft refuses us, and the lane rests now. It says whether it took this turn of the lane. Without such a mailbox, and
// when it was asked since the newest "invalid" and told nothing, the next person is asked and the sixth in a row stops the lane.
func (w *EmailValidationWorker) mailProof(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate) (bool, error) {
	// B7: a proof that is owed again (it came back "risky, catch-all", C13) is looked at BEFORE the threshold of refusals: somebody waits for it (the
	// refusals in a row are people who wait), so it is asked before a new person is, whatever the number of refusals is. The minute between its askings
	// is the lane's not being ready (mailLaneReady), so when this is reached the minute is over.
	owed := !gate.MailProofPending && gate.MailInvalidStreak > 0 &&
		gate.ProofCatchAllCount(w.now()) > 0 && gate.ProofCatchAllCount(w.now()) < domain.EmailValidationMailProofCatchAllTries
	if !gate.MailProofPending && !owed {
		// With a first refusal pending the next mailbox is asked at once, whoever waits and whatever was asked since.
		if gate.MailInvalidStreak < vc.settings.MailRefusalsInARowOf()-1 {
			return false, nil
		}
		newest, err := w.repo.NewestMailInvalidAt(ctx, workspaceID)
		if err != nil || newest == nil {
			return false, err
		}
		if gate.MailConfirmAskedAt != nil && !newest.After(*gate.MailConfirmAskedAt) {
			return false, nil
		}
	}
	email, need, err := w.provenMailbox(ctx, workspaceID, vc, gate)
	if err != nil {
		return false, err
	}
	if email == "" {
		if gate.MailProofPending {
			return true, w.stopMailLaneRefusals(ctx, workspaceID, vc) // the first one was refused and no other exists
		}
		return false, nil
	}
	if need != controlNone {
		return true, w.askControl(ctx, workspaceID, vc, need)
	}
	return true, w.askProof(ctx, workspaceID, vc, gate, email)
}

// askProof asks the mailbox that proves the lane, and when it is refused asks the next newest one that passed (another address) before the lane
// is stopped: a mailbox that really died is no Microsoft that refuses us. The first refused one is remembered on the gate's row (not asked again
// as proof for 30 days if another exists) until a proof is good or the lane stops; NoteMailProofRefused takes the young notes back at that
// moment. The second refused too, or no second one to ask: the stop (stopMailLaneRefusals). A good answer of the second confirms nobody, for the first refusal may be the first sign of a spell: see
// releaseAfterProof. The next mailbox is asked in the same pass, unless it needs a made-up control first, which is asked now and the mailbox
// at the next pass (the first refusal stays pending).
func (w *EmailValidationWorker) askProof(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate, email string) error {
	refused, err := w.askProvenMailbox(ctx, workspaceID, vc, gate, email)
	if err != nil || !refused {
		return err
	}
	if gate.MailProofPending {
		// The second mailbox is refused too: Microsoft refuses us, and the people who wait are no dead mailboxes.
		return w.stopMailLaneRefusals(ctx, workspaceID, vc)
	}
	if err := w.asked(vc).NoteMailProofRefused(ctx, workspaceID, email, w.now()); err != nil {
		return err
	}
	now := w.now()
	gate.MailProofPending, gate.MailProofRefused, gate.MailProofRefusedAt = true, email, &now
	next, need, err := w.provenMailbox(ctx, workspaceID, vc, gate)
	switch {
	case err != nil:
		return err
	case next == "":
		return w.stopMailLaneRefusals(ctx, workspaceID, vc) // no second one to ask
	case need != controlNone:
		return w.askControl(ctx, workspaceID, vc, need)
	}
	refused, err = w.askProvenMailbox(ctx, workspaceID, vc, gate, next)
	if err != nil || !refused {
		return err
	}
	return w.stopMailLaneRefusals(ctx, workspaceID, vc)
}

// releaseAfterProof is what a good answer of the mailbox asked after the first one was refused comes to: the lane goes on, but nobody who waits
// is confirmed by it, for that first refusal may be the first sign of a spell of refusals (the day-1 script has the same rule). They are
// released as at a stop (a first refusal that waits is an ordinary waiting row, a second one a second check that keeps its note), the notes
// younger than ask_again_hours are taken back as at a stop for refusals (takeBackYoungNotes), and the next proof is a normal one: the refused
// mailbox is not asked again, so a mailbox that really died costs one extra round, once.
func (w *EmailValidationWorker) releaseAfterProof(ctx context.Context, workspaceID string, vc *validationContext) error {
	released, rejectedBefore, err := w.asked(vc).ReleaseMailInvalidAfterProof(ctx, workspaceID, w.now())
	if err != nil {
		return err
	}
	w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).WithField("released", released).Warn(
		"Email validation: the mailbox that passed before was refused as proof and the next one was answered; the lane goes on, but nobody who waits is confirmed by that answer: they are released as at a stop" +
			rejectedBeforeSaid(rejectedBefore))
	return nil
}

// stopMailLaneRefusals is what a mailbox that passed before and is refused now comes to: Microsoft refuses us, so the lane
// rests as after refusals in a row (the waiting ones are second checks after the rest): as many as the setting
// refusals_in_a_row says, and with the rests in force. The one place for both askings of that
// mailbox (mailProof, mailConfirmAsk): a refusal of it is an answer wherever it is asked.
func (w *EmailValidationWorker) stopMailLaneRefusals(ctx context.Context, workspaceID string, vc *validationContext) error {
	settings := vc.settings
	refusals := settings.MailRefusalsInARowOf()
	stop, err := w.asked(vc).StopLane(ctx, workspaceID, domain.EmailValidationLaneMicrosoftMail, w.now(), domain.EmailValidationMailStopRefusalsText(refusals), settings.MailRestsOf())
	if err == nil && stop.Stopped {
		w.logMailRefusals(workspaceID, refusals, stop.RestHours, stop.RestUntil, stop.RejectedBefore, stop.RefusalPeople)
	}
	return err
}

// controlKind is which of the two made-up controls has to be asked before an answer is read.
type controlKind int

const (
	// controlNone: no control is owed.
	controlNone controlKind = iota
	// controlSpecial: the made-up address at outlook.com, which guards Microsoft's special answer (askMailControl).
	controlSpecial
	// controlHotmail: the made-up address at hotmail.com, which guards a "safe" of hotmail.com, hotmail.fr and hotmail.nl (askHotmailControl).
	controlHotmail
)

// askControl asks the made-up control of the kind.
func (w *EmailValidationWorker) askControl(ctx context.Context, workspaceID string, vc *validationContext, kind controlKind) error {
	if kind == controlHotmail {
		return w.askHotmailControl(ctx, workspaceID, vc)
	}
	return w.askMailControl(ctx, workspaceID, vc)
}

// provenMailbox is the mailbox that is asked again to see whether Microsoft's server still answers us: the newest that
// passed as safe through the lane, in any job, and is still a contact nobody blocked ("" when there is none). The special answer of a mailbox at outlook.com is
// read as "safe" only while the made-up control is good and fresh, and a "safe" at hotmail.com, hotmail.fr or hotmail.nl only while the control
// at hotmail.com is, so need says which control has to be asked before it (the mailbox at the next pass: nobody else may be due who would
// ask it). While the special answer is distrusted or off nobody reads it, so the mailbox is the newest one at hotmail.com.
func (w *EmailValidationWorker) provenMailbox(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate) (email string, need controlKind, err error) {
	special := vc.settings.SpecialAnswerOn() && !gate.MailControl.Distrusted(vc.settings) && !gate.MailControl.Unreliable(vc.settings, w.now())
	// The mailbox that proves a server is read through the workspace's rows, not through this server's: it may be one that ANOTHER server passed. That is
	// meant, and it is no fault: a mailbox that exists and is refused by THIS server shows just that, that this server is refused (its checks are
	// not read, a refusal of the proof is its own first sign of a spell and goes the way of mail_proof_pending), whoever passed the mailbox before.
	// (NewestMailSafe and NewestHotmailSafe take no server in their filter for that reason.)
	newest := w.repo.NewestHotmailSafe
	if special {
		newest = w.repo.NewestMailSafe
	}
	// The mailbox that was refused as proof is not asked again as proof for 30 days if another exists; while its refusal is the first and the next
	// answer is pending, another one is asked in any case (and none: the stop).
	skip := ""
	if gate.MailProofRefused != "" && (gate.MailProofPending ||
		(gate.MailProofRefusedAt != nil && w.now().Sub(*gate.MailProofRefusedAt) < domain.EmailValidationMailProofRefusedFor)) {
		skip = gate.MailProofRefused
	}
	email, _, err = newest(ctx, workspaceID, skip)
	if err == nil && email == "" && skip != "" && !gate.MailProofPending {
		email, _, err = newest(ctx, workspaceID, "")
	}
	if err != nil {
		return "", controlNone, err
	}
	switch {
	case email == "":
	case domain.EmailValidationHotmailControlDomain(email) && gate.HotmailControl.Unreliable(vc.settings, w.now()):
		// Its control stays bad after a rest and a "safe" of it proves nothing: nobody is asked, and the control is not asked for it.
		return "", controlNone, nil
	case special && specialAnswerDomain(email) && !gate.MailControl.Fresh(vc.settings, w.now()):
		need = controlSpecial
	case domain.EmailValidationHotmailControlDomain(email) && !gate.HotmailControl.Fresh(vc.settings, w.now()):
		need = controlHotmail
	}
	return email, need, nil
}

// askProvenMailbox asks that mailbox and does what any answer of the lane does: a good one confirms the "invalid" answers
// that wait, a refusal text rests the lane, and no answer counts as one silent check; so does an answer that can't be read (the special
// answer's shape for a mailbox that is no reading of it, a "safe" at hotmail.com while its control is not good) while a first refusal is pending,
// and with none pending it counts nowhere. refused says that the server called it "invalid". No slot: nothing was asked and no time is kept.
func (w *EmailValidationWorker) askProvenMailbox(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate, email string) (refused bool, err error) {
	asked := w.now()
	res, state, err := w.askMail(ctx, workspaceID, vc, email, reacher.CheckKindKnownGood)
	if err != nil || state == mailNotAsked {
		return false, err
	}
	if state == mailAnswered && w.proofStaysOwed(gate, email, res) {
		// C13: neither a good answer nor a refusal. The proof is not done for this round (the mark of the hour is not set): it is asked again at the
		// lane's next turn, a minute later at the earliest, before the next person is asked, and no silent check is counted for it. The third such
		// answer in a row goes on as before the rule: the round's proof is done and the answer counts as the answer it was (a silent check).
		n, err := w.repo.NoteMailProofCatchAll(ctx, workspaceID, w.now())
		if err != nil {
			return false, err
		}
		if n < domain.EmailValidationMailProofCatchAllTries {
			w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).WithField("answers", n).Info(
				"Email validation: the mailbox that proves the lane came back risky with a catch-all server (Microsoft takes every address for a moment): the proof stays owed and is asked again a minute later, no silent check is counted")
			return false, nil
		}
	}
	if err := w.repo.SetMailConfirmAsked(ctx, workspaceID, w.now()); err != nil {
		return false, err
	}
	switch {
	case state == mailNoAnswer:
		return false, w.mailNoAnswerSilent(ctx, workspaceID, vc, email)
	case w.mailGoodAnswer(vc.settings, gate, email, res):
		if gate.MailProofPending {
			// The mailbox before it was refused: the lane goes on, but this answer confirms nobody (see releaseAfterProof).
			return false, w.releaseAfterProof(ctx, workspaceID, vc)
		}
		w.mailConfirm(ctx, workspaceID, vc, asked)
		return false, nil
	case res.Outcome == reacher.OutcomeSafe && res.ProberTrouble == "":
		// An answer, only not one that may be believed: the control at hotmail.com is not good and fresh, or it is a plain "safe" at another Microsoft
		// name (C9). With a first refusal pending it counts as
		// one silent check, or the proof would take every turn of the lane for ever; with none pending it counts nowhere.
		return false, w.mailSilentWhilePending(ctx, workspaceID, vc, gate, email)
	case res.Outcome == reacher.OutcomeInvalid && res.ProberTrouble == "" && !res.Skipped(), mailRefusalInDisguise(res):
		return true, nil
	case res.Outcome == reacher.OutcomeUnknown:
		if vc.settings.SpecialAnswerShaped(res.ErrorText) {
			// An answer, only not one that may be read: as above, one silent check while a first refusal is pending, nothing otherwise.
			return false, w.mailSilentWhilePending(ctx, workspaceID, vc, gate, email)
		}
		if marker := domain.EmailValidationRefusalMarkerIn(res.ErrorText); marker != "" {
			return false, w.stopMailLaneRefused(ctx, workspaceID, vc, marker)
		}
	}
	return false, w.mailSilent(ctx, workspaceID, vc, email)
}

// proofStaysOwed says the answer of the mailbox that proves the lane (asked when one more refusal would stop the lane, or to confirm those who wait) is
// neither a good answer nor a refusal, so the proof is still owed (C13): "risky" with a catch-all server, which Microsoft's mail server says for a
// moment for every address, and, as C9 reads it, a plain "safe" at a name other than the three hotmail names. While a first refusal is pending
// (MailProofPending) such an answer is what it was before the rule: one silent check.
func (w *EmailValidationWorker) proofStaysOwed(gate domain.EmailValidationGate, email string, res reacher.Result) bool {
	if gate.MailProofPending || res.ProberTrouble != "" || res.Skipped() {
		return false
	}
	switch res.Outcome {
	case reacher.OutcomeRisky:
		return hasSubReason(res, reacher.SubCatchAll)
	case reacher.OutcomeSafe:
		return !domain.EmailValidationHotmailControlDomain(email)
	}
	return false
}

// mailSilentWhilePending is what an answer of the mailbox that proves the lane that cannot be read does when it is no refusal and no good answer
// (an unknown with the special answer's shape for a mailbox that is no reading of it, a "safe" at hotmail.com while its control is not good): while
// a first refusal is pending it is one silent check like any answer that says nothing, so the pending proof ends in a stop for silence after the
// usual number instead of taking every turn of the lane for ever. With none pending it counts nowhere.
func (w *EmailValidationWorker) mailSilentWhilePending(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate, email string) error {
	if !gate.MailProofPending {
		return nil
	}
	return w.mailSilent(ctx, workspaceID, vc, email)
}

// mailAsk is how asking the checker through the mail lane's own slot ended.
type mailAsk int

const (
	// mailNotAsked: no slot was to be had just now, the checker's gate was full or the checker is down: nobody was asked.
	mailNotAsked mailAsk = iota
	// mailNoAnswer: the check was cut or failed (a timeout, a 5xx): nothing came of it.
	mailNoAnswer
	// mailAnswered: Microsoft's server answered, and the result is the reply.
	mailAnswered
)

// mailGoodAnswer says whether an answer of the mail-server lane shows that Microsoft's server still answers us: "safe", or the
// special answer, which counts only while it is read as "exists" (the setting is on, the address is of "others", the
// made-up control is good and fresh), as for a person. A "safe" at hotmail.com, hotmail.fr or hotmail.nl counts only while the made-up
// control at hotmail.com is good and fresh (see mailHotmailSafe). "Risky" never does: Microsoft's server also says "risky" for a made-up
// or a dead address (it accepts everything for a moment now and then: catch-all), and for a role name it refused.
func (w *EmailValidationWorker) mailGoodAnswer(settings *domain.EmailValidationSettings, gate domain.EmailValidationGate, email string, res reacher.Result) bool {
	if res.Outcome == reacher.OutcomeSafe {
		// Only at the three hotmail names, and only while their control is good and fresh. A plain "safe" anywhere else in this lane (outlook.com and the
		// other Microsoft names) proves nothing: that is the reading "this mail server accepts every address", and a real mailbox there answers with the
		// special answer (C9).
		return res.ProberTrouble == "" && domain.EmailValidationHotmailControlDomain(email) && gate.HotmailControl.Fresh(settings, w.now())
	}
	return w.specialAnswerReads(settings, gate, email, res)
}

// mailRefusalInDisguise says an answer "risky" of the mail-server lane is a refusal of the address that Reacher calls
// risky: it looks at a role name (info@, support@) before it looks at whether the address is deliverable, so a role name
// that Microsoft refused comes back "risky" with is_deliverable false. Without a catch-all server and without a full
// inbox (the other two things that make "risky" while not deliverable) nothing else is left, and it is handled exactly
// like "invalid" (mailInvalid): nobody is let through on it and nobody is rejected on it. Other lanes keep such an answer
// as it is: passed as risky, with the reason "role".
func mailRefusalInDisguise(res reacher.Result) bool {
	return res.Outcome == reacher.OutcomeRisky && res.ProberTrouble == "" && !res.Skipped() && !res.Deliverable &&
		!hasSubReason(res, reacher.SubCatchAll) && !hasSubReason(res, reacher.SubFullInbox)
}

// specialAnswerReads says whether this answer is Microsoft's special answer and is to be read as "exists": the method
// was smtp (the lane always is), the answer is unknown, its text has the special answer's shape, the address is of
// "others" (not hotmail.com), the setting is on, and the made-up control is good and fresh.
func (w *EmailValidationWorker) specialAnswerReads(settings *domain.EmailValidationSettings, gate domain.EmailValidationGate, email string, res reacher.Result) bool {
	return res.Outcome == reacher.OutcomeUnknown && settings.SpecialAnswerOn() && specialAnswerDomain(email) &&
		settings.SpecialAnswerShaped(res.ErrorText) && gate.MailControl.Fresh(settings, w.now()) && !gate.MailControl.Distrusted(settings)
}

// specialAnswerDomain says whether the address is one of "others": a Microsoft domain except hotmail.com.
func specialAnswerDomain(email string) bool {
	at := strings.LastIndex(email, "@")
	return at >= 0 && !strings.EqualFold(strings.TrimSpace(email[at+1:]), domain.EmailValidationHotmailDomain)
}

// askMail asks the checker about one address through the mail-server lane's slot, which is no row's: it takes the
// port-25 slot under the lane's pace key, is not counted against the day, and gives the slot back. kind is the X-Check-Kind
// of a control question (the caller knows what it asks: a known-good mailbox or a made-up address); a person is never asked here.
func (w *EmailValidationWorker) askMail(ctx context.Context, workspaceID string, vc *validationContext, email, kind string) (reacher.Result, mailAsk, error) {
	settings := vc.settings
	if w.restBegun.Load() {
		return reacher.Result{}, mailNotAsked, nil // R14: this server rests: nothing is asked of it, controls and proofs included
	}
	now := w.now()
	token := w.service.newToken()
	slot, err := w.repo.AcquireProbeSlot(ctx, workspaceID, domain.EmailValidationSlotRequest{
		Now: now, Lane: domain.EmailValidationLaneMicrosoftMail, LanePace: settings.MailLanePerMinuteOf(), Group: domain.EmailValidationPaceMicrosoftMail, GroupPace: settings.MailPaceOf(), GroupWindow: time.Minute,
		Lease: w.probeTimeout + emailValidationLeaseMargin, Day: vc.day(now), Token: token, DontCount: true,
	})
	if err != nil || !slot.Acquired {
		return reacher.Result{}, mailNotAsked, err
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
	res, err := client.CheckAs(ctx, email, reacher.SMTPMethods(), kind)
	var statusErr *reacher.StatusError
	if stalledCheck(w.now().Sub(started), err) && (w.noteStall(ctx, workspaceID, vc) || (err == nil && slowRefusal(domain.EmailValidationLaneMicrosoftMail, res))) {
		// R14: a check that was itself a stall of this server leaves nothing behind when the server rests because of it, and what it answered "invalid"
		// slowly is no refusal: nobody was asked, as far as the lane's counts go.
		return reacher.Result{}, mailNotAsked, nil
	}
	if errors.As(err, &statusErr) && statusErr.RateLimited() {
		wait := emailValidationRateLimitWait
		if statusErr.RetryAfter > 0 {
			wait = statusErr.RetryAfter
		}
		if holdErr := w.repo.HoldProbeSlot(ctx, workspaceID, token, w.now().Add(wait), false); holdErr == nil {
			held = true
		}
		return reacher.Result{}, mailNotAsked, nil
	}
	if errors.Is(err, reacher.ErrTimedOut) || (errors.As(err, &statusErr) && statusErr.Code >= 500) {
		// This one check was cut or failed: Microsoft may be silent, or the checker may be down.
		return reacher.Result{}, mailNoAnswer, nil
	}
	if err != nil {
		// The checker is down or refuses us (or used a method nobody chose): said in the status as for a person's check,
		// which is what stops the worker on a wrong method. It says nothing about Microsoft: nothing was asked.
		_, text, _ := classifyProbeError(err)
		if recordErr := w.repo.RecordProbeResult(ctx, workspaceID, w.now(), text); recordErr != nil {
			w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record a probe failure")
		}
		w.service.noteReachability(workspaceID, settings, false, text)
		_ = w.repo.ReleaseProbeSlot(ctx, workspaceID, token, false)
		held = true
		w.holdDown(ctx, workspaceID, vc, "")
		return reacher.Result{}, mailNotAsked, nil
	}
	return res, mailAnswered, nil
}

// mailControlAddress is a made-up address at the domain: 20 random letters and digits, starting with a letter. Nobody has it, so
// Microsoft has no home region to name for it. Both controls (outlook.com, hotmail.com) use the same maker of names.
func mailControlAddress(host string) string {
	const letters, alphabet = "abcdefghijklmnopqrstuvwxyz", "abcdefghijklmnopqrstuvwxyz0123456789"
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		panic("email validation: no randomness for the made-up control: " + err.Error())
	}
	out := make([]byte, 20)
	out[0] = letters[int(buf[0])%len(letters)]
	for i := 1; i < len(out); i++ {
		out[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(out) + "@" + host
}

// askMailControl asks Microsoft's mail server about a made-up address at outlook.com, to see that the special answer
// still means something. It takes a slot like any check (the lane's pace key), is no row, and its answers count in no
// window and no figure; it confirms nothing for the people who wait. What the made-up address may say:
//
//   - "invalid" from a mailbox that was really asked (not Skipped): good, and fresh for the next 50 checks of the lane and
//     12 hours. Microsoft says what it says of an address nobody has.
//   - the special answer: from then on that answer is read as unknown for everybody, until an owner switches
//     special_answer_exists off and on again; it is logged as an error without the address, and the status says so.
//   - "safe" and "risky" prove nothing (Microsoft accepts every address for a moment now and then, and a single "safe" for a
//     mailbox nobody has happens: 1 of 79 measured, so a control every 50 checks would meet one by chance in a larger import):
//     not good, not distrusted, still owed, asked again at the next slot, and counted as one silent check of the lane's window b (mailSilent) like an
//     answer that says nothing, so that it cannot go on for ever: the lane rests, and is marked as rested for this control. After
//     that rest, while no control was good in between, the same number of them do not stop the lane again but begin the state in
//     which the special answer is read as an unknown (mailControlSilent), for as long as a good control would be fresh.
//   - An unknown with a refusal text (5.7., blocked, S3140, S3150, RP-00, rate limit) rests the lane at once, as for a
//     person, and is no good control. Every other unknown, a timeout and a 5xx: not good, still owed, asked again at the
//     next slot, and counted as one silent check. No slot, or a checker that is down: nothing was asked and nothing is counted.
func (w *EmailValidationWorker) askMailControl(ctx context.Context, workspaceID string, vc *validationContext) error {
	res, state, err := w.askMail(ctx, workspaceID, vc, mailControlAddress(domain.EmailValidationOutlookDomain), reacher.CheckKindMadeUp)
	if err != nil {
		return err
	}
	switch state {
	case mailNotAsked:
		return nil
	case mailNoAnswer:
		return w.mailNoAnswerSilent(ctx, workspaceID, vc, mailControlDomainAddress)
	}
	at := w.now()
	switch {
	case res.Outcome == reacher.OutcomeUnknown && vc.settings.SpecialAnswerShaped(res.ErrorText):
		w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).Error(
			"Email validation: Microsoft's special answer came back for a made-up address, so it says nothing about a mailbox: it is read as unknown for everybody until special_answer_exists is switched off and on again")
		return w.asked(vc).RecordMailControl(ctx, workspaceID, domain.EmailValidationControlDistrusted, at)
	case res.Outcome == reacher.OutcomeUnknown:
		if marker := domain.EmailValidationRefusalMarkerIn(res.ErrorText); marker != "" {
			return w.stopMailLaneRefused(ctx, workspaceID, vc, marker)
		}
		return w.mailSilent(ctx, workspaceID, vc, mailControlDomainAddress) // an unknown that says nothing about the made-up address
	case res.ProberTrouble != "", res.Skipped():
		return w.mailSilent(ctx, workspaceID, vc, mailControlDomainAddress) // the probe could not reach the server, or asked no mailbox
	case res.Outcome == reacher.OutcomeInvalid:
		special, _ := w.readingBegun(ctx, workspaceID, vc)
		if err := w.asked(vc).RecordMailControl(ctx, workspaceID, domain.EmailValidationControlGood, at); err != nil {
			return err
		}
		w.logReadingOver(workspaceID, special, false, "the control was refused, as it should be")
		return nil
	}
	// Risky, and anything else that proves nothing: asked again at the next slot, one silent check.
	return w.mailSilent(ctx, workspaceID, vc, mailControlDomainAddress)
}

// mailControlDomainAddress stands for the made-up control where only the domain counts.
const mailControlDomainAddress = "a@outlook.com"

// mailHotmailControlAddress stands for the made-up control at hotmail.com where only the domain counts.
const mailHotmailControlAddress = "a@" + domain.EmailValidationHotmailMadeUpDomain

// askHotmailControl asks Microsoft's mail server about a made-up address at hotmail.com (the same maker of names), to see that a
// "safe" at hotmail.com, hotmail.fr or hotmail.nl still means something: Reacher asks a random address itself and says "risky,
// catch-all" when the server takes it, but its rules skip that for these three domains, so when Microsoft accepts everything for a
// while every dead mailbox there comes back "safe". It takes a slot like any check (the lane's pace key), is no row, and its answers
// count in no window and no figure. What the made-up address may say:
//
//   - "invalid" from a mailbox that was really asked (not Skipped): good, fresh for the next 50 checks of the lane and 12 hours.
//   - "safe" or "risky": Microsoft takes it, so it is not good, and another made-up address is asked at the next slot; three of them in
//     a row stop the lane with a reason of its own (EmailValidationMailStopHotmailAccepts), which rests as after any stop. Nobody
//     was decided on it. Three in a row again after that rest, without a good control in between, do not stop the lane again: a "safe"
//     at the three domains is read as at any server that accepts every address (mailHotmailSafe) for as long as a good control would
//     be fresh, at most EmailValidationAcceptsAllPerDay people a day, and the control is asked again at the next answer that needs it.
//   - No answer (a timeout, a 5xx), an unknown that says nothing, a probe that could not reach the server or asked no mailbox: not
//     good, still owed, one silent check in the window of its domain (the control inbox first after a cut check). The first time such
//     silence stops the lane the lane is marked as rested for this control; after that rest as many of them as made it stop begin the
//     same reading instead of a stop (mailHotmailControlSilent, which shares its code with the control at outlook.com). An unknown whose
//     text is a refusal (5.7., blocked, S3140, S3150, RP-00, rate limit) rests the lane at once, as for a person.
func (w *EmailValidationWorker) askHotmailControl(ctx context.Context, workspaceID string, vc *validationContext) error {
	res, state, err := w.askMail(ctx, workspaceID, vc, mailControlAddress(domain.EmailValidationHotmailMadeUpDomain), reacher.CheckKindMadeUp)
	if err != nil {
		return err
	}
	switch state {
	case mailNotAsked:
		return nil
	case mailNoAnswer:
		return w.mailNoAnswerSilent(ctx, workspaceID, vc, mailHotmailControlAddress)
	}
	switch {
	case res.Outcome == reacher.OutcomeUnknown:
		if !vc.settings.SpecialAnswerShaped(res.ErrorText) {
			if marker := domain.EmailValidationRefusalMarkerIn(res.ErrorText); marker != "" {
				return w.stopMailLaneRefused(ctx, workspaceID, vc, marker)
			}
		}
		return w.mailSilent(ctx, workspaceID, vc, mailHotmailControlAddress)
	case res.ProberTrouble != "", res.Skipped():
		return w.mailSilent(ctx, workspaceID, vc, mailHotmailControlAddress)
	case res.Outcome == reacher.OutcomeInvalid:
		_, hotmail := w.readingBegun(ctx, workspaceID, vc)
		if err := w.asked(vc).RecordHotmailControlGood(ctx, workspaceID, w.now()); err != nil {
			return err
		}
		w.logReadingOver(workspaceID, false, hotmail, "the control was refused, as it should be")
		return nil
	case res.Outcome == reacher.OutcomeSafe, res.Outcome == reacher.OutcomeRisky:
		accepted, err := w.repo.NoteHotmailControlAccepted(ctx, workspaceID, w.now(), domain.EmailValidationHotmailAcceptedInARow, vc.settings.MailRestsOf())
		if err != nil {
			return err
		}
		if accepted.Began {
			w.logHotmailReadingBegun(ctx, workspaceID, vc, "Microsoft took made-up addresses at hotmail.com again after the lane's rest")
		}
		if accepted.Stopped {
			w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).Error(
				"Email validation stopped the Microsoft mail-server lane: " + domain.EmailValidationMailStopHotmailAccepts +
					"; nobody was decided on it, it rests " + strconv.Itoa(accepted.RestHours) + " hours and goes on by itself at " + accepted.RestUntil.UTC().Format(time.RFC3339))
		}
		return nil
	}
	return w.mailSilent(ctx, workspaceID, vc, mailHotmailControlAddress)
}

// mailHotmailSafe is a "safe" of the mail-server lane at hotmail.com, hotmail.fr or hotmail.nl. It is believed (the person passes,
// the waiting refusals are confirmed, the count of refusals starts over) only while the made-up control at hotmail.com is good and
// fresh. While it is not, the person is not decided and loses no try: the row keeps its place, and the control is asked at the next
// slot, as the special answer waits for its control. handled is false when the control is good and fresh: the answer is read as
// any "safe" is. A refusal needs no control and never gets here.
//
// The exception is a control that stays bad after the lane rested for it (NoteHotmailControlAccepted): the people would wait for ever,
// the lane would rest again and again. While that holds (acceptsAll) nobody waits: the answer is handled false and read as a "safe"
// at any server that accepts every address is (passed as risky, accepts_all), and it confirms nobody, starts no count over and
// proves nothing (probeRow). That reading passes at most EmailValidationAcceptsAllPerDay people a day (the day of the gate), or a whole
// import could pass like that: the person beyond it is not decided (handled, no try used, her place kept) and the lane rests as the first
// time, with the reason of the first stop.
func (w *EmailValidationWorker) mailHotmailSafe(ctx context.Context, workspaceID string, vc *validationContext) (d domain.EmailValidationDecision, handled, acceptsAll bool, err error) {
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(w.now()))
	if err != nil {
		return domain.EmailValidationDecision{}, true, false, err
	}
	if gate.HotmailControl.Fresh(vc.settings, w.now()) {
		return domain.EmailValidationDecision{}, false, false, nil
	}
	if gate.HotmailControl.Unreliable(vc.settings, w.now()) {
		// Read as at a server that accepts every address, which passes the person as risky: at most EmailValidationAcceptsAllPerDay a day.
		// Beyond that she is not decided and keeps her try and her place, and the lane rests as the first time.
		pass, err := w.repo.PassAcceptsAll(ctx, workspaceID, w.now(), vc.day(w.now()), domain.EmailValidationAcceptsAllPerDay, vc.settings.MailRestsOf())
		if err != nil {
			return domain.EmailValidationDecision{}, true, false, err
		}
		if pass.Stopped {
			w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).WithField("passed_today", pass.Passed).Error(
				"Email validation stopped the Microsoft mail-server lane: " + domain.EmailValidationMailStopHotmailAccepts +
					"; " + strconv.Itoa(pass.Passed) + " people were passed today by the reading that accepts every address, which is all it passes in a day; nobody was decided on it, it rests " +
					strconv.Itoa(pass.RestHours) + " hours at least, not before the day's count starts anew at 00:00 UTC, and goes on by itself at " + pass.RestUntil.UTC().Format(time.RFC3339))
		}
		if !pass.Allowed {
			return domain.EmailValidationDecision{LastError: "waiting for the next day: the people passed because Microsoft accepts every address at hotmail.com are limited to " +
				strconv.Itoa(domain.EmailValidationAcceptsAllPerDay) + " a day"}, true, false, nil
		}
		return domain.EmailValidationDecision{}, false, true, nil
	}
	if err := w.repo.SetHotmailControlWanted(ctx, workspaceID, true); err != nil {
		return domain.EmailValidationDecision{}, true, false, err
	}
	return domain.EmailValidationDecision{LastError: "waiting for the control of Microsoft's answers at hotmail.com"}, true, false, nil
}

// readingBegun says which of the two made-up controls had begun to have its answers read for what they are worth (the special
// answer as an unknown, a safe at hotmail.com as at a server that accepts every address): what a good control, a pause and a start by
// hand end.
func (w *EmailValidationWorker) readingBegun(ctx context.Context, workspaceID string, vc *validationContext) (special, hotmail bool) {
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(w.now()))
	if err != nil {
		return false, false
	}
	return gate.MailControl.UnreliableAt != nil, gate.HotmailControl.UnreliableAt != nil
}

// mailNoAnswerSilent is a check of the lane that is no row's and was cut or failed (a timeout, a 5xx). That may be the
// checker's own trouble: the control inbox is owed and comes before the next check. When it does not answer safe the lane
// waits and no other silence is counted, so a checker that is down is never taken for a Microsoft that stays silent.
func (w *EmailValidationWorker) mailNoAnswerSilent(ctx context.Context, workspaceID string, vc *validationContext, email string) error {
	if err := w.repo.SetCanaryWanted(ctx, workspaceID, true); err != nil {
		return err
	}
	return w.mailSilent(ctx, workspaceID, vc, email)
}

// mailSilent counts a check of the lane that is no row's (the made-up control, the mailbox that passed before) and got no
// answer about a mailbox (a timeout, a 5xx, an unknown that says nothing) as one silent check in the window of its domain,
// so that a Microsoft that stays silent stops the lane and rests it like any silent lane, instead of being asked the same
// at every slot for ever while nobody else is. Its answers count nowhere: only this one, which is no answer, does.
func (w *EmailValidationWorker) mailSilent(ctx context.Context, workspaceID string, vc *validationContext, email string) error {
	lane := domain.EmailValidationLaneMicrosoftMail
	switch email {
	case mailControlDomainAddress:
		return w.mailControlSilent(ctx, workspaceID, vc)
	case mailHotmailControlAddress:
		return w.mailHotmailControlSilent(ctx, workspaceID, vc)
	}
	res, err := w.repo.RecordLaneCheck(ctx, workspaceID, lane, domain.EmailValidationLaneWindowOf(email), w.now(), false, false, vc.settings.StopLimitsOf(lane))
	if err != nil {
		return err
	}
	w.logLaneStopped(workspaceID, lane, res)
	return nil
}

// controlSilence is what differs between the two made-up controls when one of them gets no good answer (a silence, an unknown, a "risky"
// at outlook.com): the window the answer counts in, the repository's three calls for it, and what is logged when the reading begins. The
// code of mailControlSilence is one for both; their texts stay apart.
type controlSilence struct {
	window string
	// note counts it once the lane rested for the control; rested marks the lane as rested for it.
	note   func(ctx context.Context, workspaceID string, at time.Time, limit int) (domain.EmailValidationControlFailed, error)
	rested func(ctx context.Context, workspaceID string) error
	// began says in a log line that the reading began.
	began func(ctx context.Context, workspaceID string, vc *validationContext)
}

// mailControlSilence counts a silent, unknown or "risky" answer of a made-up control. The first time it counts in the lane's window like any
// silent check, and when that stops the lane the lane is marked as rested for the control. After that rest, while the control was not good in
// between, it does not stop the lane again: the same number of them as made it stop before (more than the window's limit) begin the state in
// which the answers that need the control are read for what they are worth, for as long as a good control would be fresh (the checks and the
// age of EmailValidationMailControlEvery and EmailValidationMailControlMaxAge); they count there and not in the window.
func (w *EmailValidationWorker) mailControlSilence(ctx context.Context, workspaceID string, vc *validationContext, c controlSilence) error {
	lane := domain.EmailValidationLaneMicrosoftMail
	limits := vc.settings.StopLimitsOf(lane)
	limit := limits.A + 1
	if c.window == domain.EmailValidationLaneWindowB {
		limit = limits.B + 1
	}
	failed, err := c.note(ctx, workspaceID, w.now(), limit)
	if err != nil {
		return err
	}
	if failed.Counted {
		if failed.Began {
			c.began(ctx, workspaceID, vc)
		}
		return nil
	}
	res, err := w.repo.RecordLaneCheck(ctx, workspaceID, lane, c.window, w.now(), false, false, limits)
	if err != nil {
		return err
	}
	w.logLaneStopped(workspaceID, lane, res)
	if res.Stopped {
		// The control's own answers stopped the lane: it is not stopped for them a second time before a good one was seen.
		return c.rested(ctx, workspaceID)
	}
	return nil
}

// mailControlSilent is a silent or "risky" answer of the made-up control at outlook.com (see mailControlSilence); in the window b, like its domain.
func (w *EmailValidationWorker) mailControlSilent(ctx context.Context, workspaceID string, vc *validationContext) error {
	return w.mailControlSilence(ctx, workspaceID, vc, controlSilence{
		window: domain.EmailValidationLaneWindowB, note: w.repo.NoteMailControlFailed, rested: w.repo.SetMailControlRested,
		began: func(_ context.Context, workspaceID string, _ *validationContext) {
			w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).Warn(
				"Email validation: the made-up control at outlook.com got no good answer again after the lane's rest, so Microsoft's special answer is read as an unknown, as when the setting is off, until a control is good; the lane is not stopped again")
		},
	})
}

// mailHotmailControlSilent is a silent or unknown answer of the made-up control at hotmail.com (see mailControlSilence); in the window a, like its
// domain. The accepted ones (safe, risky) are counted apart in a row (NoteHotmailControlAccepted), and either begins the same reading.
func (w *EmailValidationWorker) mailHotmailControlSilent(ctx context.Context, workspaceID string, vc *validationContext) error {
	return w.mailControlSilence(ctx, workspaceID, vc, controlSilence{
		window: domain.EmailValidationLaneWindowA, note: w.repo.NoteHotmailControlFailed, rested: w.repo.SetHotmailControlRested,
		began: func(ctx context.Context, workspaceID string, vc *validationContext) {
			w.logHotmailReadingBegun(ctx, workspaceID, vc, "the made-up control at hotmail.com got no answer, or none that is good, again after the lane's rest")
		},
	})
}

// logHotmailReadingBegun says, every time the reading "Microsoft accepts every address at hotmail.com" begins or begins again, how many people
// were passed by it today (at most EmailValidationAcceptsAllPerDay a day are). why says what made it begin.
func (w *EmailValidationWorker) logHotmailReadingBegun(ctx context.Context, workspaceID string, vc *validationContext, why string) {
	passed := 0
	if gate, err := w.repo.GateState(ctx, workspaceID, vc.day(w.now())); err == nil {
		passed = gate.AcceptsAllPassedOn(vc.day(w.now()))
	}
	w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).WithField("passed_today", passed).Warn(
		"Email validation: " + why + ", so Microsoft accepts every address at hotmail.com: a safe at hotmail.com, hotmail.fr and hotmail.nl is read as at any server that accepts every address (risky, accepts_all) until a control is refused, and the lane is not stopped again; at most " +
			strconv.Itoa(domain.EmailValidationAcceptsAllPerDay) + " people a day are passed so, " + strconv.Itoa(passed) + " today")
}

// logReadingOver says once that the answers that need a made-up control are no longer read for what they are worth because it stays
// bad after a rest (the counterpart of the lines that say it began): a good control, a pause, a start by hand. special and hotmail say
// which of the two controls had begun it, why says what ended it.
func (w *EmailValidationWorker) logReadingOver(workspaceID string, special, hotmail bool, why string) {
	lane := domain.EmailValidationLaneMicrosoftMail
	if special {
		w.logger.WithField("workspace_id", workspaceID).WithField("lane", lane).Info(
			"Email validation: Microsoft's special answer is no longer read as an unknown because its control stayed bad: " + why + "; one rest comes first again")
	}
	if hotmail {
		w.logger.WithField("workspace_id", workspaceID).WithField("lane", lane).Info(
			"Email validation: a safe at hotmail.com, hotmail.fr and hotmail.nl is no longer read as at a server that accepts every address: " + why + "; one rest comes first again")
	}
}

// mailSpecial is Microsoft's special answer on an address (an unknown whose text has its shape). It is read as
// "exists" only when the setting is on, the address is of "others" and the made-up control is good and fresh: then the
// outcome is a "safe" answer of Microsoft with the reason code ms_region, which counts as an answer for the stop and
// as a good answer for the people who wait. While the control is not fresh the person is not decided and loses no
// try: the row keeps its place, and the control is asked at the next slot. In every other case it is an unknown like
// any other (handled false), the same text.
func (w *EmailValidationWorker) mailSpecial(ctx context.Context, workspaceID string, vc *validationContext, row domain.EmailValidationClaimedRow, group string, res reacher.Result, askedAt time.Time) (domain.EmailValidationDecision, bool, error) {
	settings := vc.settings
	if !settings.SpecialAnswerOn() || !specialAnswerDomain(row.Email) {
		return domain.EmailValidationDecision{}, false, nil
	}
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(w.now()))
	if err != nil {
		return domain.EmailValidationDecision{}, true, err
	}
	if gate.MailControl.Distrusted(settings) || gate.MailControl.Unreliable(settings, w.now()) {
		// Distrusted, or its control stays bad after the lane rested for it (NoteMailControlFailed): an unknown like any other, so the
		// person's try is used and the group's unknown policy ends it, and nobody waits for ever.
		return domain.EmailValidationDecision{}, false, nil
	}
	if !w.specialAnswerReads(settings, gate, row.Email, res) {
		// Not decided, no try lost: the control is asked at the next slot, like the control inbox that is owed.
		if err := w.repo.SetMailControlWanted(ctx, workspaceID, true); err != nil {
			return domain.EmailValidationDecision{}, true, err
		}
		return domain.EmailValidationDecision{LastError: "waiting for the control of Microsoft's special answer"}, true, nil
	}
	if err := w.repo.NoteAnswered(ctx, workspaceID, w.now()); err != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not reset the no-answer streak")
	}
	w.noteLaneCheck(ctx, workspaceID, vc, domain.EmailValidationLaneMicrosoftMail, row, true)
	w.mailConfirm(ctx, workspaceID, vc, askedAt)
	at := w.now()
	d := domain.EmailValidationDecision{
		Stage: domain.EmailValidationStageProbe, Detail: res.Detail(), Attempts: row.Attempts + 1, CheckedAt: at, Day: vc.day(at),
		ProviderGroup: group, Lane: domain.EmailValidationLaneMicrosoftMail, Doubts: row.Doubts,
	}
	if !settings.SafeProvesMailboxOf(group) {
		d.State, d.Result = passState(row.JobKind), domain.EmailValidationResultRisky
		d.ReasonCode, d.Reason = domain.EmailValidationReasonMSRegion, "Microsoft's mail server gave its special answer, and this setting does not take a safe answer as proof"
		return d, true, nil
	}
	d.State, d.Result, d.ReasonCode = passState(row.JobKind), domain.EmailValidationResultSafe, domain.EmailValidationReasonMSRegion
	d.Reason = "Microsoft's mail server gave its special answer for a mailbox that exists"
	return d, true, nil
}
