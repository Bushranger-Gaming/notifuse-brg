package repository

// Real-PostgreSQL checks for the email validation repository (v55). They run only when
// NOTIFUSE_TEST_PG_DSN names a PostgreSQL server the test may create databases on and are
// skipped otherwise. Each test makes its own database with the real workspace schema.
//
// What a mocked connection cannot show is what these pin: that the job counters are exactly the
// rows' own numbers after every kind of decision, that the pace gate lets one probe through at a
// time whatever the number of workers, that two workers never claim the same row, and that the
// polled queries stay on the small tables and their indexes at 50 000 rows.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const evWorkspace = "ws-email-validation"

func newEmailValidationPG(t *testing.T) (domain.EmailValidationRepository, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("NOTIFUSE_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("NOTIFUSE_TEST_PG_DSN is not set; skipping the real-PostgreSQL check")
	}
	admin, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })

	name := fmt.Sprintf("email_validation_test_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	parsed.Path = "/" + name
	db, err := sql.Open("postgres", parsed.String())
	require.NoError(t, err)
	db.SetMaxOpenConns(32)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
	})
	require.NoError(t, database.InitializeWorkspaceDatabase(db))

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	return NewEmailValidationRepository(workspaceRepo), db
}

func evRows(prefix string, n int, withContact bool) []domain.EmailValidationNewRow {
	rows := make([]domain.EmailValidationNewRow, n)
	for i := range rows {
		rows[i] = domain.EmailValidationNewRow{RowNumber: i + 1, Email: fmt.Sprintf("%s%d@example.test", prefix, i)}
		if withContact {
			rows[i].Contact = json.RawMessage(fmt.Sprintf(`{"email":"%s%d@example.test"}`, prefix, i))
		}
	}
	return rows
}

func evCreate(t *testing.T, repo domain.EmailValidationRepository, kind, name string, rows []domain.EmailValidationNewRow) *domain.EmailValidationJob {
	t.Helper()
	job := &domain.EmailValidationJob{Kind: kind, Name: name, ListIDs: []string{"newsletter"}}
	_, err := repo.CreateJob(context.Background(), evWorkspace, job, rows)
	require.NoError(t, err)
	return job
}

// assertCountersMatchRows is the identity the polled counters rest on.
func assertCountersMatchRows(t *testing.T, repo domain.EmailValidationRepository, jobID string) *domain.EmailValidationJob {
	t.Helper()
	stored, err := repo.GetJob(context.Background(), evWorkspace, jobID)
	require.NoError(t, err)
	counted, err := repo.RecountJob(context.Background(), evWorkspace, jobID)
	require.NoError(t, err)
	assert.Equal(t, counted.Total, stored.Total, "total")
	assert.Equal(t, counted.Staged, stored.Staged, "staged")
	assert.Equal(t, counted.Waiting, stored.Waiting, "waiting")
	assert.Equal(t, counted.Retry, stored.Retry, "retry")
	assert.Equal(t, counted.Approved, stored.Approved, "approved")
	assert.Equal(t, counted.PassedSafe, stored.PassedSafe, "passed safe")
	assert.Equal(t, counted.PassedRisky, stored.PassedRisky, "passed risky")
	assert.Equal(t, counted.Skipped, stored.Skipped, "skipped")
	assert.Equal(t, counted.Rejected, stored.Rejected, "rejected")
	assert.Equal(t, counted.Cancelled, stored.Cancelled, "cancelled")
	assert.Equal(t, counted.RejectReasons, stored.RejectReasons, "rejects by reason")
	assert.Equal(t, counted.PendingGroups, stored.PendingGroups, "pending per provider group")
	assert.Equal(t, counted.AlreadyInCRM, stored.AlreadyInCRM, "already in the crm")
	assert.Equal(t, counted.NotChecked, stored.NotChecked, "not checked")
	sum := stored.Staged + stored.Waiting + stored.Retry + stored.PassedSafe + stored.PassedRisky + stored.Skipped + stored.NotChecked + stored.Rejected + stored.AlreadyInCRM + stored.Cancelled
	assert.Equal(t, stored.Total, sum, "every row of the job is in exactly one counter")
	return stored
}

