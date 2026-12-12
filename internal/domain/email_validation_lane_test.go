package domain

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationLaneWindowOf(t *testing.T) {
	for email, want := range map[string]string{
		"a@outlook.com":          EmailValidationLaneWindowB,
		"a@OUTLOOK.com":          EmailValidationLaneWindowB,
		"a@Outlook.Com":          EmailValidationLaneWindowB,
		"a@outlook.com.au":       EmailValidationLaneWindowA,
		"a@outlook.de":           EmailValidationLaneWindowA,
		"a@hotmail.com":          EmailValidationLaneWindowA,
		"a@live.com":             EmailValidationLaneWindowA,
		"a@company.example":      EmailValidationLaneWindowA,
		"a@mail.outlook.com":     EmailValidationLaneWindowA,
		"a@notoutlook.com":       EmailValidationLaneWindowA,
		"someone@x@outlook.com":  EmailValidationLaneWindowB,
		"no-at-sign-outlook.com": EmailValidationLaneWindowA,
	} {
		assert.Equal(t, want, EmailValidationLaneWindowOf(email), email)
	}
}

func TestEmailValidationLaneStopAt_IsTheRuleOfTheTwoWindows(t *testing.T) {
	limits := EmailValidationLaneLimits{A: 5, B: 15}
	run := func(spec string) (int, string) {
		var checks []EmailValidationLaneCheck
		for _, c := range spec {
			switch c {
			case 's':
				checks = append(checks, EmailValidationLaneCheck{Window: EmailValidationLaneWindowA})
			case 'a':
				checks = append(checks, EmailValidationLaneCheck{Window: EmailValidationLaneWindowA, Answered: true})
			case 'S':
				checks = append(checks, EmailValidationLaneCheck{Window: EmailValidationLaneWindowB})
			case 'A':
				checks = append(checks, EmailValidationLaneCheck{Window: EmailValidationLaneWindowB, Answered: true})
			}
		}
		return EmailValidationLaneStopAt(checks, limits)
	}
	at, window := run("ssssss")
	assert.Equal(t, 6, at)
	assert.Equal(t, EmailValidationLaneWindowA, window)
	at, _ = run("sssss")
	assert.Zero(t, at, "five do not")
	at, window = run("SSSSSSSSSSSSSSSS")
	assert.Equal(t, 16, at)
	assert.Equal(t, EmailValidationLaneWindowB, window)
	at, _ = run("SSSSSSSSSSSSSSS")
	assert.Zero(t, at, "fifteen do not")
	at, _ = run("sssssSSSSSSSSSSSSSSS")
	assert.Zero(t, at, "the windows do not add up")
	at, window = run("sssssSSSSSSSSSSSSSSSs")
	assert.Equal(t, 21, at)
	assert.Equal(t, EmailValidationLaneWindowA, window)
	at, _ = run("s" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + "sssss")
	assert.Zero(t, at, "the first is past the last 30")
}

// The window rule, simulated: the numbers the CRM lead confirmed (5 and 15) against the mix the 298
// real Microsoft checks of 12 Dec showed (outlook.com about 22% of the checks at 20% without an
// answer, the others at 2%), with a fixed seed over 3,000 runs.
func TestEmailValidationLaneStopAt_SimulatedWithAFixedSeed(t *testing.T) {
	const runs = 3000
	limits := EmailValidationLaneLimits{A: EmailValidationDefaultWebStopMax, B: EmailValidationDefaultWebStopOutlookMax}
	require.Equal(t, 5, limits.A)
	require.Equal(t, 15, limits.B)
	rng := rand.New(rand.NewSource(20261212))
	mix := func(n int, outlookShare, outlookSilent, otherSilent float64) []EmailValidationLaneCheck {
		checks := make([]EmailValidationLaneCheck, n)
		for i := range checks {
			if rng.Float64() < outlookShare {
				checks[i] = EmailValidationLaneCheck{Window: EmailValidationLaneWindowB, Answered: rng.Float64() >= outlookSilent}
			} else {
				checks[i] = EmailValidationLaneCheck{Window: EmailValidationLaneWindowA, Answered: rng.Float64() >= otherSilent}
			}
		}
		return checks
	}

	// The normal mix over 2,000 checks stops in under 2% of runs.
	stopped := 0
	for i := 0; i < runs; i++ {
		if at, _ := EmailValidationLaneStopAt(mix(2000, 0.22, 0.20, 0.02), limits); at > 0 {
			stopped++
		}
	}
	t.Logf("normal mix: %d of %d runs stopped (%.2f%%)", stopped, runs, 100*float64(stopped)/runs)
	assert.Less(t, float64(stopped)/runs, 0.02, "a normal mix stops in under 2% of runs")

	// A full block: everything without an answer. Window A needs six checks of its own, window B
	// sixteen of its own, so a block stops within 15 checks unless 10 or more of those 15 happen
	// to be outlook.com (about 1 run in 4,000 at a 22% share); it can never take more than 21
	// checks, whatever the order (if window A has five of 21, window B has sixteen).
	worst, within15 := 0, 0
	for i := 0; i < runs; i++ {
		at, _ := EmailValidationLaneStopAt(mix(100, 0.22, 1, 1), limits)
		require.NotZero(t, at, "a full block stops")
		if at > worst {
			worst = at
		}
		if at <= 15 {
			within15++
		}
	}
	t.Logf("full block: %d of %d runs stopped within 15 checks, the slowest at check %d", within15, runs, worst)
	assert.GreaterOrEqual(t, float64(within15)/runs, 0.999, "everything unanswered stops within 15 checks in all but a few runs")
	assert.LessOrEqual(t, worst, 21, "and within 21 in every run, by the rule itself")
	// The slowest order there is: fifteen outlook.com checks, then window A's own.
	var slowest []EmailValidationLaneCheck
	for i := 0; i < 15; i++ {
		slowest = append(slowest, EmailValidationLaneCheck{Window: EmailValidationLaneWindowB})
	}
	for i := 0; i < 6; i++ {
		slowest = append(slowest, EmailValidationLaneCheck{Window: EmailValidationLaneWindowA})
	}
	at, _ := EmailValidationLaneStopAt(slowest, limits)
	assert.Equal(t, 21, at, "fifteen outlook.com and then six of the others is the slowest block there is")

	// Everything at 30% stops within 60 checks in at least 97% of runs.
	within := 0
	for i := 0; i < runs; i++ {
		if at, _ := EmailValidationLaneStopAt(mix(200, 0.22, 0.30, 0.30), limits); at > 0 && at <= 60 {
			within++
		}
	}
	t.Logf("everything at 30%%: %d of %d runs stopped within 60 checks (%.2f%%)", within, runs, 100*float64(within)/runs)
	assert.GreaterOrEqual(t, float64(within)/runs, 0.97, fmt.Sprintf("%d of %d", within, runs))
}

// D21 (e): AbortProbeSlot had no caller, and is gone from the repository's interface.
func TestEmailValidationRepository_HasNoAbortProbeSlot(t *testing.T) {
	_, has := reflect.TypeOf((*EmailValidationRepository)(nil)).Elem().MethodByName("AbortProbeSlot")
	assert.False(t, has)
}
