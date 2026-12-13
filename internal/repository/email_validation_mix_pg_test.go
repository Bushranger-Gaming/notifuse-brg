package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What ProcessApproved reads from an upload's counters to mix in the people without a check: 10 of them
// are ready, and 8 of the 16 people who need a check are decided unless a case says otherwise. The rows
// and the counters are written as the worker leaves them.
func TestEmailValidationRepo_UncheckedPeopleTakenFromTheCounters(t *testing.T) {
	for _, c := range []struct {
		name    string
		mix     domain.EmailValidationMix
		passed  int
		rejects string
		pending string
		state   string
		want    int
	}{
		{"half of the checked ones are decided", domain.EmailValidationMix{}, 8, `{}`, `{"gmail": 8}`, "running", 5},
		{"a reject by a check counts, one by the rules does not", domain.EmailValidationMix{}, 4, `{"invalid": 2, "full_mailbox": 1, "no_answer": 1, "typo_domain": 40, "kept_stricter": 9}`, `{"gmail": 8}`, "running", 5},
		{"people of a provider that is off are no checks to wait for", domain.EmailValidationMix{Off: []string{"yahoo"}}, 8, `{}`, `{"gmail": 8, "yahoo": 500}`, "running", 5},
		{"nor those of one that stands still", domain.EmailValidationMix{Still: []string{"microsoft"}}, 8, `{}`, `{"gmail": 8, "microsoft": 500}`, "running", 5},
		{"a paused upload takes none", domain.EmailValidationMix{}, 8, `{}`, `{}`, "paused", 0},
		{"nobody is left to check", domain.EmailValidationMix{}, 8, `{}`, `{}`, "running", 10},
	} {
		t.Run(c.name, func(t *testing.T) {
			repo, db := newEmailValidationPG(t)
			ctx, now := context.Background(), time.Now().UTC()
			job := evCreate(t, repo, domain.EmailValidationJobUpload, "mix", evRows("m", 10, true))
			_, err := db.Exec(`UPDATE email_validation_rows SET state = 'approved', result = 'not_checked', checked_at = NOW() WHERE job_id = $1`, job.ID)
			require.NoError(t, err)
			_, err = db.Exec(`UPDATE email_validation_jobs SET n_staged = 0, n_approved = 10, n_not_checked = 10, n_passed_safe = $2, rejects = $3, pending_groups = $4, state = $5 WHERE id = $1`,
				job.ID, c.passed, c.rejects, c.pending, c.state)
			require.NoError(t, err)
			taken, err := repo.ProcessApproved(ctx, evWorkspace, 100, c.mix, now, now.Format("2006-01-02"), nil, func(_ *sql.Tx, rows []domain.EmailValidationClaimedRow) (map[int64]domain.EmailValidationInsertOutcome, error) {
				for i := 1; i < len(rows); i++ {
					assert.Less(t, rows[i-1].RowNumber, rows[i].RowNumber, "in the file's order")
				}
				return nil, nil
			})
			require.NoError(t, err)
			assert.Equal(t, c.want, taken)
		})
	}
}

// Two workers at the same moment see the same room: only one of them takes it.
func TestEmailValidationRepo_TwoWorkersTakeTheRoomOnce(t *testing.T) {
	repo, db := newEmailValidationPG(t)
	ctx, now := context.Background(), time.Now().UTC()
	job := evCreate(t, repo, domain.EmailValidationJobUpload, "mix", evRows("m", 10, true))
	_, err := db.Exec(`UPDATE email_validation_rows SET state = 'approved', result = 'not_checked', checked_at = NOW() WHERE job_id = $1`, job.ID)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE email_validation_jobs SET n_staged = 0, n_approved = 10, n_not_checked = 10, n_passed_safe = 5, pending_groups = '{"gmail": 5}' WHERE id = $1`, job.ID)
	require.NoError(t, err)
	second := -1
	first, err := repo.ProcessApproved(ctx, evWorkspace, 100, domain.EmailValidationMix{}, now, now.Format("2006-01-02"), nil, func(*sql.Tx, []domain.EmailValidationClaimedRow) (map[int64]domain.EmailValidationInsertOutcome, error) {
		second, err = repo.ProcessApproved(ctx, evWorkspace, 100, domain.EmailValidationMix{}, now, now.Format("2006-01-02"), nil, func(*sql.Tx, []domain.EmailValidationClaimedRow) (map[int64]domain.EmailValidationInsertOutcome, error) {
			return nil, nil
		})
		require.NoError(t, err)
		return nil, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 5, first)
	assert.Equal(t, 0, second)
}