func TestEmailValidationRepo_CountersStayTheRowsOwnNumbers(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	ctx := context.Background()
	now := time.Now().UTC()

	rows := evRows("a", 9, true)
	rows[8].RejectedCode, rows[8].RejectedReason, rows[8].CheckedAt = domain.EmailValidationReasonInvalidContact, "bad field", now
	job := evCreate(t, repo, domain.EmailValidationJobUpload, "counters", rows)
	stored := assertCountersMatchRows(t, repo, job.ID)
	assert.Equal(t, 9, stored.Total)
	assert.Equal(t, 8, stored.Staged)
	assert.Equal(t, 1, stored.Rejected, "a row rejected at staging is counted at once")
	assert.Equal(t, map[string]int{domain.EmailValidationReasonInvalidContact: 1}, stored.RejectReasons)

	// The rules stage: one reject, one delivered, six wait for a probe.
	day := now.Format("2006-01-02")
	n, err := repo.ProcessStaged(ctx, evWorkspace, 100, func(claimed []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
		require.Len(t, claimed, 8)
		decisions := make([]domain.EmailValidationDecision, len(claimed))
		for i, c := range claimed {
			d := domain.EmailValidationDecision{RowID: c.ID, Stage: domain.EmailValidationStageRules, CheckedAt: now, Day: day}
			switch i {
			case 0:
				d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, "disposable", "disposable domain"
			case 1:
				d.State, d.Result = domain.EmailValidationRowApproved, domain.EmailValidationResultDelivered
			default:
				d.State = domain.EmailValidationRowWaiting
			}
			decisions[i] = d
		}
		return decisions, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 8, n)
	stored = assertCountersMatchRows(t, repo, job.ID)
	assert.Equal(t, 6, stored.Waiting)
	assert.Equal(t, 1, stored.Skipped)
	assert.Equal(t, 1, stored.Approved, "approved is a gauge inside the passed counters")
	assert.Equal(t, 2, stored.Rejected)

	// Probes: safe, risky, invalid, unknown (retry), then the retry once due is rejected as unknown.
	verdicts := []domain.EmailValidationDecision{
		{State: domain.EmailValidationRowApproved, Result: domain.EmailValidationResultSafe},
		{State: domain.EmailValidationRowApproved, Result: domain.EmailValidationResultRisky, ReasonCode: "catch_all"},
		{State: domain.EmailValidationRowRejected, ReasonCode: domain.EmailValidationReasonInvalid, Reason: "no mailbox"},
		{State: domain.EmailValidationRowRetry, Attempts: 1, RetryAt: ptrTime(now.Add(30 * time.Minute))},
	}
	for i, v := range verdicts {
		v.Stage, v.CheckedAt, v.Day = domain.EmailValidationStageProbe, now, day
		had, err := repo.ProcessNextProbe(ctx, evWorkspace, now, domain.EmailValidationLanePort25, nil, func(c domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) { return v, nil })
		require.NoError(t, err)
		require.True(t, had, "probe %d", i)
		assertCountersMatchRows(t, repo, job.ID)
	}
	// Two waiting rows remain and the retry is not due: the next two probes take the waiting ones.
	var probed int
	for {
		had, err := repo.ProcessNextProbe(ctx, evWorkspace, now, domain.EmailValidationLanePort25, nil, func(c domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
			probed++
			return domain.EmailValidationDecision{State: domain.EmailValidationRowApproved, Result: domain.EmailValidationResultSafe, Stage: domain.EmailValidationStageProbe, CheckedAt: now, Day: day}, nil
		})
		require.NoError(t, err)
		if !had {
			break
		}
	}
	assert.Equal(t, 2, probed, "the retry is not due yet, so it is not claimed")
	stored = assertCountersMatchRows(t, repo, job.ID)
	assert.Equal(t, 1, stored.Retry)

	due := now.Add(31 * time.Minute)
	had, err := repo.ProcessNextProbe(ctx, evWorkspace, due, domain.EmailValidationLanePort25, nil, func(c domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
		assert.Equal(t, 1, c.Attempts)
		return domain.EmailValidationDecision{State: domain.EmailValidationRowRejected, ReasonCode: domain.EmailValidationReasonUnknown, Stage: domain.EmailValidationStageProbe, Attempts: 2, CheckedAt: due, Day: day}, nil
	})
	require.NoError(t, err)
	require.True(t, had)
	stored = assertCountersMatchRows(t, repo, job.ID)
	assert.Equal(t, 0, stored.Retry)

	// The insert stage: one of the approved rows cannot be written and moves from passed to rejected.
	var bad int64
	n, err = repo.ProcessApproved(ctx, evWorkspace, 100, domain.EmailValidationMix{}, now, now.Format("2006-01-02"), nil, func(_ *sql.Tx, claimed []domain.EmailValidationClaimedRow) (map[int64]domain.EmailValidationInsertOutcome, error) {
		require.NotEmpty(t, claimed)
		require.Equal(t, []string{"newsletter"}, claimed[0].ListIDs)
		bad = claimed[0].ID
		return map[int64]domain.EmailValidationInsertOutcome{bad: {Kind: domain.EmailValidationInsertFailed, Reason: "the contact could not be written"}}, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 5, n)
	stored = assertCountersMatchRows(t, repo, job.ID)
	assert.Equal(t, 0, stored.Approved, "every approved row was inserted or rejected")
	assert.Equal(t, 1, stored.RejectReasons[domain.EmailValidationReasonNotImported])

	var contact sql.NullString
	require.NoError(t, db.QueryRow(`SELECT contact FROM email_validation_rows WHERE id = $1`, bad).Scan(&contact))
	assert.False(t, contact.Valid, "the staged contact is dropped once the row is decided")

	finished, err := repo.FinishDoneJobs(ctx, evWorkspace, now)
	require.NoError(t, err)
	assert.Equal(t, 1, finished)
	stored, _ = repo.GetJob(ctx, evWorkspace, job.ID)
	assert.Equal(t, domain.EmailValidationJobFinished, stored.State)

	// The roll-up has every decision under its day.
	cells, err := repo.Totals(ctx, evWorkspace, day)
	require.NoError(t, err)
	total := map[string]int{}
	for _, c := range cells {
		total[c.Outcome+"/"+c.Code] += c.N
	}
	assert.Equal(t, 1, total["rejected/"+domain.EmailValidationReasonInvalid], "the probe said invalid")
	assert.Equal(t, 1, total["rejected/disposable"], "the rules said disposable")
	assert.Equal(t, 1, total["rejected/"+domain.EmailValidationReasonUnknown])
	assert.Equal(t, 1, total["rejected/"+domain.EmailValidationReasonNotImported])
	assert.Equal(t, 0, total["skipped/"], "the delivered row was the one whose contact could not be written: its pass was taken back")
}

// Cancel keeps what was decided and inserted; what was not decided becomes cancelled and is never
// claimed again; an approved row still gets inserted.
func TestEmailValidationRepo_CancelKeepsDecidedRowsAndStopsTheRest(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	job := evCreate(t, repo, domain.EmailValidationJobUpload, "cancel", evRows("c", 6, true))

	_, err := repo.ProcessStaged(ctx, evWorkspace, 3, func(claimed []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
		out := make([]domain.EmailValidationDecision, len(claimed))
		for i, c := range claimed {
			out[i] = domain.EmailValidationDecision{RowID: c.ID, State: domain.EmailValidationRowWaiting, Stage: domain.EmailValidationStageRules, CheckedAt: now}
		}
		return out, nil
	})
	require.NoError(t, err)
	_, err = repo.ProcessNextProbe(ctx, evWorkspace, now, domain.EmailValidationLanePort25, nil, func(c domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
		return domain.EmailValidationDecision{State: domain.EmailValidationRowApproved, Result: domain.EmailValidationResultSafe, Stage: domain.EmailValidationStageProbe, CheckedAt: now}, nil
	})
	require.NoError(t, err)

	require.NoError(t, repo.CancelJob(ctx, evWorkspace, job.ID, now))
	stored := assertCountersMatchRows(t, repo, job.ID)
	assert.Equal(t, domain.EmailValidationJobCancelled, stored.State)
	assert.Equal(t, 5, stored.Cancelled, "the three staged and two waiting rows")
	assert.Equal(t, 1, stored.PassedSafe, "the passed row keeps its outcome")

	had, err := repo.ProcessNextProbe(ctx, evWorkspace, now, domain.EmailValidationLanePort25, nil, func(c domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
		t.Fatal("a cancelled job's rows are never probed")
		return domain.EmailValidationDecision{}, nil
	})
	require.NoError(t, err)
	assert.False(t, had)
	n, err := repo.ProcessStaged(ctx, evWorkspace, 10, func(claimed []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
		t.Fatal("a cancelled job's rows are never decided")
		return nil, nil
	})
	require.NoError(t, err)
	assert.Zero(t, n)

	// The approved row is inserted after the cancel: cancel keeps inserted rows, it does not undo a pass.
	n, err = repo.ProcessApproved(ctx, evWorkspace, 10, domain.EmailValidationMix{}, now, now.Format("2006-01-02"), nil, func(_ *sql.Tx, claimed []domain.EmailValidationClaimedRow) (map[int64]domain.EmailValidationInsertOutcome, error) {
		return nil, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assertCountersMatchRows(t, repo, job.ID)

	assert.ErrorIs(t, repo.CancelJob(ctx, evWorkspace, job.ID, now), domain.ErrEmailValidationJobState, "a cancelled job cannot be cancelled again")
	assert.ErrorIs(t, repo.PauseJob(ctx, evWorkspace, job.ID), domain.ErrEmailValidationJobState)
}

func TestEmailValidationRepo_PauseStopsTheWorkAndResumeLetsItGo(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	job := evCreate(t, repo, domain.EmailValidationJobCheck, "pause", evRows("p", 2, false))

	require.NoError(t, repo.PauseJob(ctx, evWorkspace, job.ID))
	n, err := repo.ProcessStaged(ctx, evWorkspace, 10, func([]domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
		t.Fatal("a paused job is not worked on")
		return nil, nil
	})
	require.NoError(t, err)
	assert.Zero(t, n)
	require.NoError(t, repo.ResumeJob(ctx, evWorkspace, job.ID))
	n, err = repo.ProcessStaged(ctx, evWorkspace, 10, func(c []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
		out := make([]domain.EmailValidationDecision, len(c))
		for i := range c {
			out[i] = domain.EmailValidationDecision{RowID: c[i].ID, State: domain.EmailValidationRowPassed, Result: domain.EmailValidationResultDelivered, CheckedAt: now, Day: now.Format("2006-01-02")}
		}
		return out, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	stored := assertCountersMatchRows(t, repo, job.ID)
	assert.Equal(t, 2, stored.Skipped)
	assert.Equal(t, 0, stored.Approved, "a check passes straight to passed: there is nothing to insert")
}

// First in, first out: the probe takes the oldest running job's rows first, and a later job only
// when the earlier one has none left to probe.
func TestEmailValidationRepo_JobsAreServedFirstInFirstOut(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	first := evCreate(t, repo, domain.EmailValidationJobUpload, "first", evRows("f", 2, true))
	time.Sleep(10 * time.Millisecond)
	second := evCreate(t, repo, domain.EmailValidationJobCheck, "second", evRows("s", 2, false))
	for _, job := range []*domain.EmailValidationJob{first, second} {
		_, err := repo.ProcessStaged(ctx, evWorkspace, 10, func(c []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
			out := make([]domain.EmailValidationDecision, 0, len(c))
			for _, row := range c {
				if row.JobID == job.ID {
					out = append(out, domain.EmailValidationDecision{RowID: row.ID, State: domain.EmailValidationRowWaiting, CheckedAt: now})
				}
			}
			return out, nil
		})
		require.NoError(t, err)
	}

	var order []string
	for {
		had, err := repo.ProcessNextProbe(ctx, evWorkspace, now, domain.EmailValidationLanePort25, nil, func(c domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
			order = append(order, c.JobID)
			return domain.EmailValidationDecision{State: domain.EmailValidationRowRejected, ReasonCode: "invalid", CheckedAt: now, Day: now.Format("2006-01-02")}, nil
		})
		require.NoError(t, err)
		if !had {
			break
		}
	}
	assert.Equal(t, []string{first.ID, first.ID, second.ID, second.ID}, order)

	ahead, err := repo.RowsAhead(ctx, evWorkspace, second)
	require.NoError(t, err)
	assert.Zero(t, ahead, "the earlier job has nothing left")
}

// Two workers claiming at once never take the same row: the rows one holds are skipped by the other.
func TestEmailValidationRepo_TwoWorkersNeverClaimTheSameRow(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	evCreate(t, repo, domain.EmailValidationJobCheck, "race", evRows("r", 40, false))

	var mu sync.Mutex
	seen := map[int64]int{}
	holding := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	claim := func(limit int, hold bool) {
		defer wg.Done()
		_, err := repo.ProcessStaged(ctx, evWorkspace, limit, func(c []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
			mu.Lock()
			for _, row := range c {
				seen[row.ID]++
			}
			mu.Unlock()
			if hold {
				close(holding)
				<-release
			}
			out := make([]domain.EmailValidationDecision, len(c))
			for i := range c {
				out[i] = domain.EmailValidationDecision{RowID: c[i].ID, State: domain.EmailValidationRowWaiting, CheckedAt: now}
			}
			return out, nil
		})
		assert.NoError(t, err)
	}
	wg.Add(2)
	go claim(25, true)
	<-holding // the first worker holds its 25 rows, in an open transaction
	go claim(25, false)
	time.Sleep(300 * time.Millisecond)
	close(release)
	wg.Wait()

	assert.Len(t, seen, 40, "between them the two workers decided all 40 rows")
	for id, n := range seen {
		assert.Equal(t, 1, n, "row %d was claimed %d times", id, n)
	}
}

func TestEmailValidationRepo_TheGateLetsOneProbeThroughAtATime(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	req := func(at time.Time, token string, cap int, day string) domain.EmailValidationSlotRequest {
		return domain.EmailValidationSlotRequest{Now: at, Lane: domain.EmailValidationLanePort25, Group: domain.EmailValidationGroupOther,
			GroupPace: domain.EmailValidationMaxGroupPacePerMinute, Lease: 105 * time.Second, Day: day, DailyCap: cap, Token: token}
	}

	// Sixteen workers ask at the same instant: one gets the slot.
	var acquired atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			slot, err := repo.AcquireProbeSlot(ctx, evWorkspace, req(now, fmt.Sprintf("w%d", i), 0, "2026-12-12"))
			assert.NoError(t, err)
			if slot.Acquired {
				acquired.Add(1)
			}
		}(i)
	}
	wg.Wait()
	assert.Equal(t, int32(1), acquired.Load())

	// While it is in flight, nobody else gets one, even long after the gap.
	slot, err := repo.AcquireProbeSlot(ctx, evWorkspace, req(now.Add(60*time.Second), "late", 0, "2026-12-12"))
	require.NoError(t, err)
	assert.False(t, slot.Acquired, "the probe in flight holds the gate until its lease runs out")

	// Released, the lane takes the next start at once (the rolling window had only that one).
	gate, err := repo.GateState(ctx, evWorkspace, "2026-12-12")
	require.NoError(t, err)
	require.NotNil(t, gate.InFlightUntil)
	var holder string
	require.NoError(t, db.QueryRow(`SELECT in_flight_token FROM email_validation_state WHERE id = 1`).Scan(&holder))
	require.NoError(t, repo.ReleaseProbeSlot(ctx, evWorkspace, holder, false))
	slot, _ = repo.AcquireProbeSlot(ctx, evWorkspace, req(now.Add(5*time.Second), "b", 0, "2026-12-12"))
	assert.True(t, slot.Acquired)

	// A worker that died mid-probe frees the lane when its lease runs out (105 s from the start).
	slot, _ = repo.AcquireProbeSlot(ctx, evWorkspace, req(now.Add(5*time.Second+104*time.Second), "c", 0, "2026-12-12"))
	assert.False(t, slot.Acquired)
	slot, _ = repo.AcquireProbeSlot(ctx, evWorkspace, req(now.Add(5*time.Second+106*time.Second), "d", 0, "2026-12-12"))
	assert.True(t, slot.Acquired)
}

// The rolling minute, exactly: never more than four port-25 starts in any minute, never more
// than the group's own pace, and the web lane runs beside the port-25 lane, one at a time.
func TestEmailValidationRepo_ThePaceWindows(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	ask := func(at time.Time, token, lane, group string, pace int) bool {
		slot, err := repo.AcquireProbeSlot(ctx, evWorkspace, domain.EmailValidationSlotRequest{
			Now: at, Lane: lane, Group: group, GroupPace: pace, Lease: time.Second, Day: "2026-12-12", Token: token,
		})
		require.NoError(t, err)
		if slot.Acquired {
			require.NoError(t, repo.ReleaseProbeSlot(ctx, evWorkspace, token, false))
		}
		return slot.Acquired
	}

	// The port-25 ceiling: four starts in the rolling minute, the fifth waits for the first to
	// leave it. The starts land at 0, 20, 40 and 50 seconds - a window that slides, not fixed.
	assert.True(t, ask(now, "p1", domain.EmailValidationLanePort25, domain.EmailValidationGroupGmail, 60))
	assert.True(t, ask(now.Add(20*time.Second), "p2", domain.EmailValidationLanePort25, domain.EmailValidationGroupApple, 60))
	assert.True(t, ask(now.Add(40*time.Second), "p3", domain.EmailValidationLanePort25, domain.EmailValidationGroupOther, 60))
	assert.True(t, ask(now.Add(50*time.Second), "p4", domain.EmailValidationLanePort25, domain.EmailValidationGroupOther, 60))
	assert.False(t, ask(now.Add(59*time.Second), "p5", domain.EmailValidationLanePort25, domain.EmailValidationGroupOther, 60),
		"a fifth start inside the same rolling minute is refused")
	assert.True(t, ask(now.Add(61*time.Second), "p5", domain.EmailValidationLanePort25, domain.EmailValidationGroupOther, 60),
		"the first start left the minute: the lane has a place again")

	// A group's own pace, judged separately from the lane: three gmail starts in a minute are
	// refused at a pace of two, whatever the lane still allows.
	assert.True(t, ask(now.Add(2*time.Minute), "g1", domain.EmailValidationLanePort25, domain.EmailValidationGroupGmail, 2))
	assert.True(t, ask(now.Add(2*time.Minute+20*time.Second), "g2", domain.EmailValidationLanePort25, domain.EmailValidationGroupGmail, 2))
	assert.False(t, ask(now.Add(2*time.Minute+40*time.Second), "g3", domain.EmailValidationLanePort25, domain.EmailValidationGroupGmail, 2),
		"the group's own pace is spent")
	assert.True(t, ask(now.Add(2*time.Minute+40*time.Second), "a3", domain.EmailValidationLanePort25, domain.EmailValidationGroupApple, 2),
		"another group's address goes through")
	assert.True(t, ask(now.Add(2*time.Minute+61*time.Second), "g3", domain.EmailValidationLanePort25, domain.EmailValidationGroupGmail, 2),
		"the group's window opens again")

	// The web lane beside the port-25 lane: one at a time, and its starts do not count against
	// the port-25 ceiling.
	assert.True(t, ask(now.Add(4*time.Minute), "w1", domain.EmailValidationLaneWeb, domain.EmailValidationGroupMicrosoft, 60))
	assert.True(t, ask(now.Add(4*time.Minute), "p1", domain.EmailValidationLanePort25, domain.EmailValidationGroupGmail, 60),
		"the web lane does not block the port-25 lane")

	// A group whose pace is zero (switched off) may not ask at all.
	assert.False(t, ask(now.Add(5*time.Minute), "y1", domain.EmailValidationLanePort25, domain.EmailValidationGroupYahoo, 0))

	// The control inbox's check is paced but not counted against the day.
	ask(now.Add(6*time.Minute), "c1", domain.EmailValidationLanePort25, domain.EmailValidationGroupGmail, 60)
	gate, err := repo.GateState(ctx, evWorkspace, "2026-12-12")
	require.NoError(t, err)
	assert.Equal(t, 12, gate.ProbesToday, "every start above that went through is counted (the refused ones are not)")
}

func TestEmailValidationRepo_TheDailyCapIsSharedAndResetsWithTheDay(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	ask := func(at time.Time, day string, cap int) bool {
		slot, err := repo.AcquireProbeSlot(ctx, evWorkspace, domain.EmailValidationSlotRequest{
			Now: at, Lane: domain.EmailValidationLanePort25, Group: domain.EmailValidationGroupOther,
			GroupPace: domain.EmailValidationMaxGroupPacePerMinute, Lease: time.Minute, Day: day, DailyCap: cap, Token: at.String()})
		require.NoError(t, err)
		if slot.Acquired {
			require.NoError(t, repo.ReleaseProbeSlot(ctx, evWorkspace, at.String(), false))
		}
		return slot.Acquired
	}
	assert.True(t, ask(start, "2026-12-12", 2))
	assert.True(t, ask(start.Add(15*time.Second), "2026-12-12", 2))
	assert.False(t, ask(start.Add(30*time.Second), "2026-12-12", 2), "the cap of two is reached")
	assert.False(t, ask(start.Add(5*time.Hour), "2026-12-12", 2), "and stays reached all day")
	assert.True(t, ask(start.Add(14*time.Hour), "2026-12-13", 2), "a new workspace day starts the count again")
	gate, err := repo.GateState(ctx, evWorkspace, "2026-12-13")
	require.NoError(t, err)
	assert.Equal(t, 1, gate.ProbesToday)

	// A refunded probe (one that never reached a mail server) does not count.
	slot, _ := repo.AcquireProbeSlot(ctx, evWorkspace, domain.EmailValidationSlotRequest{Now: start.Add(15 * time.Hour), Lane: domain.EmailValidationLanePort25,
		Group: domain.EmailValidationGroupOther, GroupPace: domain.EmailValidationMaxGroupPacePerMinute, Lease: time.Minute, Day: "2026-12-13", DailyCap: 2, Token: "refund"})
	require.True(t, slot.Acquired)
	require.NoError(t, repo.ReleaseProbeSlot(ctx, evWorkspace, "refund", true))
	gate, _ = repo.GateState(ctx, evWorkspace, "2026-12-13")
	assert.Equal(t, 1, gate.ProbesToday)

	// A check begun before midnight and given back after the new day's count began at 0 takes
	// nothing off it.
	late, err := repo.AcquireProbeSlot(ctx, evWorkspace, domain.EmailValidationSlotRequest{Now: start.Add(38 * time.Hour), Lane: domain.EmailValidationLaneWeb,
		Group: domain.EmailValidationGroupMicrosoft, GroupPace: 60, Lease: 10 * time.Minute, Day: "2026-12-13", Token: "late"})
	require.NoError(t, err)
	require.True(t, late.Acquired)
	next, err := repo.AcquireProbeSlot(ctx, evWorkspace, domain.EmailValidationSlotRequest{Now: start.Add(38*time.Hour + time.Minute), Lane: domain.EmailValidationLanePort25,
		Group: domain.EmailValidationGroupOther, GroupPace: 60, Lease: time.Minute, Day: "2026-12-14", Token: "control", DontCount: true})
	require.NoError(t, err)
	require.True(t, next.Acquired)
	require.NoError(t, repo.ReleaseProbeSlot(ctx, evWorkspace, "late", true))
	gate, err = repo.GateState(ctx, evWorkspace, "2026-12-14")
	require.NoError(t, err)
	assert.Equal(t, 0, gate.ProbesToday)
}

func TestEmailValidationRepo_StagingFindsAddressesAlreadyInAnUpload(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	upload := evCreate(t, repo, domain.EmailValidationJobUpload, "held", evRows("h", 3, true))
	evCreate(t, repo, domain.EmailValidationJobCheck, "check", evRows("k", 3, false))

	held, err := repo.ExistingUploadAddresses(ctx, evWorkspace, []string{"h0@example.test", "h2@example.test", "k0@example.test", "new@example.test"})
	require.NoError(t, err)
	assert.Len(t, held, 2, "the addresses of an upload; a check does not hold an address")
	assert.Contains(t, held, "h0@example.test")

	// Cancelled rows are free to be uploaded again; the decided ones are not.
	require.NoError(t, repo.CancelJob(ctx, evWorkspace, upload.ID, time.Now()))
	held, err = repo.ExistingUploadAddresses(ctx, evWorkspace, []string{"h0@example.test"})
	require.NoError(t, err)
	assert.Empty(t, held)

	// Content hash: the latest upload that was not cancelled.
	hashed := &domain.EmailValidationJob{Kind: domain.EmailValidationJobUpload, Name: "hashed", ContentHash: "abc123"}
	_, err = repo.CreateJob(ctx, evWorkspace, hashed, evRows("x", 1, true))
	require.NoError(t, err)
	same, err := repo.FindUploadByHash(ctx, evWorkspace, "abc123")
	require.NoError(t, err)
	require.NotNil(t, same)
	assert.Equal(t, hashed.ID, same.ID)
	none, err := repo.FindUploadByHash(ctx, evWorkspace, "other")
	require.NoError(t, err)
	assert.Nil(t, none)

	// Appending a row the job holds again is a no-op, and the counters follow.
	added, err := repo.AppendRows(ctx, evWorkspace, hashed.ID, append(evRows("x", 1, true), evRows("y", 2, true)...), -1)
	require.NoError(t, err)
	assert.Equal(t, 2, added)
	assertCountersMatchRows(t, repo, hashed.ID)
	_, err = repo.AppendRows(ctx, evWorkspace, "00000000-0000-0000-0000-000000000000", evRows("z", 1, true), -1)
	assert.ErrorIs(t, err, domain.ErrEmailValidationJobNotFound)
}

// The v55 DDL runs twice without error (a migration is idempotent) and a fresh workspace has the
// same tables an upgraded one gets.
func TestEmailValidationRepo_TheSchemaIsIdempotent(t *testing.T) {
	_, db := newEmailValidationPG(t)
	for _, statement := range schema.EmailValidationTableDefinitions() {
		_, err := db.Exec(statement)
		require.NoError(t, err, statement)
	}
	var tables int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM information_schema.tables WHERE table_name LIKE 'email_validation_%'`).Scan(&tables))
	assert.Equal(t, 7, tables, "jobs, rows, state, daily, the servers' days, pace starts and the Microsoft lane's checks")
}

// The queries a page polls read the small tables and indexes, whatever the number of rows: this
// seeds 50 000 staged rows and prints the plans (EXPLAIN ANALYZE, BUFFERS) of the job list, the
// job status and the live feed, and fails if any of them reads the rows table without an index.
func TestEmailValidationRepo_PolledQueriesStayCheapAt50kRows(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	ctx := context.Background()
	now := time.Now().UTC()

	running := evCreate(t, repo, domain.EmailValidationJobUpload, "big upload", evRows("big", 50000, true))
	for i := 0; i < 5; i++ {
		evCreate(t, repo, domain.EmailValidationJobCheck, fmt.Sprintf("small %d", i), evRows(fmt.Sprintf("s%d_", i), 20, false))
	}
	// Decide some of the big job's rows so the feed has something to read.
	_, err := repo.ProcessStaged(ctx, evWorkspace, 200, func(c []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
		out := make([]domain.EmailValidationDecision, len(c))
		for i := range c {
			out[i] = domain.EmailValidationDecision{RowID: c[i].ID, State: domain.EmailValidationRowRejected, ReasonCode: "invalid", Stage: "probe", CheckedAt: now.Add(time.Duration(i) * time.Second), Day: now.Format("2006-01-02")}
		}
		return out, nil
	})
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE email_validation_jobs; ANALYZE email_validation_rows`)
	require.NoError(t, err)
	var rowCount int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_rows`).Scan(&rowCount))
	require.GreaterOrEqual(t, rowCount, 50000)

	queries := []struct {
		name, sql string
		args      []interface{}
		// forbidden are plan fragments that would mean the query counts or scans rows.
		forbidden []string
	}{
		{"job list", `SELECT ` + emailValidationJobColumns + ` FROM email_validation_jobs ORDER BY created_at DESC LIMIT 50`, nil, []string{"on email_validation_rows"}},
		{"job status (the job's counters)", `SELECT ` + emailValidationJobColumns + ` FROM email_validation_jobs WHERE id = $1`, []interface{}{running.ID}, []string{"on email_validation_rows"}},
		{"rows ahead of a job", `SELECT COALESCE(SUM(n_staged + n_waiting + n_retry), 0) FROM email_validation_jobs WHERE state = 'running' AND created_at < $1 AND id <> $2`, []interface{}{now.Add(time.Hour), running.ID}, []string{"on email_validation_rows"}},
		{"pending per group of the jobs ahead (the ETA)", `SELECT g.key, SUM(g.value::int) FROM email_validation_jobs j, jsonb_each_text(j.pending_groups) g WHERE j.state = 'running' AND j.created_at < $1 AND j.id <> $2 GROUP BY g.key`, []interface{}{now.Add(time.Hour), running.ID}, []string{"on email_validation_rows"}},
		{"pace gate", `SELECT to_char(day, 'YYYY-MM-DD'), probes_today, last_started_at, in_flight_until FROM email_validation_state WHERE id = 1`, nil, []string{"on email_validation_rows"}},
		{"live feed (last 50)", `SELECT ` + emailValidationRowColumns + ` FROM email_validation_rows WHERE job_id = $1 AND checked_at IS NOT NULL ORDER BY checked_at DESC, id DESC LIMIT 50`, []interface{}{running.ID}, []string{"Seq Scan", "Sort", "idx_email_validation_rows_decided"}},
		{"next rows for the rules stage (file order)", `SELECT r.id FROM email_validation_rows r WHERE r.job_id = $1 AND r.state = 'staged' ORDER BY r.row_number, r.id LIMIT 200 FOR UPDATE OF r SKIP LOCKED`, []interface{}{running.ID}, []string{"Seq Scan", "Sort Method"}},
		{"next row to probe (file order)", `SELECT r.id FROM email_validation_rows r WHERE r.job_id = $1 AND (r.state = 'waiting' OR (r.state = 'retry' AND r.retry_at <= $2)) AND r.lane = 'port25' ORDER BY r.row_number, r.id LIMIT 1 FOR UPDATE OF r SKIP LOCKED`, []interface{}{running.ID, now}, []string{"Seq Scan", "Sort Method"}},
		{"next approved rows to insert (file order)", `SELECT r.id FROM email_validation_rows r WHERE r.job_id = $1 AND r.state = 'approved' ORDER BY r.row_number, r.id LIMIT 500 FOR UPDATE OF r SKIP LOCKED`, []interface{}{running.ID}, []string{"Seq Scan", "Sort Method"}},
		{"duplicate check at staging (5000 addresses)", emailValidationExistingSQL, []interface{}{pq.Array(evEmails("big", 5000))}, []string{"Seq Scan on email_validation_rows", "Bitmap Index Scan on idx_email_validation_rows_job"}},
	}
	for _, q := range queries {
		rows, err := db.Query(`EXPLAIN (ANALYZE, BUFFERS) `+q.sql, q.args...)
		require.NoError(t, err, q.name)
		var plan []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			plan = append(plan, line)
		}
		require.NoError(t, rows.Close())
		text := strings.Join(plan, "\n")
		t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s, %d rows in email_validation_rows:\n%s\n", q.name, rowCount, text)
		for _, bad := range q.forbidden {
			assert.NotContains(t, text, bad, q.name)
		}
	}
}

func evEmails(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d@example.test", prefix, i)
	}
	return out
}

// evPart is one part of a file: n rows whose own numbers start at 1, named by part.
func evPart(part string, n int) []domain.EmailValidationNewRow { return evRows(part, n, true) }

// Everything is worked in the order of the FILE, whatever order the rows reached the database in:
// the parts of one upload arrive out of order (the last part first), each naming the lines before
// it, and the rules stage, the probe pick and the report all follow the file's own line numbers,
// not the ids the rows happened to get. A part sent without an offset continues after the lines
// the job holds. A retry that is not due does not hold up the rows behind it; an older job goes
// before a newer one.
func TestEmailValidationRepo_RowsAreWorkedInFileOrderWhateverOrderTheyArrivedIn(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	ctx := context.Background()
	now := time.Now().UTC()
	day := now.Format("2006-01-02")

	// Part 3 (lines 201-300) first, creating the job; then part 1 (lines 1-100); then part 2
	// (lines 101-200); then a part with no offset (lines 301-310).
	job := &domain.EmailValidationJob{Kind: domain.EmailValidationJobUpload, Name: "ordered", ListIDs: []string{"newsletter"}}
	third := evPart("c", 100)
	for i := range third {
		third[i].RowNumber += 200
	}
	_, err := repo.CreateJob(ctx, evWorkspace, job, third)
	require.NoError(t, err)
	_, err = repo.AppendRows(ctx, evWorkspace, job.ID, evPart("a", 100), 0)
	require.NoError(t, err)
	_, err = repo.AppendRows(ctx, evWorkspace, job.ID, evPart("b", 100), 100)
	require.NoError(t, err)
	_, err = repo.AppendRows(ctx, evWorkspace, job.ID, evPart("d", 10), -1)
	require.NoError(t, err)

	// The ids run the wrong way round for line 1 (part 1 was staged after part 3).
	var idOfLine1, idOfLine201 int64
	require.NoError(t, db.QueryRow(`SELECT id FROM email_validation_rows WHERE job_id = $1 AND row_number = 1`, job.ID).Scan(&idOfLine1))
	require.NoError(t, db.QueryRow(`SELECT id FROM email_validation_rows WHERE job_id = $1 AND row_number = 201`, job.ID).Scan(&idOfLine201))
	require.Greater(t, idOfLine1, idOfLine201, "the test only means something when the ids are out of file order")
	var last int
	require.NoError(t, db.QueryRow(`SELECT MAX(row_number) FROM email_validation_rows WHERE job_id = $1`, job.ID).Scan(&last))
	assert.Equal(t, 310, last, "a part with no offset continues after the last line")

	// The rules stage takes the lines in file order, batch after batch; every third line is sent on
	// to the probe, the rest are decided at once.
	var seen []int
	for {
		n, err := repo.ProcessStaged(ctx, evWorkspace, 70, func(c []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
			out := make([]domain.EmailValidationDecision, len(c))
			for i, row := range c {
				seen = append(seen, row.RowNumber)
				state := domain.EmailValidationRowWaiting
				if row.RowNumber%3 != 0 {
					state = domain.EmailValidationRowRejected
				}
				out[i] = domain.EmailValidationDecision{RowID: row.ID, State: state, ReasonCode: "role", Stage: "rules", Lane: domain.EmailValidationLanePort25, CheckedAt: now, Day: day}
			}
			return out, nil
		})
		require.NoError(t, err)
		if n == 0 {
			break
		}
	}
	require.Len(t, seen, 310)
	assert.True(t, evInFileOrder(seen), "the rules stage went through the lines in file order: %v", seen[:20])

	// The probe takes the waiting rows in file order too; line 3 comes back as a retry that is not
	// due yet and the rows behind it are not held up, and when it is due it takes its own turn.
	var probed []int
	probe := func(at time.Time) (bool, error) {
		return repo.ProcessNextProbe(ctx, evWorkspace, at, domain.EmailValidationLanePort25, nil, func(c domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
			probed = append(probed, c.RowNumber)
			if c.RowNumber == 3 && c.Attempts == 0 {
				later := at.Add(30 * time.Minute)
				return domain.EmailValidationDecision{State: domain.EmailValidationRowRetry, Attempts: 1, RetryAt: &later, CheckedAt: at}, nil
			}
			return domain.EmailValidationDecision{State: domain.EmailValidationRowPassed, Result: domain.EmailValidationResultSafe, Stage: "probe", Attempts: c.Attempts + 1, CheckedAt: at, Day: day}, nil
		})
	}
	for i := 0; i < 10; i++ {
		had, err := probe(now)
		require.NoError(t, err)
		require.True(t, had)
	}
	assert.Equal(t, []int{3, 6, 9, 12, 15, 18, 21, 24, 27, 30}, probed, "line 3 went to its retry, the rest went on in file order")
	due := now.Add(31 * time.Minute)
	had, err := probe(due)
	require.NoError(t, err)
	require.True(t, had)
	assert.Equal(t, 3, probed[len(probed)-1], "the retry takes its own turn when it is due, before the later lines")

	// The report reads in file order.
	var reported []int
	require.NoError(t, repo.StreamRows(ctx, evWorkspace, job.ID, func(v domain.EmailValidationRowView) error {
		reported = append(reported, v.Row)
		return nil
	}))
	assert.True(t, evInFileOrder(reported), "the report is in file order")
	assertCountersMatchRows(t, repo, job.ID)

	// Two open uploads: the older one is served first, whatever its lines.
	older := evCreate(t, repo, domain.EmailValidationJobUpload, "older", evRows("o", 3, true))
	time.Sleep(10 * time.Millisecond)
	newer := evCreate(t, repo, domain.EmailValidationJobUpload, "newer", evRows("n", 3, true))
	_, err = db.Exec(`UPDATE email_validation_jobs SET state = 'paused' WHERE id = $1`, job.ID)
	require.NoError(t, err)
	var jobsInOrder []string
	for {
		n, err := repo.ProcessStaged(ctx, evWorkspace, 2, func(c []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
			out := make([]domain.EmailValidationDecision, len(c))
			for i, row := range c {
				jobsInOrder = append(jobsInOrder, row.JobID)
				out[i] = domain.EmailValidationDecision{RowID: row.ID, State: domain.EmailValidationRowRejected, ReasonCode: "role", Stage: "rules", CheckedAt: now, Day: day}
			}
			return out, nil
		})
		require.NoError(t, err)
		if n == 0 {
			break
		}
	}
	assert.Equal(t, []string{older.ID, older.ID, older.ID, newer.ID, newer.ID, newer.ID}, jobsInOrder)
}

func evInFileOrder(numbers []int) bool {
	for i := 1; i < len(numbers); i++ {
		if numbers[i] < numbers[i-1] {
			return false
		}
	}
	return true
}

// A file sent in parts whose first part has nothing to check (every address a contact already, or
// refused) must not close the job on the parts that follow: the job it created is finished, takes
// the next part and goes back to running; a cancelled job takes nothing.
func TestEmailValidationRepo_ALaterPartReopensAJobThatHadNothingToCheck(t *testing.T) {
	repo, _ := newEmailValidationPG(t)
	ctx := context.Background()
	rows := evRows("known", 3, false)
	for i := range rows {
		rows[i].SkippedCode, rows[i].SkippedReason = domain.EmailValidationReasonAlreadyContact, "already a contact"
	}
	job := &domain.EmailValidationJob{Kind: domain.EmailValidationJobUpload, Name: "parts", ListIDs: []string{"newsletter"}}
	_, err := repo.CreateJob(ctx, evWorkspace, job, rows)
	require.NoError(t, err)
	stored := assertCountersMatchRows(t, repo, job.ID)
	assert.Equal(t, domain.EmailValidationJobFinished, stored.State, "nothing to check")
	assert.Equal(t, 3, stored.AlreadyInCRM)

	added, err := repo.AppendRows(ctx, evWorkspace, job.ID, evRows("next", 2, true), 3)
	require.NoError(t, err)
	assert.Equal(t, 2, added)
	stored = assertCountersMatchRows(t, repo, job.ID)
	assert.Equal(t, domain.EmailValidationJobRunning, stored.State, "the next part has addresses to check")
	assert.Nil(t, stored.FinishedAt)
	assert.Equal(t, 5, stored.Total)

	require.NoError(t, repo.CancelJob(ctx, evWorkspace, job.ID, time.Now().UTC()))
	_, err = repo.AppendRows(ctx, evWorkspace, job.ID, evRows("late", 1, true), -1)
	assert.ErrorIs(t, err, domain.ErrEmailValidationJobState)
}

// The way back (v55 round 6): the build before the second part of round 6 (211955fc) still reads and
// WRITES with the new columns, defaults and indexes in place. Its statements are run as it ran
// them - an INSERT that names none of the new columns, a read of the gate and an UPDATE of its whole
// row by the old column list - and going forward again (the migration on its own leftovers) keeps
// what it wrote and the new code reads it.
func TestEmailValidationRepo_ThePreviousBuildsStatementsStillWorkOnTheNewSchema(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// The old gate read (the columns of 211955fc, none of the new ones).
	var probes int
	require.NoError(t, db.QueryRow(`SELECT probes_today FROM email_validation_state WHERE id = 1`).Scan(&probes))
	// The old lane check: a row without a window, the old count by lane alone, the old stop.
	for i := 0; i < 4; i++ {
		_, err := db.Exec(`INSERT INTO email_validation_lane_checks (lane, at, answered) VALUES ('web', $1, FALSE)`, now)
		require.NoError(t, err)
	}
	var of, silent int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*), COUNT(*) FILTER (WHERE NOT answered) FROM (
		SELECT answered FROM email_validation_lane_checks WHERE lane = 'web' AND id > 0 ORDER BY id DESC LIMIT 30) w`).Scan(&of, &silent))
	assert.Equal(t, [2]int{4, 4}, [2]int{of, silent})
	var window string
	require.NoError(t, db.QueryRow(`SELECT lane_window FROM email_validation_lane_checks LIMIT 1`).Scan(&window))
	assert.Equal(t, "a", window, "the default puts an old check in window a")
	// The old stop and the old update of the whole row of the gate, by the old column list.
	res, err := db.Exec(`UPDATE email_validation_state SET day = $1::date, probes_today = 3, last_started_at = $2, in_flight_until = NULL, in_flight_token = NULL,
		web_in_flight_until = NULL, web_in_flight_token = NULL, last_success_at = $2, last_error = NULL, last_error_at = NULL,
		blocked_reason = NULL, blocked_at = NULL, canary_at = $2, canary_ok = TRUE, no_answer_streak = 0, ip_listed_at = NULL, canary_wanted = FALSE,
		web_stopped = TRUE, web_stopped_at = $2, web_stopped_silent = 4, web_stopped_of = 4, web_restarted_at = NULL, web_restarted_by = NULL,
		web_restart_reason = NULL, web_since_check_id = 0 WHERE id = 1`, now.Format("2006-01-02"), now)
	require.NoError(t, err)
	n, _ := res.RowsAffected()
	require.EqualValues(t, 1, n)
	// The old insert of a staged row, and of a job, naming none of the new columns.
	job := evCreate(t, repo, domain.EmailValidationJobUpload, "written by the old build", evRows("old", 2, true))
	_, err = db.Exec(`INSERT INTO email_validation_rows (job_id, row_number, email, contact, state, reason_code, reason, stage, checked_at, provider_group)
		VALUES ($1, 9, 'oldbuild@example.test', NULL, 'rejected', 'invalid', 'The mail server says this mailbox does not exist', 'probe', $2, 'other')`, job.ID, now)
	require.NoError(t, err)

	// Going forward again: the migration runs on its own leftovers, and the data is there.
	for pass := 0; pass < 2; pass++ {
		for _, statement := range schema.EmailValidationTableDefinitions() {
			_, err := db.Exec(statement)
			require.NoError(t, err, statement)
		}
	}
	gate, err := repo.GateState(ctx, evWorkspace, now.Format("2006-01-02"))
	require.NoError(t, err)
	assert.True(t, gate.WebStopped, "what the old build stopped stays stopped")
	assert.Equal(t, 3, gate.ProbesToday)
	assert.Empty(t, gate.Brakes, "no brake before the new code wrote one")
	answers, invalid, err := repo.GroupAnswerWindow(ctx, evWorkspace, domain.EmailValidationGroupOther, 50)
	require.NoError(t, err)
	assert.Equal(t, [2]int{1, 1}, [2]int{answers, invalid}, "the new window reads the invalid the old build wrote")
	result, err := repo.RecordLaneCheck(ctx, evWorkspace, domain.EmailValidationLaneWeb, domain.EmailValidationLaneWindowA, now, true, false, domain.EmailValidationLaneLimits{A: 5, B: 15})
	require.NoError(t, err)
	assert.Equal(t, 5, result.A.Of, "the old checks are counted in window a")
}

// A group asked less than once a minute: its last start counts for its whole window, also when that is
// longer than five minutes, when other groups start checks in between and when the server was
// restarted; what the worker sees beforehand (PaceSnapshot) is what the gate decides.
func TestEmailValidationRepo_ASlowGroupsStartIsRememberedForItsWholeWindow(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	for _, window := range []time.Duration{3 * time.Minute, 10 * time.Minute, domain.EmailValidationMaxPaceWindow} {
		t.Run(window.String(), func(t *testing.T) {
			repo, db := newEmailValidationPG(t)
			windows := map[string]time.Duration{domain.EmailValidationGroupMicrosoft: window}
			ask := func(repo domain.EmailValidationRepository, at time.Time, lane, group string, pace int, in time.Duration) bool {
				t.Helper()
				slot, err := repo.AcquireProbeSlot(ctx, evWorkspace, domain.EmailValidationSlotRequest{Now: at, Lane: lane, Group: group, GroupPace: pace,
					GroupWindow: in, Lease: time.Second, Day: "2026-12-12", Token: at.String()})
				require.NoError(t, err)
				if slot.Acquired {
					require.NoError(t, repo.ReleaseProbeSlot(ctx, evWorkspace, at.String(), false))
				}
				return slot.Acquired
			}
			microsoft := func(repo domain.EmailValidationRepository, at time.Time) bool {
				t.Helper()
				snapshot, err := repo.PaceSnapshot(ctx, evWorkspace, at, windows)
				require.NoError(t, err)
				got := ask(repo, at, domain.EmailValidationLaneWeb, domain.EmailValidationGroupMicrosoft, 1, window)
				assert.Equal(t, snapshot.GroupStarts[domain.EmailValidationGroupMicrosoft] == 0, got, "the snapshot says what the gate decides")
				return got
			}
			require.True(t, microsoft(repo, start))
			// Another provider goes on meanwhile; each of its starts clears out what is old.
			for at := start.Add(30 * time.Second); at.Before(start.Add(window)); at = at.Add(time.Minute) {
				require.True(t, ask(repo, at, domain.EmailValidationLanePort25, domain.EmailValidationGroupGmail, 2, 0))
			}
			restarted := NewEmailValidationRepository(repo.(*emailValidationRepository).workspaceRepo)
			assert.False(t, microsoft(restarted, start.Add(window-time.Second)), "a second too early, after a restart too")
			snapshot, err := restarted.PaceSnapshot(ctx, evWorkspace, start.Add(window-time.Second), windows)
			require.NoError(t, err)
			assert.WithinDuration(t, start, snapshot.OldestStartAt[domain.EmailValidationGroupMicrosoft], time.Millisecond)
			assert.LessOrEqual(t, snapshot.Port25Starts, 1, "the lane still counts in its own minute")
			assert.True(t, microsoft(restarted, start.Add(window)), "due again")

			// What no window needs any more is cleared out.
			require.True(t, ask(restarted, start.Add(window+2*domain.EmailValidationMaxPaceWindow), domain.EmailValidationLanePort25, domain.EmailValidationGroupGmail, 2, 0))
			var kept int
			require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_pace_starts`).Scan(&kept))
			assert.Equal(t, 1, kept)
		})
	}
}

// The fair turns of the port-25 slot read how many people wait per provider group from the jobs' counters (a sum over the
// small jobs table, no row of email_validation_rows) and, while Microsoft is asked two ways at once, how many wait in the
// mail-server lane. The second reads rows, and so is held to an index: with 50 000 rows of which a few thousand wait in three
// lanes, its plan must use the partial index of the waiting rows and no sequential scan of the rows table.
func TestEmailValidationRepo_TheNumbersOfTheFairTurnsAreCheapAt50kRows(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	ctx := context.Background()

	big := evCreate(t, repo, domain.EmailValidationJobUpload, "big upload", evRows("big", 50000, true))
	for i := 0; i < 5; i++ {
		evCreate(t, repo, domain.EmailValidationJobCheck, fmt.Sprintf("small %d", i), evRows(fmt.Sprintf("s%d_", i), 20, false))
	}
	// The file's shape: most of its rows are decided already; about 4 000 still wait, a quarter of them in the mail-server
	// lane, a quarter in the browser's and the rest in port 25.
	_, err := db.Exec(`
		UPDATE email_validation_rows SET state = 'passed', result = 'safe', provider_group = 'gmail', checked_at = now() WHERE job_id = $1`, big.ID)
	require.NoError(t, err)
	_, err = db.Exec(`
		UPDATE email_validation_rows SET state = 'waiting', provider_group = 'microsoft', checked_at = NULL, result = NULL,
			lane = CASE (row_number / 12) % 4 WHEN 0 THEN 'ms_mail' WHEN 1 THEN 'web' ELSE 'port25' END
		WHERE job_id = $1 AND row_number % 12 = 0`, big.ID)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE email_validation_jobs SET pending_groups = jsonb_build_object('microsoft', (SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state = 'waiting')) WHERE id = $1`, big.ID)
	require.NoError(t, err)
	_, err = db.Exec(`ANALYZE email_validation_jobs; ANALYZE email_validation_rows`)
	require.NoError(t, err)

	byGroup, err := repo.RunningPendingByGroup(ctx, evWorkspace)
	require.NoError(t, err)
	var waitingAll int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_rows WHERE state = 'waiting'`).Scan(&waitingAll))
	assert.Equal(t, waitingAll, byGroup["microsoft"])
	var inLane, waiting int
	inLane, err = repo.RunningPendingInLane(ctx, evWorkspace, domain.EmailValidationLaneMicrosoftMail)
	require.NoError(t, err)
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM email_validation_rows WHERE state = 'waiting' AND lane = 'ms_mail'`).Scan(&waiting))
	assert.Equal(t, waiting, inLane, "what the query counts is the waiting rows of the lane")
	assert.Positive(t, inLane)

	for _, q := range []struct {
		name, sql string
		args      []interface{}
		forbidden []string
		required  []string
	}{
		{"pending per group of the running jobs (the fair turns' people)", `SELECT g.key, SUM(g.value::int) FROM email_validation_jobs j, jsonb_each_text(j.pending_groups) g WHERE j.state = 'running' GROUP BY g.key`, nil, []string{"on email_validation_rows"}, nil},
		{"people who wait in the mail-server lane", runningPendingInLaneSQL, []interface{}{domain.EmailValidationLaneMicrosoftMail}, []string{"Seq Scan on email_validation_rows"}, []string{"idx_email_validation_rows_probe_order"}},
	} {
		rows, err := db.Query(`EXPLAIN (ANALYZE, BUFFERS) `+q.sql, q.args...)
		require.NoError(t, err, q.name)
		var plan []string
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			plan = append(plan, line)
		}
		require.NoError(t, rows.Close())
		text := strings.Join(plan, "\n")
		t.Logf("EXPLAIN (ANALYZE, BUFFERS) %s, %d rows in email_validation_rows:\n%s\n", q.name, 50100, text)
		for _, bad := range q.forbidden {
			assert.NotContains(t, text, bad, q.name)
		}
		for _, want := range q.required {
			assert.Contains(t, text, want, q.name)
		}
	}
}

