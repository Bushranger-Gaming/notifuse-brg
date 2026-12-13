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
func (w *EmailValidationWorker) mailErrorText(ctx context.Context, workspaceID string, vc *validationContext, row domain.EmailValidationClaimedRow, group string, res reacher.Result, release func(bool)) (domain.EmailValidationDecision, bool, error) {
	settings := vc.settings
	if settings.SpecialAnswerShaped(res.ErrorText) {
		return w.mailSpecial(ctx, workspaceID, vc, row, group, res)
	}
	marker := domain.EmailValidationRefusalMarkerIn(res.ErrorText)
	if marker == "" {
		return domain.EmailValidationDecision{}, false, nil
	}
	release(false)
	if err := w.stopMailLaneRefused(ctx, workspaceID, marker); err != nil {
		return domain.EmailValidationDecision{}, true, err
	}
	return domain.EmailValidationDecision{LastError: "Microsoft's mail server refused this check; it is asked again after the lane's rest"}, true, nil
}

// stopMailLaneRefused rests the mail-server lane at once because its server refused a check in words that are not about a
// mailbox (marker is the refusal text's marker, which is all that is logged): the same rests as after any stop, and the
// "invalid" answers that wait are ordinary again. The text itself is never logged or stored.
func (w *EmailValidationWorker) stopMailLaneRefused(ctx context.Context, workspaceID, marker string) error {
	stop, err := w.repo.StopLane(ctx, workspaceID, domain.EmailValidationLaneMicrosoftMail, w.now(), domain.EmailValidationMailStopRefused)
	if err != nil {
		return err
	}
	if stop.Stopped {
		w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).WithField("marker", marker).Error(
			"Email validation stopped the Microsoft mail-server lane: its mail server refused a check in words that are not about the mailbox; it rests " +
				strconv.Itoa(stop.RestHours) + " hours and goes on by itself at " + stop.RestUntil.UTC().Format(time.RFC3339))
	}
	return nil
}

// mailInvalid is what an "invalid" answer of the mail-server lane comes to: no reject and no try used. The row
// waits undecided, keeping its tries and its place, marked so that nobody claims it, until a good answer of the
// lane confirms it (mailConfirm) or 24 hours pass (releaseWaiting). The sixth "invalid" in a row without a good
// answer between them counts for nobody: the rows that wait become ordinary waiting rows again and the lane rests
// as after a stop, with a reason of its own.
func (w *EmailValidationWorker) mailInvalid(ctx context.Context, workspaceID string, row domain.EmailValidationClaimedRow, group string, at time.Time) (domain.EmailValidationDecision, error) {
	result, err := w.repo.NoteMailInvalid(ctx, workspaceID, at, domain.EmailValidationMailInvalidInARow)
	if err != nil {
		return domain.EmailValidationDecision{}, err
	}
	d := domain.EmailValidationDecision{
		State: domain.EmailValidationRowWaiting, Attempts: row.Attempts, Doubts: row.Doubts,
		ProviderGroup: group, Lane: domain.EmailValidationLaneMicrosoftMail,
	}
	if result.Released {
		// This one and the ones before it are ordinary waiting rows again: the marker is gone, the tries are kept.
		d.ClearReasonCode = true
		line := w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail)
		if result.Stopped {
			line.Error("Email validation stopped the Microsoft mail-server lane: " + domain.EmailValidationMailStopRefusals +
				"; none of them counts, nobody is rejected, it rests " + strconv.Itoa(result.RestHours) + " hours and goes on by itself at " + result.RestUntil.UTC().Format(time.RFC3339))
		}
		return d, nil
	}
	until := at.Add(domain.EmailValidationMailInvalidWait)
	d.ReasonCode, d.RetryAt = domain.EmailValidationReasonMSInvalidWaiting, &until
	return d, nil
}

