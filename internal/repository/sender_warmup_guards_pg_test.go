package repository

// Three guards of the warm-up engine that hold only when something goes wrong or someone is
// quicker: a judging that fails, a person's edit between the reading and the write, and a
// person's choice of the feedback source.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The release belongs to the judging: when the day can't be judged the domain stays stopped, for it
// would otherwise send on the limit of the day before its bad day.
func TestWarmADayThatCannotBeJudgedStaysStopped(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(5))
	rig.sends(name, 100, 5, dec(11, 12, 0, 0))
	rig.run(dec(11, 13, 0, 0))
	require.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name))
	before := rig.record(name)

	for _, statement := range []string{
		`CREATE FUNCTION no_judging() RETURNS trigger AS $body$
		BEGIN
			IF NEW.kind = 'judgement' THEN RAISE EXCEPTION 'the judging fails'; END IF;
			RETURN NEW;
		END $body$ LANGUAGE plpgsql`,
		`CREATE TRIGGER no_judging_trg BEFORE INSERT ON sender_domain_log FOR EACH ROW EXECUTE FUNCTION no_judging()`,
	} {
		_, err := rig.db.Exec(statement)
		require.NoError(t, err)
	}
	require.Error(t, rig.engine.RunWorkspace(context.Background(), senderDomainPGWorkspace, dec(12, 0, 20, 0)))
	assert.Equal(t, domain.SenderDomainStateHeldGate, rig.stateOf0(name), "not judged, so not released")
	assert.Equal(t, before.EffectiveDailyCap(), rig.record(name).EffectiveDailyCap())

	_, err := rig.db.Exec(`DROP TRIGGER no_judging_trg ON sender_domain_log`)
	require.NoError(t, err)
	rig.run(dec(12, 0, 25, 0))
	assert.Equal(t, domain.SenderDomainStateActive, rig.stateOf0(name), "the next pass judges and releases")
	assert.Less(t, rig.record(name).EffectiveDailyCap(), before.EffectiveDailyCap(), "on the cut limit")
}

// A judgement is made of a day and a limit that were read a moment before. When a person has set
// another limit in between, theirs stands and the day is judged again from it.
func TestWarmAPersonsEditDuringTheJudgingStands(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(5))
	read := rig.record(name)
	rig.setUp(name, func(req *domain.UpdateSenderDomainRequest) { req.WarmupDay, req.WarmupCap = intp(3), floatp(300) })

	entry := domain.SenderDomainLogEntry{Domain: name, Day: dec(12, 0, 0, 0), Kind: domain.SenderLogKindJudgement, Outcome: domain.SenderWarmupOutcomeGrew,
		DayBefore: read.WarmupDayNumber(), DayAfter: 6, CapBefore: read.WarmupLimit(), CapAfter: read.WarmupLimit() * 1.15}
	won, _, err := rig.repo.ApplyJudgement(context.Background(), senderDomainPGWorkspace, entry, domain.SenderWarmupStatusWarming, dec(12, 0, 0, 0), dec(12, 0, 5, 0), nil)
	require.NoError(t, err)
	assert.False(t, won)
	after := rig.record(name)
	assert.Equal(t, 3, after.WarmupDayNumber())
	assert.InDelta(t, 300, after.WarmupLimit(), 0.001, "the person's limit stands")
	judged, err := rig.repo.Judged(context.Background(), senderDomainPGWorkspace, name, dec(12, 0, 0, 0))
	require.NoError(t, err)
	assert.False(t, judged, "the claim went with it: the next pass judges from the new limit")
}

// The engine picks a feedback source only where none is set: one a person chose while the engine was
// looking is never overwritten.
func TestWarmAPersonsFeedbackSourceIsNeverOverwritten(t *testing.T) {
	name := "mail.example.com"
	rig := newWarmupRig(t)
	rig.setUp(name, warmingFromMessageHistory(5)) // the person chose message_history
	entry := domain.SenderDomainLogEntry{Domain: name, Day: dec(12, 0, 0, 0), Outcome: domain.SenderFeedbackUnioneEvents}
	set, err := rig.repo.SetFeedbackSource(context.Background(), senderDomainPGWorkspace, entry, domain.SenderFeedbackUnioneEvents, dec(12, 0, 5, 0))
	require.NoError(t, err)
	assert.False(t, set)
	assert.Equal(t, domain.SenderFeedbackMessageHistory, *rig.record(name).FeedbackSource)
}