// The slot's number is the request's LanePace: 8 starts fit in a minute and the ninth waits until the first has left the
// minute; 16 is the most a save takes, and a number out of 1 to 16 is 4.
func TestEmailValidationRepo_TheSlotLetsLanePaceStartsInAMinute(t *testing.T) {
	for _, c := range []struct{ pace, most int }{{8, 8}, {16, 16}, {7, 7}, {0, 4}, {17, 4}, {-2, 4}} {
		t.Run(fmt.Sprintf("pace %d", c.pace), func(t *testing.T) {
			repo, db := newEmailValidationPG(t)
			ctx := context.Background()
			now := time.Now().UTC()
			ask := func(at time.Time, token string) bool {
				slot, err := repo.AcquireProbeSlot(ctx, evWorkspace, domain.EmailValidationSlotRequest{Now: at, Lane: domain.EmailValidationLanePort25,
					LanePace: c.pace, Group: domain.EmailValidationGroupOther, GroupPace: domain.EmailValidationMaxGroupPacePerMinute,
					Lease: 105 * time.Second, Day: "2026-12-12", Token: token, DontCount: true})
				require.NoError(t, err)
				if slot.Acquired {
					// one probe at a time: this one is over at once
					require.NoError(t, repo.ReleaseProbeSlot(ctx, evWorkspace, token, false))
				}
				return slot.Acquired
			}
			// The rolling count is the hard ceiling, and it is tested alone: the starts are written as the version before the bucket made them (one a
			// second, which the gate's bucket would not let through), so that what refuses the next one within the minute is the count and not the bucket.
			for i := 0; i < c.most; i++ {
				_, err := db.Exec(`INSERT INTO email_validation_pace_starts (started_at, lane, provider_group, server) VALUES ($1, 'port25', $2, 1)`,
					now.Add(time.Duration(i)*time.Second), domain.EmailValidationGroupOther)
				require.NoError(t, err)
			}
			assert.False(t, ask(now.Add(time.Duration(c.most)*time.Second), "over"), "start %d within the minute is refused", c.most+1)
			assert.False(t, ask(now.Add(59*time.Second), "still"), "the first is still in the minute")
			assert.True(t, ask(now.Add(61*time.Second), "later"), "the first has left the minute")
		})
	}
}