// mailConfirm is what a good answer of the mail-server lane does: every "invalid" answer that waits for one is
// confirmed, the rows become due at once and are decided without being asked again (decideConfirmed).
func (w *EmailValidationWorker) mailConfirm(ctx context.Context, workspaceID string) {
	if _, err := w.repo.ConfirmMailInvalid(ctx, workspaceID); err != nil {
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

// decideConfirmed decides a row whose "invalid" answer a later good answer confirmed, without asking again: through
// the whole trust guard as any "invalid" is - rejected as invalid, or whatever the guard says (the row waits, owed
// a control check, held back by a listed IP or by the brake). Its check was the try it was asked with.
func (w *EmailValidationWorker) decideConfirmed(ctx context.Context, workspaceID string, vc *validationContext, row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
	at := w.now()
	group := domain.EmailValidationGroupMicrosoft
	d := domain.EmailValidationDecision{
		Stage: domain.EmailValidationStageProbe, Attempts: row.Attempts + 1, CheckedAt: at, Day: vc.day(at),
		ProviderGroup: group, Lane: domain.EmailValidationLaneMicrosoftMail, Doubts: row.Doubts,
	}
	return w.invalidThroughGuard(ctx, workspaceID, vc, row, group, domain.EmailValidationLaneMicrosoftMail, d, at, "The mail server says this mailbox does not exist")
}

// releaseWaiting is what 24 hours of waiting for a confirmation that did not come comes to. The first time the row is
// an ordinary row again with one try used (a second check, behind the first ones); the second time it ends by the
// group's unknown policy - never as rejected on an "invalid" nobody could confirm: where the policy says reject, the
// person is added as not checked instead.
func (w *EmailValidationWorker) releaseWaiting(vc *validationContext, row domain.EmailValidationClaimedRow) domain.EmailValidationDecision {
	at := w.now()
	d := domain.EmailValidationDecision{
		Stage: domain.EmailValidationStageProbe, CheckedAt: at, Day: vc.day(at), ProviderGroup: domain.EmailValidationGroupMicrosoft,
		Lane: domain.EmailValidationLaneMicrosoftMail, Doubts: row.Doubts, Attempts: row.Attempts + 1, ClearReasonCode: true,
	}
	if row.Attempts == 0 {
		d.State, d.RetryAt = domain.EmailValidationRowRetry, &at
		d.Reason = "Microsoft's mail server's refusal could not be confirmed; it will be asked again later"
		return d
	}
	d.State, d.Result, d.ReasonCode = passState(row.JobKind), domain.EmailValidationResultNotChecked, domain.EmailValidationReasonNotChecked
	d.Reason = "Microsoft's mail server's refusal could not be confirmed twice, so it was added without a check"
	return d
}

// mailConfirmAsk is the end of an import: somebody waits for a confirmation and no other row of the mail-server lane
// is due, so nobody would ever ask. One mailbox that passed as safe through the lane before (the newest, in any job)
// is asked again, and a good answer confirms. At most once an hour; with none to ask, or with no good answer, the
// people wait their 24 hours and are ordinary waiting rows again. It takes a slot like any check, is no row and
// counts in no window and no figure. When the mailbox is not at hotmail.com its "safe" may be the special answer: if the
// made-up control is not fresh it is asked first (and the mailbox at the next pass), and while the special answer is
// distrusted or off the mailbox is the newest one at hotmail.com, none when there is none.
func (w *EmailValidationWorker) mailConfirmAsk(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate, logged logger.Logger) error {
	now := w.now()
	if gate.MailConfirmAskedAt != nil && now.Sub(*gate.MailConfirmAskedAt) < domain.EmailValidationMailConfirmEvery {
		return nil
	}
	if w.probeIPListed(ctx, workspaceID, vc, gate, now) {
		return nil // a listed IP should be quiet: nothing new is asked
	}
	waiting, err := w.repo.HasMailInvalidWaiting(ctx, workspaceID)
	if err != nil || !waiting {
		return err
	}
	// The special answer of a mailbox at outlook.com is read as "safe" only while the made-up control is good and fresh.
	// While the special answer is distrusted or off nobody reads it, so the mailbox asked again is one at hotmail.com.
	settings := vc.settings
	special := settings.SpecialAnswerOn() && !gate.MailControl.Distrusted(settings)
	var email string
	var ok bool
	if special {
		email, ok, err = w.repo.NewestMailSafe(ctx, workspaceID)
	} else {
		email, ok, err = w.repo.NewestHotmailSafe(ctx, workspaceID)
	}
	if err != nil {
		return err
	}
	if !ok {
		return w.repo.SetMailConfirmAsked(ctx, workspaceID, now)
	}
	if special && specialAnswerDomain(email) && !gate.MailControl.Fresh() {
		// Its "safe" may have been the special answer, which is not read before the control is asked: nobody is due, so
		// nobody would ask it and the people who wait would wait their 24 hours. The control first; the mailbox is
		// asked at the next pass (the hour's mark is left as it is).
		return w.askMailControl(ctx, workspaceID, vc)
	}
	res, state, err := w.askMail(ctx, workspaceID, vc, email)
	if err != nil || state == mailNotAsked {
		return err
	}
	if err := w.repo.SetMailConfirmAsked(ctx, workspaceID, now); err != nil {
		return err
	}
	if state == mailAnswered && w.mailGoodAnswer(vc.settings, gate, email, res) {
		w.mailConfirm(ctx, workspaceID)
	}
	return nil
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

// mailGoodAnswer says whether an answer of the mail-server lane shows that Microsoft's server still answers us:
// safe or risky, or the special answer - which counts only while it is read as "exists" (the setting is on, the
// address is of "others", the made-up control is good and fresh), as for a person.
func (w *EmailValidationWorker) mailGoodAnswer(settings *domain.EmailValidationSettings, gate domain.EmailValidationGate, email string, res reacher.Result) bool {
	if res.Outcome == reacher.OutcomeSafe || res.Outcome == reacher.OutcomeRisky {
		return res.ProberTrouble == ""
	}
	return w.specialAnswerReads(settings, gate, email, res)
}

// specialAnswerReads says whether this answer is Microsoft's special answer and is to be read as "exists": the method
// was smtp (the lane always is), the answer is unknown, its text has the special answer's shape, the address is of
// "others" (not hotmail.com), the setting is on, and the made-up control is good and fresh.
func (w *EmailValidationWorker) specialAnswerReads(settings *domain.EmailValidationSettings, gate domain.EmailValidationGate, email string, res reacher.Result) bool {
	return res.Outcome == reacher.OutcomeUnknown && settings.SpecialAnswerOn() && specialAnswerDomain(email) &&
		settings.SpecialAnswerShaped(res.ErrorText) && gate.MailControl.Fresh() && !gate.MailControl.Distrusted(settings)
}

// specialAnswerDomain says whether the address is one of "others": a Microsoft domain except hotmail.com.
func specialAnswerDomain(email string) bool {
	at := strings.LastIndex(email, "@")
	return at >= 0 && !strings.EqualFold(strings.TrimSpace(email[at+1:]), domain.EmailValidationHotmailDomain)
}

// askMail asks the checker about one address through the mail-server lane's slot, which is no row's: it takes the
// port-25 slot under the lane's pace key, is not counted against the day, and gives the slot back.
func (w *EmailValidationWorker) askMail(ctx context.Context, workspaceID string, vc *validationContext, email string) (reacher.Result, mailAsk, error) {
	settings := vc.settings
	now := w.now()
	token := w.service.newToken()
	slot, err := w.repo.AcquireProbeSlot(ctx, workspaceID, domain.EmailValidationSlotRequest{
		Now: now, Lane: domain.EmailValidationLaneMicrosoftMail, Group: domain.EmailValidationPaceMicrosoftMail, GroupPace: settings.MailPaceOf(), GroupWindow: time.Minute,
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
	res, err := client.Check(ctx, email, reacher.SMTPMethods())
	var statusErr *reacher.StatusError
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
		return reacher.Result{}, mailNotAsked, nil
	}
	return res, mailAnswered, nil
}

// mailControlAddress is a made-up address at outlook.com: 20 random letters and digits, starting with a letter. Nobody
// has it, so Microsoft has no home region to name for it.
func mailControlAddress() string {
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
	return string(out) + "@outlook.com"
}

// askMailControl asks Microsoft's mail server about a made-up address at outlook.com, to see that the special answer
// still means something. It takes a slot like any check (the lane's pace key), is no row, and its answers count in no
// window and no figure; it confirms nothing for the people who wait. The control is good, and fresh for the next 50 checks of the
// lane, only on a real answer of the server about a mailbox: invalid, risky or safe. The special answer: from then on
// that answer is read as unknown for everybody, until an owner switches special_answer_exists off and on again; it is
// logged as an error without the address, and the status says so. An unknown with a refusal text (5.7., blocked, S3140,
// S3150, RP-00, rate limit) rests the lane at once, as for a person, and is no good control. Every other unknown, a
// timeout and a 5xx: not good, still owed, asked again at the next slot, and counted as one silent check of the lane's
// window b (see mailControlSilent). No slot, or a checker that is down: nothing was asked and nothing is counted.
func (w *EmailValidationWorker) askMailControl(ctx context.Context, workspaceID string, vc *validationContext) error {
	res, state, err := w.askMail(ctx, workspaceID, vc, mailControlAddress())
	if err != nil {
		return err
	}
	switch state {
	case mailNotAsked:
		return nil
	case mailNoAnswer:
		// A timeout or a 5xx may be the checker's own trouble: the control inbox is owed and comes before the next check.
		// When it does not answer safe the lane waits and no other silence is counted, so a checker that is down is
		// never taken for a Microsoft that stays silent.
		if err := w.repo.SetCanaryWanted(ctx, workspaceID, true); err != nil {
			return err
		}
		return w.mailControlSilent(ctx, workspaceID, vc)
	}
	at := w.now()
	switch {
	case res.Outcome == reacher.OutcomeUnknown && vc.settings.SpecialAnswerShaped(res.ErrorText):
		w.logger.WithField("workspace_id", workspaceID).WithField("lane", domain.EmailValidationLaneMicrosoftMail).Error(
			"Email validation: Microsoft's special answer came back for a made-up address, so it says nothing about a mailbox: it is read as unknown for everybody until special_answer_exists is switched off and on again")
		return w.repo.RecordMailControl(ctx, workspaceID, domain.EmailValidationControlDistrusted, at)
	case res.Outcome == reacher.OutcomeUnknown:
		if marker := domain.EmailValidationRefusalMarkerIn(res.ErrorText); marker != "" {
			return w.stopMailLaneRefused(ctx, workspaceID, marker)
		}
		return w.mailControlSilent(ctx, workspaceID, vc) // an unknown that says nothing about the made-up address
	case res.ProberTrouble != "":
		return w.mailControlSilent(ctx, workspaceID, vc) // the probe could not reach the server
	case res.Outcome == reacher.OutcomeInvalid || res.Outcome == reacher.OutcomeRisky || res.Outcome == reacher.OutcomeSafe:
		return w.repo.RecordMailControl(ctx, workspaceID, domain.EmailValidationControlGood, at)
	}
	return w.mailControlSilent(ctx, workspaceID, vc)
}

// mailControlSilent is a control check that got no answer about a mailbox (a timeout, a 5xx, an unknown
// that says nothing): it is not good and stays owed, and it counts as one silent check in the lane's window b (the
// control is an address at outlook.com), so that a Microsoft that stays silent stops the lane and rests it like any
// silent lane, instead of the control being asked at every slot for ever while nobody else is. Its answers count
// nowhere: only this one, which is no answer, does.
func (w *EmailValidationWorker) mailControlSilent(ctx context.Context, workspaceID string, vc *validationContext) error {
	lane := domain.EmailValidationLaneMicrosoftMail
	res, err := w.repo.RecordLaneCheck(ctx, workspaceID, lane, domain.EmailValidationLaneWindowB, w.now(), false, false, vc.settings.StopLimitsOf(lane))
	if err != nil {
		return err
	}
	w.logLaneStopped(workspaceID, lane, res)
	return nil
}

// mailSpecial is Microsoft's special answer on an address (an unknown whose text has its shape). It is read as
// "exists" only when the setting is on, the address is of "others" and the made-up control is good and fresh: then the
// outcome is a "safe" answer of Microsoft with the reason code ms_region, which counts as an answer for the stop and
// as a good answer for the people who wait. While the control is not fresh the person is not decided and loses no
// try: the row keeps its place, and the control is asked at the next slot. In every other case it is an unknown like
// any other (handled false), the same text.
func (w *EmailValidationWorker) mailSpecial(ctx context.Context, workspaceID string, vc *validationContext, row domain.EmailValidationClaimedRow, group string, res reacher.Result) (domain.EmailValidationDecision, bool, error) {
	settings := vc.settings
	if !settings.SpecialAnswerOn() || !specialAnswerDomain(row.Email) {
		return domain.EmailValidationDecision{}, false, nil
	}
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(w.now()))
	if err != nil {
		return domain.EmailValidationDecision{}, true, err
	}
	if gate.MailControl.Distrusted(settings) {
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
	w.mailConfirm(ctx, workspaceID)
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
