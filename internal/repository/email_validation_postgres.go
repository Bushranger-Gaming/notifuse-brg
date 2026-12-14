package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// emailValidationRepository stores the verified upload pipeline (v55): jobs with counters kept on
// the row, their rows, the pace gate and the day roll-up. Every decision about a row and the
// counters it moves are written in one transaction, so the counters a page polls are always the
// rows' own numbers.
type emailValidationRepository struct {
	workspaceRepo domain.WorkspaceRepository
	// server is the checker server this repository is bound to (0 reads as 1, the server there always was). peers says another server can ask
	// right now (set by the worker for the pass): see ForServer and WithPeers.
	server int
	peers  bool
	// askedHost is the address (scheme, host and port) what this repository writes was asked through; see WithAskedHost.
	askedHost string
	// ableSet says able (the servers that can ask now) was told; see WithAbleServers.
	ableSet bool
	able    []int
}

// The rules of several checker servers (the owner, 13 Dec 2026: any number of them; nothing here knows how many). Written once, here, before the
// code that follows them; every statement below that says which server it is for says it by the bound number.
//
//	R1  Everything a server learns is its own: lease, pace windows, control inbox, made-up controls, refusals in a row, silent windows, stops, rests,
//	    brake, block list, blocked reason, proof pending, last success and error. They live in the server's own row of email_validation_state
//	    (id = the server), its own pace starts and lane checks (column server). A stop, a rest or a pause of one never touches another's row.
//	R2  A refusal is confirmed only by a good answer of the same server: ConfirmMailInvalid, NewestMailInvalidAt, HasMailInvalidWaiting,
//	    releaseMailInvalidWaiting, the housekeeping lanes (confirmed, released) and countRejectedBefore take only rows with server = the bound one,
//	    and so does the brake's window. So the trust guard of a reject is the guard of the server that refused.
//	R3  A proven spell on server S takes back what S noted and nothing else: the notes (ms_invalid_once) whose first_server is S and whose time has
//	    not come, the first confirmations with server S, and it makes the second confirmations with server S second checks again. A second refusal
//	    S gave on a note of another server: the note stays, the second refusal goes. A note of S that was due already stays.
//	R4  The second check goes to whichever server is free: a first no of server 1 (confirmed by a good answer of 1) and a second no of server 2
//	    (confirmed by a good answer of 2) is a reject: two addresses were refused, each while its server was answered.
//	R6  With one server able to ask (peers false) a stop, a resume and a start by hand move the second checks exactly as before. With another server
//	    able to ask they are not moved: the server that rested does not ask second checks before RetryAfterRest after it went on (a condition in its
//	    own claim), and the second confirmations and second waits its own stop turns into second checks are due 2 hours after the stop, not after the
//	    rest.
//	R7  The daily cap is one number over all servers, checked and counted atomically: AcquireProbeSlot locks the state rows in the order of their id
//	    and adds their counts of the day. R8 the same for the people passed because Microsoft accepts everything (PassAcceptsAll).
//	R9  Never more than a server's own checks_per_minute in any 60 seconds on that server (its own pace starts).
//
// Order of locks, for every transaction that takes them: the addresses of the people it may block first (lockEmailAddresses, the one global order of every
// writer of contact_lists), the state rows (in the order of their id), then the jobs whose counters it moves (in the
// order of their id: lockJobsInOrder), then email rows with FOR UPDATE SKIP LOCKED, never the other way round. The counters of the jobs are written
// after the brake is refreshed and the rows are written, and the day counts (email_validation_server_days) after them (B4); AcquireProbeSlot has no job,
// so its write of the day's starts stays where it is. Two transactions that move the counters of the same jobs (two releases, a stop
// and a decision, of different servers) so wait for each other in one direction only: the one that holds the lower job holds them all. A transaction that holds email rows (the claim of a check) takes no state row lock that waits for another transaction that
// wants email rows: every statement that wants email rows after a state row skips locked ones and never waits for them. The one exception is the refusal
// that rides with its row (noteMailInvalidWithRow, inside the claiming transaction): it locks its OWN server's state row while holding the claimed email
// row, which cannot wait for a transaction that wants email rows (those skip locked ones), so the deadlock this order exists to prevent cannot form.

// NewEmailValidationRepository creates the PostgreSQL email validation repository.
func NewEmailValidationRepository(workspaceRepo domain.WorkspaceRepository) domain.EmailValidationRepository {
	return &emailValidationRepository{workspaceRepo: workspaceRepo}
}

// ForServer is this repository bound to server n: every statement on email_validation_state is for its row, every read and write of the pace
// starts and the lane checks for its server, and the statements on rows follow the rules above. n = 1 (or less) is the server there always was.
func (r *emailValidationRepository) ForServer(n int) domain.EmailValidationRepository {
	c := *r
	c.server = n
	return &c
}

// WithPeers says whether another server can ask right now (R6): the same repository, with that fact.
func (r *emailValidationRepository) WithPeers(othersCanAsk bool) domain.EmailValidationRepository {
	c := *r
	c.peers = othersCanAsk
	return &c
}

// WithAbleServers says which servers can ask right now: see the interface.
func (r *emailValidationRepository) WithAbleServers(ids []int) domain.EmailValidationRepository {
	c := *r
	c.ableSet, c.able = true, slices.Clone(ids)
	return &c
}

// WithAskedHost says that what the repository writes is what a check asked through this address learned: see the interface.
func (r *emailValidationRepository) WithAskedHost(host string) domain.EmailValidationRepository {
	c := *r
	c.askedHost = host
	return &c
}

// staleAddress says the row of the bound server last asked through another address than the one this repository's writes were asked through:
// another process has seen the new address and forgotten what the row learned (ForgetAddress), so an answer of the old address is read as nobody's.
// It takes the row's lock (and holds it to the end of the transaction), so that ForgetAddress, which takes it too, can not come in between the look
// and the write. An empty host, and a row that never asked, are never "another".
func (r *emailValidationRepository) staleAddress(ctx context.Context, tx *sql.Tx) (bool, error) {
	if r.askedHost == "" {
		return false, nil
	}
	var known sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT asked_host FROM email_validation_state WHERE id = `+r.sid()+` FOR UPDATE`).Scan(&known); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return known.Valid && known.String != "" && known.String != r.askedHost, nil
}

// serverID is the number of the bound server.
func (r *emailValidationRepository) serverID() int {
	if r.server < 1 {
		return 1
	}
	return r.server
}

// sid is the bound server as SQL text (a number of ours, never a value of a request).
func (r *emailValidationRepository) sid() string { return strconv.Itoa(r.serverID()) }

func (r *emailValidationRepository) db(ctx context.Context, workspaceID string) (*sql.DB, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	return db, nil
}

// insertChunk is how many rows one INSERT carries.
const emailValidationInsertChunk = 2000

const emailValidationJobColumns = `id, kind, name, content_hash, list_ids, state, created_by, created_at, updated_at, finished_at,
	total, n_staged, n_waiting, n_retry, n_approved, n_passed_safe, n_passed_risky, n_skipped, n_not_checked, n_rejected, n_cancelled, rejects,
	existing_contacts, n_already_in_crm, pending_groups, n_suppressed`

type rowScanner interface{ Scan(dest ...any) error }

func scanEmailValidationJob(s rowScanner) (*domain.EmailValidationJob, error) {
	var job domain.EmailValidationJob
	var rejects, pending []byte
	var finished sql.NullTime
	if err := s.Scan(&job.ID, &job.Kind, &job.Name, &job.ContentHash, pq.Array(&job.ListIDs), &job.State, &job.CreatedBy,
		&job.CreatedAt, &job.UpdatedAt, &finished,
		&job.Total, &job.Staged, &job.Waiting, &job.Retry, &job.Approved, &job.PassedSafe, &job.PassedRisky,
		&job.Skipped, &job.NotChecked, &job.Rejected, &job.Cancelled, &rejects, &job.ExistingContacts, &job.AlreadyInCRM, &pending, &job.Suppressed); err != nil {
		return nil, err
	}
	if finished.Valid {
		t := finished.Time
		job.FinishedAt = &t
	}
	job.PendingGroups = map[string]int{}
	if len(pending) > 0 {
		if err := json.Unmarshal(pending, &job.PendingGroups); err != nil {
			return nil, fmt.Errorf("failed to read the job's pending counts: %w", err)
		}
	}
	job.RejectReasons = map[string]int{}
	if len(rejects) > 0 {
		if err := json.Unmarshal(rejects, &job.RejectReasons); err != nil {
			return nil, fmt.Errorf("failed to read the job's reject counts: %w", err)
		}
	}
	job.KeptStricter = job.RejectReasons[keptStricterKey]
	delete(job.RejectReasons, keptStricterKey)
	job.CheckedRecently = job.RejectReasons[checkedRecentlyKey]
	delete(job.RejectReasons, checkedRecentlyKey)
	return &job, nil
}

// keptStricterKey is where the job's counters keep how many people kept a stricter protection. It
// sits beside the reject reasons, which are the job's one open set of counters, and is no reason:
// the job is read without it.
const keptStricterKey = "kept_stricter"

// checkedRecentlyKey is the same for the people decided by a mailbox check already on record.
const checkedRecentlyKey = "checked_recently"

// TightenJobRows: see the interface. The rows come first: one the worker is inserting is waited for
// and is then found inserted, so its contact is written by the second step.
func (r *emailValidationRepository) TightenJobRows(ctx context.Context, workspaceID, jobID string, strict map[string]map[string]string, protection domain.ContactProtection) error {
	return dbCause(r.tightenJobRows(ctx, workspaceID, jobID, strict, protection))
}

func (r *emailValidationRepository) tightenJobRows(ctx context.Context, workspaceID, jobID string, strict map[string]map[string]string, protection domain.ContactProtection) error {
	if len(strict) == 0 {
		return nil
	}
	values, err := json.Marshal(strict)
	if err != nil {
		return err
	}
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_validation_rows r SET contact = r.contact || s.value
		FROM jsonb_each($2::jsonb) s
		WHERE r.job_id = $1 AND r.email = s.key AND r.contact IS NOT NULL AND NOT r.contact @> s.value`, jobID, string(values)); err != nil {
		return fmt.Errorf("failed to tighten the rows of an upload: %w", err)
	}
	for _, field := range protection {
		// The column is one of the contact's own custom fields (ContactProtection), never text of a caller.
		if _, err := tx.ExecContext(ctx, `
			UPDATE contacts c SET `+field.Field+` = s.value->>$3, updated_at = NOW(), db_updated_at = NOW()
			FROM jsonb_each($2::jsonb) s
			JOIN email_validation_rows r ON r.job_id = $1 AND r.email = s.key AND r.state = 'passed'
			WHERE c.email = s.key AND s.value ? $3 AND NOT (lower(btrim(COALESCE(c.`+field.Field+`::text, ''))) = ANY($4::text[]))`,
			jobID, string(values), field.Field, pq.Array(field.Spellings)); err != nil {
			return fmt.Errorf("failed to tighten the contacts of an upload: %w", err)
		}
	}
	return tx.Commit()
}

// ---- staging -------------------------------------------------------------------------------------

// dbCause names what a database refused without quoting what it was asked: a PostgreSQL error's
// message and detail may carry a value (an address in a key, a JSON token), so what a caller may
// log is its code, its condition and the table, column or constraint it names. Any other error
// (a cancelled context, a closed connection) is returned as it is.
func dbCause(err error) error {
	var pqErr *pq.Error
	if err == nil || !errors.As(err, &pqErr) {
		return err
	}
	cause := fmt.Sprintf("database error %s (%s)", pqErr.Code, pqErr.Code.Name())
	for _, named := range []struct{ label, value string }{{"table", pqErr.Table}, {"column", pqErr.Column}, {"constraint", pqErr.Constraint}} {
		if named.value != "" {
			cause += fmt.Sprintf(", %s %s", named.label, named.value)
		}
	}
	return errors.New(cause)
}

func (r *emailValidationRepository) ExistingUploadAddresses(ctx context.Context, workspaceID string, emails []string) (map[string]struct{}, error) {
	found, err := r.existingUploadAddresses(ctx, workspaceID, emails)
	return found, dbCause(err)
}

func (r *emailValidationRepository) StagingFacts(ctx context.Context, workspaceID string, emails []string, wantContacts bool) (map[string]struct{}, map[string]string, error) {
	contacts, suppressed, err := r.stagingFacts(ctx, workspaceID, emails, wantContacts)
	return contacts, suppressed, dbCause(err)
}

func (r *emailValidationRepository) FindUploadByHash(ctx context.Context, workspaceID, hash string) (*domain.EmailValidationJob, error) {
	job, err := r.findUploadByHash(ctx, workspaceID, hash)
	return job, dbCause(err)
}

func (r *emailValidationRepository) CreateJob(ctx context.Context, workspaceID string, job *domain.EmailValidationJob, rows []domain.EmailValidationNewRow) (int, error) {
	n, err := r.createJob(ctx, workspaceID, job, rows)
	return n, dbCause(err)
}

func (r *emailValidationRepository) AppendRows(ctx context.Context, workspaceID, jobID string, rows []domain.EmailValidationNewRow, rowOffset int) (int, error) {
	n, err := r.appendRows(ctx, workspaceID, jobID, rows, rowOffset)
	return n, dbCause(err)
}

// emailValidationExistingSQL finds the addresses an upload job already holds. The rows are found
// by address first (the partial index on email), whatever the size of the jobs, and only then
// matched to a job's kind: without the materialised step the planner walks every row of a big job.
const emailValidationExistingSQL = `
	WITH hits AS MATERIALIZED (
		SELECT email, job_id FROM email_validation_rows WHERE email = ANY($1) AND ((state NOT IN ('cancelled', 'skipped') AND NOT (state = 'rejected' AND reason_code = 'in_doubt')) OR reason_code = 'suppressed')
	)
	SELECT DISTINCT h.email FROM hits h JOIN email_validation_jobs j ON j.id = h.job_id WHERE j.kind = 'upload'`

func (r *emailValidationRepository) existingUploadAddresses(ctx context.Context, workspaceID string, emails []string) (map[string]struct{}, error) {
	found := make(map[string]struct{})
	if len(emails) == 0 {
		return found, nil
	}
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	for start := 0; start < len(emails); start += 5000 {
		end := start + 5000
		if end > len(emails) {
			end = len(emails)
		}
		rows, err := db.QueryContext(ctx, emailValidationExistingSQL, pq.Array(emails[start:end]))
		if err != nil {
			return nil, fmt.Errorf("failed to look up addresses already in an upload: %w", err)
		}
		for rows.Next() {
			var email string
			if err := rows.Scan(&email); err != nil {
				_ = rows.Close()
				return nil, err
			}
			found[email] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return found, nil
}

// StagingFacts is the one question a stage batch asks the workspace about its addresses: which are
// contacts already (primary-key lookup of contacts.email, which holds lower-cased addresses) and
// which sit on the suppression list. One query each, however many addresses the batch holds.
func (r *emailValidationRepository) stagingFacts(ctx context.Context, workspaceID string, emails []string, wantContacts bool) (map[string]struct{}, map[string]string, error) {
	contacts := map[string]struct{}{}
	suppressed := map[string]string{}
	if len(emails) == 0 {
		return contacts, suppressed, nil
	}
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT email, CASE WHEN source LIKE '`+domain.EmailSuppressionSourceManualPrefix+`%' THEN '`+domain.EmailSuppressionSourceManualPrefix+`' ELSE cause END
		FROM email_suppressions WHERE email = ANY($1)`, pq.Array(emails))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to look up the suppression list: %w", err)
	}
	for rows.Next() {
		var email, cause string
		if err := rows.Scan(&email, &cause); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		suppressed[email] = cause
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, err
	}
	_ = rows.Close()
	if !wantContacts {
		return contacts, suppressed, nil
	}
	rows, err = db.QueryContext(ctx, `SELECT email FROM contacts WHERE email = ANY($1)`, pq.Array(emails))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to look up the existing contacts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, nil, err
		}
		contacts[email] = struct{}{}
	}
	return contacts, suppressed, rows.Err()
}

func (r *emailValidationRepository) findUploadByHash(ctx context.Context, workspaceID, hash string) (*domain.EmailValidationJob, error) {
	if hash == "" {
		return nil, nil
	}
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	job, err := scanEmailValidationJob(db.QueryRowContext(ctx, `
		SELECT `+emailValidationJobColumns+` FROM email_validation_jobs
		WHERE content_hash = $1 AND kind = 'upload' AND state <> 'cancelled'
		ORDER BY created_at DESC LIMIT 1`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look up an upload by content hash: %w", err)
	}
	return job, nil
}

// rowCounts is what a batch of inserted rows adds to a job's counters.
type rowCounts struct {
	staged       int
	rejected     int
	alreadyInCRM int
	suppressed   int
	rejects      map[string]int
	// pending is the staged rows per provider group.
	pending map[string]int
}

// insertRows writes rows of a job in chunks inside tx and returns what was new. A row whose
// address the job already holds is skipped.
func insertEmailValidationRows(ctx context.Context, tx *sql.Tx, jobID string, rows []domain.EmailValidationNewRow) (rowCounts, error) {
	counts := rowCounts{rejects: map[string]int{}, pending: map[string]int{}}
	for start := 0; start < len(rows); start += emailValidationInsertChunk {
		end := start + emailValidationInsertChunk
		if end > len(rows) {
			end = len(rows)
		}
		chunk := rows[start:end]
		numbers := make([]int64, len(chunk))
		emails := make([]string, len(chunk))
		contacts := make([]string, len(chunk))
		states := make([]string, len(chunk))
		codes := make([]string, len(chunk))
		reasons := make([]string, len(chunk))
		checked := make([]string, len(chunk))
		groups := make([]string, len(chunk))
		for i, row := range chunk {
			numbers[i] = int64(row.RowNumber)
			groups[i] = row.ProviderGroup
			if groups[i] == "" {
				groups[i] = domain.EmailValidationGroupOther
			}
			emails[i] = row.Email
			contacts[i] = string(row.Contact)
			states[i] = domain.EmailValidationRowStaged
			if row.SkippedCode != "" {
				// Already a contact: nothing was checked, so there is no checked time and no
				// contact is kept.
				states[i] = domain.EmailValidationRowSkipped
				codes[i] = row.SkippedCode
				reasons[i] = row.SkippedReason
				contacts[i] = ""
			} else if row.RejectedCode != "" {
				states[i] = domain.EmailValidationRowRejected
				codes[i] = row.RejectedCode
				reasons[i] = row.RejectedReason
				at := row.CheckedAt
				if at.IsZero() {
					at = time.Now()
				}
				checked[i] = at.UTC().Format(time.RFC3339Nano)
			}
		}
		inserted, err := tx.QueryContext(ctx, `
			INSERT INTO email_validation_rows (job_id, row_number, email, contact, state, reason_code, reason, stage, checked_at, provider_group)
			SELECT $1, t.rn, t.email, NULLIF(t.contact, '')::jsonb, t.state, NULLIF(t.code, ''), NULLIF(t.reason, ''),
			       CASE WHEN t.state IN ('rejected', 'skipped') THEN 'rules' END, NULLIF(t.checked_at, '')::timestamptz, t.provider_group
			FROM unnest($2::bigint[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[])
			     AS t(rn, email, contact, state, code, reason, checked_at, provider_group)
			ON CONFLICT (job_id, email) DO NOTHING
			RETURNING state, COALESCE(reason_code, ''), provider_group`,
			jobID, pq.Array(numbers), pq.Array(emails), pq.Array(contacts), pq.Array(states), pq.Array(codes), pq.Array(reasons), pq.Array(checked), pq.Array(groups))
		if err != nil {
			return counts, fmt.Errorf("failed to stage rows: %w", err)
		}
		for inserted.Next() {
			var state, code, group string
			if err := inserted.Scan(&state, &code, &group); err != nil {
				_ = inserted.Close()
				return counts, err
			}
			if state == domain.EmailValidationRowRejected {
				counts.rejected++
				counts.rejects[code]++
			} else if state == domain.EmailValidationRowSkipped {
				if code == domain.EmailValidationReasonSuppressed {
					counts.suppressed++
				} else {
					counts.alreadyInCRM++
				}
			} else {
				counts.staged++
				counts.pending[group]++
			}
		}
		if err := inserted.Err(); err != nil {
			_ = inserted.Close()
			return counts, err
		}
		_ = inserted.Close()
	}
	return counts, nil
}

// existingContactsOf is the stored rule: skip unless the caller named update.
func existingContactsOf(mode string) string {
	if mode == domain.ExistingContactsUpdate {
		return domain.ExistingContactsUpdate
	}
	return domain.ExistingContactsSkip
}

func (r *emailValidationRepository) createJob(ctx context.Context, workspaceID string, job *domain.EmailValidationJob, rows []domain.EmailValidationNewRow) (int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if job.ID == "" {
		job.ID = uuid.New().String()
	}
	listIDs := job.ListIDs
	if listIDs == nil {
		listIDs = []string{}
	}
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO email_validation_jobs (id, kind, name, content_hash, list_ids, state, created_by, existing_contacts)
		VALUES ($1, $2, $3, $4, $5, 'running', $6, $7)
		RETURNING created_at, updated_at`,
		job.ID, job.Kind, job.Name, job.ContentHash, pq.Array(listIDs), job.CreatedBy, existingContactsOf(job.ExistingContacts)).Scan(&job.CreatedAt, &job.UpdatedAt); err != nil {
		return 0, fmt.Errorf("failed to create the job: %w", err)
	}
	job.State = domain.EmailValidationJobRunning

	counts, err := insertEmailValidationRows(ctx, tx, job.ID, rows)
	if err != nil {
		return 0, err
	}
	if err := applyStagedCounts(ctx, tx, job.ID, job.Kind, stagingDay(rows), counts); err != nil {
		return 0, err
	}
	// A job whose every row was rejected at staging has nothing left to do.
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_validation_jobs SET state = 'finished', finished_at = NOW()
		WHERE id = $1 AND state = 'running' AND n_staged + n_waiting + n_retry + n_approved = 0`, job.ID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("failed to commit the staged rows: %w", err)
	}
	return counts.staged + counts.rejected + counts.alreadyInCRM + counts.suppressed, nil
}

func (r *emailValidationRepository) appendRows(ctx context.Context, workspaceID, jobID string, rows []domain.EmailValidationNewRow, rowOffset int) (int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var state, kind string
	err = tx.QueryRowContext(ctx, `SELECT state, kind FROM email_validation_jobs WHERE id = $1 FOR UPDATE`, jobID).Scan(&state, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, domain.ErrEmailValidationJobNotFound
	}
	if err != nil {
		return 0, err
	}
	// A job that finished because the part it was created with had nothing left to check (every
	// address already a contact, refused or unusable) is still the job of the file whose other
	// parts are on their way: it takes them and goes back to running.
	if kind != domain.EmailValidationJobUpload || (state != domain.EmailValidationJobRunning && state != domain.EmailValidationJobPaused && state != domain.EmailValidationJobFinished) {
		return 0, domain.ErrEmailValidationJobState
	}
	// A part sent without a row offset continues after the last line the job holds (the job row
	// is locked, so two parts cannot take the same numbers); a part that names its offset keeps
	// its place in the file, whatever order the parts arrive in.
	if rowOffset < 0 {
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(row_number), 0) FROM email_validation_rows WHERE job_id = $1`, jobID).Scan(&rowOffset); err != nil {
			return 0, fmt.Errorf("failed to read the job's last line: %w", err)
		}
	}
	shifted := make([]domain.EmailValidationNewRow, len(rows))
	copy(shifted, rows)
	for i := range shifted {
		shifted[i].RowNumber += rowOffset
	}
	counts, err := insertEmailValidationRows(ctx, tx, jobID, shifted)
	if err != nil {
		return 0, err
	}
	if err := applyStagedCounts(ctx, tx, jobID, kind, stagingDay(rows), counts); err != nil {
		return 0, err
	}
	if state == domain.EmailValidationJobFinished && counts.staged > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE email_validation_jobs SET state = 'running', finished_at = NULL WHERE id = $1 AND state = 'finished'`, jobID); err != nil {
			return 0, fmt.Errorf("failed to reopen the job: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return counts.staged + counts.rejected + counts.alreadyInCRM + counts.suppressed, nil
}

// stagingDay is the UTC day the rows of a staging batch are rolled up under.
func stagingDay(rows []domain.EmailValidationNewRow) string {
	for _, row := range rows {
		if row.Day != "" {
			return row.Day
		}
	}
	return ""
}

// applyStagedCounts adds a staging batch to the job's counters, and the addresses decided at
// staging (refused, or left alone because they are contacts already) to the day roll-up the 30-day
// totals read.
func applyStagedCounts(ctx context.Context, tx *sql.Tx, jobID, kind, day string, counts rowCounts) error {
	rejects, err := json.Marshal(counts.rejects)
	if err != nil {
		return err
	}
	pendingJSON, err := json.Marshal(counts.pending)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_validation_jobs SET
			total = total + $2, n_staged = n_staged + $3, n_rejected = n_rejected + $4, n_already_in_crm = n_already_in_crm + $6,
			n_suppressed = n_suppressed + $8,
			rejects = `+mergeRejectsSQL+`,
			pending_groups = `+mergePendingSQL(7)+`,
			updated_at = NOW()
		WHERE id = $1`, jobID, counts.staged+counts.rejected+counts.alreadyInCRM+counts.suppressed, counts.staged, counts.rejected, string(rejects), counts.alreadyInCRM, string(pendingJSON), counts.suppressed); err != nil {
		return fmt.Errorf("failed to update the job counters: %w", err)
	}
	if day == "" {
		return nil
	}
	cells := map[rollupKey]int{}
	for code, n := range counts.rejects {
		cells[rollupKey{day, kind, "rejected", code}] += n
	}
	if counts.alreadyInCRM > 0 {
		cells[rollupKey{day, kind, "already_in_crm", ""}] += counts.alreadyInCRM
	}
	if counts.suppressed > 0 {
		cells[rollupKey{day, kind, "suppressed", ""}] += counts.suppressed
	}
	for key, n := range cells {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO email_validation_daily (day, kind, outcome, code, n) VALUES ($1::date, $2, $3, $4, $5)
			ON CONFLICT (day, kind, outcome, code) DO UPDATE SET n = email_validation_daily.n + EXCLUDED.n`,
			key.day, key.kind, key.outcome, key.code, n); err != nil {
			return fmt.Errorf("failed to roll the staged rows up: %w", err)
		}
	}
	return nil
}

// mergeRejectsSQL adds the reason counts of $5 (a JSON object of integers) to the job's rejects.
const mergeRejectsSQL = `(SELECT COALESCE(jsonb_object_agg(k, COALESCE((rejects->>k)::int, 0) + COALESCE(($5::jsonb->>k)::int, 0)), '{}'::jsonb)
	FROM (SELECT jsonb_object_keys(rejects || $5::jsonb) AS k) keys)`

// mergePendingSQL adds the group counts of the parameter $n (a JSON object of integers, negative to
// take away) to the job's pending_groups, dropping the groups that reach zero.
func mergePendingSQL(n int) string {
	p := fmt.Sprintf("$%d::jsonb", n)
	return `(SELECT COALESCE(jsonb_object_agg(k, v), '{}'::jsonb)
		FROM (SELECT k, COALESCE((pending_groups->>k)::int, 0) + COALESCE((` + p + `->>k)::int, 0) AS v
		      FROM (SELECT jsonb_object_keys(pending_groups || ` + p + `) AS k) keys) merged
		WHERE v > 0)`
}

// ---- reads ---------------------------------------------------------------------------------------

func (r *emailValidationRepository) GetJob(ctx context.Context, workspaceID, jobID string) (*domain.EmailValidationJob, error) {
	if _, err := uuid.Parse(jobID); err != nil {
		return nil, domain.ErrEmailValidationJobNotFound
	}
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	job, err := scanEmailValidationJob(db.QueryRowContext(ctx, `SELECT `+emailValidationJobColumns+` FROM email_validation_jobs WHERE id = $1`, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrEmailValidationJobNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the job: %w", err)
	}
	if job.Approved > 0 && job.NotChecked > 0 {
		if err := db.QueryRowContext(ctx, readyUncheckedSQL, jobID).Scan(&job.ReadyUnchecked); err != nil {
			return nil, fmt.Errorf("failed to count who is ready to join: %w", err)
		}
	}
	return job, nil
}

func (r *emailValidationRepository) ListJobs(ctx context.Context, workspaceID, kind string, limit int) ([]*domain.EmailValidationJob, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := db.QueryContext(ctx, `
		SELECT `+emailValidationJobColumns+` FROM email_validation_jobs
		WHERE ($1 = '' OR kind = $1)
		ORDER BY created_at DESC LIMIT $2`, kind, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to list the jobs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var jobs []*domain.EmailValidationJob
	for rows.Next() {
		job, err := scanEmailValidationJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (r *emailValidationRepository) RowsAhead(ctx context.Context, workspaceID string, job *domain.EmailValidationJob) (int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	var ahead int
	err = db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(n_staged + n_waiting + n_retry), 0) FROM email_validation_jobs
		WHERE state = 'running' AND created_at < $1 AND id <> $2`, job.CreatedAt, job.ID).Scan(&ahead)
	if err != nil {
		return 0, fmt.Errorf("failed to count the rows ahead: %w", err)
	}
	return ahead, nil
}

// PendingMicrosoftByDomain: see the interface.
func (r *emailValidationRepository) PendingMicrosoftByDomain(ctx context.Context, workspaceID, jobID string) (int, int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, 0, err
	}
	var hotmail, others int
	err = db.QueryRowContext(ctx, `
		SELECT COUNT(*) FILTER (WHERE lower(split_part(email, '@', 2)) = $3), COUNT(*) FILTER (WHERE lower(split_part(email, '@', 2)) <> $3)
		FROM email_validation_rows WHERE job_id = $1 AND provider_group = $2 AND state IN ('staged', 'waiting', 'retry')`,
		jobID, domain.EmailValidationGroupMicrosoft, domain.EmailValidationHotmailDomain).Scan(&hotmail, &others)
	if err != nil {
		return 0, 0, dbCause(fmt.Errorf("failed to count the Microsoft people of the job by domain: %w", err))
	}
	return hotmail, others, nil
}

// PendingAhead is the undecided addresses of the running jobs created before the job, per provider
// group: read from the jobs' own counters, never from their rows.
func (r *emailValidationRepository) PendingAhead(ctx context.Context, workspaceID string, job *domain.EmailValidationJob) (map[string]int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT g.key, SUM(g.value::int) FROM email_validation_jobs j, jsonb_each_text(j.pending_groups) g
		WHERE j.state = 'running' AND j.created_at < $1 AND j.id <> $2 GROUP BY g.key`, job.CreatedAt, job.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to read what is ahead: %w", err)
	}
	defer func() { _ = rows.Close() }()
	ahead := map[string]int{}
	for rows.Next() {
		var group string
		var n int
		if err := rows.Scan(&group, &n); err != nil {
			return nil, err
		}
		ahead[group] = n
	}
	return ahead, rows.Err()
}

func (r *emailValidationRepository) RunningToDo(ctx context.Context, workspaceID string) (int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	var n int
	err = db.QueryRowContext(ctx, `SELECT COALESCE(SUM(n_staged + n_waiting + n_retry), 0) FROM email_validation_jobs WHERE state = 'running'`).Scan(&n)
	return n, err
}

const emailValidationRowColumns = `id, row_number, email, state, COALESCE(result, ''), COALESCE(reason_code, ''), COALESCE(reason, ''),
	COALESCE(detail, ''), COALESCE(suggestion, ''), COALESCE(stage, ''), COALESCE(provider_group, ''), attempts, COALESCE(last_error, ''), checked_at, retry_at, asked::text`

func scanEmailValidationRow(s rowScanner) (domain.EmailValidationRowView, error) {
	var v domain.EmailValidationRowView
	var checked, retryAt sql.NullTime
	var asked string
	if err := s.Scan(&v.ID, &v.Row, &v.Email, &v.State, &v.Result, &v.ReasonCode, &v.Reason, &v.Detail, &v.Suggestion,
		&v.Stage, &v.ProviderGroup, &v.Attempts, &v.LastError, &checked, &retryAt, &asked); err != nil {
		return v, err
	}
	if asked != "" && asked != "{}" {
		// How often this person was asked, per checker server (an empty object: never, or from before it was counted).
		if err := json.Unmarshal([]byte(asked), &v.Asked); err != nil {
			return v, fmt.Errorf("failed to read the asking counts of a row: %w", err)
		}
	}
	if v.State == domain.EmailValidationRowRetry {
		if retryAt.Valid {
			t := retryAt.Time.UTC()
			v.AskedAgainAt = &t
		}
		if v.ReasonCode == domain.EmailValidationReasonMSInvalidOnce {
			v.Reason = domain.EmailValidationReasonTextMSInvalidOnce
		}
	}
	if checked.Valid {
		t := checked.Time.UTC()
		v.CheckedAt = &t
	}
	v.Outcome = domain.EmailValidationOutcomeOf(v.State, v.Result, v.ReasonCode)
	return v, nil
}

// jobKind is the kind of a job (upload or check), empty when there is no such job: the outcome word
// of a row depends on it (a check adds nobody, so "not checked" is not "added, not checked").
func jobKind(ctx context.Context, db *sql.DB, jobID string) (string, error) {
	var kind string
	err := db.QueryRowContext(ctx, `SELECT kind FROM email_validation_jobs WHERE id = $1`, jobID).Scan(&kind)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("failed to read the kind of a job: %w", err)
	}
	return kind, nil
}

// outcomeFor words a scanned row of a job of that kind.
func outcomeFor(kind string, v *domain.EmailValidationRowView) {
	v.Outcome = domain.EmailValidationOutcomeOfKind(kind, v.State, v.Result, v.ReasonCode)
}

func (r *emailValidationRepository) ListRows(ctx context.Context, workspaceID, jobID string, afterID int64, limit int, states, results []string) ([]domain.EmailValidationRowView, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	var stateFilter, resultFilter interface{}
	if len(states) > 0 {
		stateFilter = pq.Array(states)
	}
	if len(results) > 0 {
		resultFilter = pq.Array(results)
	}
	kind, err := jobKind(ctx, db, jobID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT `+emailValidationRowColumns+` FROM email_validation_rows
		WHERE job_id = $1 AND id > $2 AND ($3::text[] IS NULL OR state = ANY($3)) AND ($5::text[] IS NULL OR result = ANY($5))
		ORDER BY id LIMIT $4`, jobID, afterID, stateFilter, limit, resultFilter)
	if err != nil {
		return nil, fmt.Errorf("failed to read the rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []domain.EmailValidationRowView{}
	for rows.Next() {
		v, err := scanEmailValidationRow(rows)
		if err != nil {
			return nil, err
		}
		outcomeFor(kind, &v)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *emailValidationRepository) Feed(ctx context.Context, workspaceID, jobID string, limit int) ([]domain.EmailValidationRowView, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	kind, err := jobKind(ctx, db, jobID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT `+emailValidationRowColumns+` FROM email_validation_rows
		WHERE job_id = $1 AND checked_at IS NOT NULL
		ORDER BY checked_at DESC, id DESC LIMIT $2`, jobID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to read the feed: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []domain.EmailValidationRowView{}
	for rows.Next() {
		v, err := scanEmailValidationRow(rows)
		if err != nil {
			return nil, err
		}
		outcomeFor(kind, &v)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *emailValidationRepository) StreamRows(ctx context.Context, workspaceID, jobID string, fn func(domain.EmailValidationRowView) error) error {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	kind, err := jobKind(ctx, db, jobID)
	if err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+emailValidationRowColumns+` FROM email_validation_rows WHERE job_id = $1 ORDER BY row_number, id`, jobID)
	if err != nil {
		return fmt.Errorf("failed to read the rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		v, err := scanEmailValidationRow(rows)
		if err != nil {
			return err
		}
		outcomeFor(kind, &v)
		if err := fn(v); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (r *emailValidationRepository) Totals(ctx context.Context, workspaceID, fromDay string) ([]domain.EmailValidationDailyTotal, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT to_char(day, 'YYYY-MM-DD'), kind, outcome, code, n FROM email_validation_daily
		WHERE day >= $1::date ORDER BY day DESC`, fromDay)
	if err != nil {
		return nil, fmt.Errorf("failed to read the totals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.EmailValidationDailyTotal
	for rows.Next() {
		var t domain.EmailValidationDailyTotal
		if err := rows.Scan(&t.Day, &t.Kind, &t.Outcome, &t.Code, &t.N); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ---- control -------------------------------------------------------------------------------------

func (r *emailValidationRepository) setState(ctx context.Context, workspaceID, jobID string, from []string, to string) error {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	res, err := db.ExecContext(ctx, `UPDATE email_validation_jobs SET state = $3, updated_at = NOW() WHERE id = $1 AND state = ANY($2)`, jobID, pq.Array(from), to)
	if err != nil {
		return fmt.Errorf("failed to change the job state: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := r.GetJob(ctx, workspaceID, jobID); err != nil {
			return err
		}
		return domain.ErrEmailValidationJobState
	}
	return nil
}

func (r *emailValidationRepository) PauseJob(ctx context.Context, workspaceID, jobID string) error {
	return r.setState(ctx, workspaceID, jobID, []string{domain.EmailValidationJobRunning}, domain.EmailValidationJobPaused)
}

func (r *emailValidationRepository) ResumeJob(ctx context.Context, workspaceID, jobID string) error {
	return r.setState(ctx, workspaceID, jobID, []string{domain.EmailValidationJobPaused}, domain.EmailValidationJobRunning)
}

// CancelJob stops a job. The rows already decided keep their outcome (the contacts of those that
// passed stay inserted, and the ones approved but not yet inserted are still inserted); the rows
// not decided become cancelled and are never probed.
func (r *emailValidationRepository) CancelJob(ctx context.Context, workspaceID, jobID string, at time.Time) error {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var state string
	err = tx.QueryRowContext(ctx, `SELECT state FROM email_validation_jobs WHERE id = $1 FOR UPDATE`, jobID).Scan(&state)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrEmailValidationJobNotFound
	}
	if err != nil {
		return err
	}
	if state != domain.EmailValidationJobRunning && state != domain.EmailValidationJobPaused {
		return domain.ErrEmailValidationJobState
	}
	// Rows a worker holds right now are skipped (they finish their decision); the job's counters
	// follow the rows that were actually cancelled.
	var cancelled int
	err = tx.QueryRowContext(ctx, `
		WITH locked AS (
			SELECT id FROM email_validation_rows WHERE job_id = $1 AND state IN ('staged', 'waiting', 'retry') FOR UPDATE SKIP LOCKED
		), moved AS (
			UPDATE email_validation_rows r SET state = 'cancelled', reason_code = CASE WHEN r.reason_code IN (`+mailMarkersAll+`) THEN NULL ELSE r.reason_code END, first_server = NULL
			FROM locked WHERE r.id = locked.id
			RETURNING r.state AS new_state, 1 AS one
		)
		SELECT COUNT(*) FROM moved`, jobID).Scan(&cancelled)
	if err != nil {
		return fmt.Errorf("failed to cancel the rows: %w", err)
	}
	// The people without a check who were ready and had not joined yet don't join either: adding them is
	// what the cancel stops. They had been counted as not checked on the day they were decided. What a
	// check had passed still goes in.
	if _, err := tx.ExecContext(ctx, `
		WITH locked AS (
			SELECT id, checked_at FROM email_validation_rows WHERE job_id = $1 AND state = 'approved' AND result = 'not_checked' FOR UPDATE SKIP LOCKED
		), moved AS (
			UPDATE email_validation_rows r SET state = 'cancelled', result = NULL, reason_code = NULL, reason = NULL, contact = NULL
			FROM locked WHERE r.id = locked.id RETURNING locked.checked_at
		)
		UPDATE email_validation_daily d SET n = d.n - m.n
		FROM (SELECT (checked_at AT TIME ZONE 'UTC')::date AS day, COUNT(*) AS n FROM moved GROUP BY 1) m, email_validation_jobs j
		WHERE j.id = $1 AND d.day = m.day AND d.kind = j.kind AND d.outcome = 'not_checked' AND d.code = ''`, jobID); err != nil {
		return fmt.Errorf("failed to cancel the people who were ready to join: %w", err)
	}
	// The counters of the cancelled rows: recomputed from the rows' states, which is exact
	// whatever mix of staged, waiting and retry was cancelled.
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_validation_jobs j SET
			n_staged = c.staged, n_waiting = c.waiting, n_retry = c.retry, n_cancelled = c.cancelled, n_approved = c.approved, n_not_checked = c.not_checked,
			pending_groups = (SELECT COALESCE(jsonb_object_agg(provider_group, n), '{}'::jsonb)
			                  FROM (SELECT provider_group, COUNT(*) AS n FROM email_validation_rows
			                        WHERE job_id = $1 AND state IN ('staged', 'waiting', 'retry') GROUP BY 1) g),
			state = 'cancelled', finished_at = $2, updated_at = NOW()
		FROM (SELECT COUNT(*) FILTER (WHERE state = 'staged') AS staged,
		             COUNT(*) FILTER (WHERE state = 'waiting') AS waiting,
		             COUNT(*) FILTER (WHERE state = 'retry') AS retry,
		             COUNT(*) FILTER (WHERE state = 'cancelled') AS cancelled,
		             COUNT(*) FILTER (WHERE state = 'approved') AS approved,
		             COUNT(*) FILTER (WHERE state IN ('approved', 'passed') AND result = 'not_checked') AS not_checked
		      FROM email_validation_rows WHERE job_id = $1) c
		WHERE j.id = $1`, jobID, at); err != nil {
		return fmt.Errorf("failed to cancel the job: %w", err)
	}
	return tx.Commit()
}

// ---- the worker's claims and decisions -----------------------------------------------------------

// jobDeltas is what a batch of decisions changes in one job's counters.
type jobDeltas struct {
	staged, waiting, retry, approved int
	passedSafe, passedRisky, skipped int
	notChecked                       int
	alreadyInCRM, suppressed         int
	rejected, cancelled              int
	rejects                          map[string]int
	// pending moves the job's undecided addresses per provider group.
	pending map[string]int
}

func (d *jobDeltas) passed(result string, by int) {
	switch result {
	case domain.EmailValidationResultSafe:
		d.passedSafe += by
	case domain.EmailValidationResultRisky:
		d.passedRisky += by
	case domain.EmailValidationResultNotChecked:
		d.notChecked += by
	default:
		d.skipped += by
	}
}

func (d *jobDeltas) leave(state string) {
	switch state {
	case domain.EmailValidationRowStaged:
		d.staged--
	case domain.EmailValidationRowWaiting:
		d.waiting--
	case domain.EmailValidationRowRetry:
		d.retry--
	}
}

func (d *jobDeltas) enter(state string) {
	switch state {
	case domain.EmailValidationRowStaged:
		d.staged++
	case domain.EmailValidationRowWaiting:
		d.waiting++
	case domain.EmailValidationRowRetry:
		d.retry++
	}
}

// rollupKey is one cell of the day roll-up.
type rollupKey struct{ day, kind, outcome, code string }

const claimedColumns = `r.id, r.job_id, j.kind, j.list_ids, j.existing_contacts, r.row_number, r.email, r.contact, r.state, COALESCE(r.provider_group, 'other'), COALESCE(r.lane, 'port25'), COALESCE(r.result, ''), COALESCE(r.reason_code, ''), r.attempts, r.doubts, COALESCE(r.suggestion, ''), COALESCE(r.last_error, ''), r.checked_at, COALESCE(r.detail, ''), r.server, COALESCE(r.first_server, 0), r.owed_at, r.proxy_servers`

func scanClaimed(s rowScanner) (domain.EmailValidationClaimedRow, error) {
	var c domain.EmailValidationClaimedRow
	var contact []byte
	var checkedAt, owedAt sql.NullTime
	var proxy pq.Int64Array
	if err := s.Scan(&c.ID, &c.JobID, &c.JobKind, pq.Array(&c.ListIDs), &c.ExistingContacts, &c.RowNumber, &c.Email, &contact, &c.State, &c.ProviderGroup, &c.Lane, &c.Result, &c.ReasonCode, &c.Attempts, &c.Doubts, &c.Suggestion, &c.LastError, &checkedAt, &c.Detail, &c.Server, &c.FirstServer, &owedAt, &proxy); err != nil {
		return c, err
	}
	for _, id := range proxy {
		c.ProxyServers = append(c.ProxyServers, int(id))
	}
	c.OwedAt = nullTimePtr(owedAt)
	c.Contact = contact
	if checkedAt.Valid {
		t := checkedAt.Time
		c.CheckedAt = &t
	}
	return c, nil
}

// runningJobs lists the ids of the jobs that have rows in a state to work on, first job first.
func runningJobIDs(ctx context.Context, tx *sql.Tx, counterCondition string, states ...string) ([]string, error) {
	query := `SELECT id FROM email_validation_jobs WHERE ` + counterCondition + ` ORDER BY created_at, id`
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// suppressedSourceOf is the source an upload's reject is remembered under on the block list: mail to
// a mailbox that is full or does not exist bounces. "" is a reject that blocks nobody: one in doubt
// (in_doubt), one without an answer, and every reject of the rules.
func suppressedSourceOf(reasonCode string) string {
	switch reasonCode {
	case domain.EmailValidationReasonFullMailbox:
		return domain.EmailSuppressionSourceFullMailbox
	case domain.EmailValidationReasonInvalid:
		return domain.EmailSuppressionSourceMailboxMissing
	}
	return ""
}

// suppressBouncingMailboxes remembers the addresses of an upload that mail would bounce from, with
// the decision that rejects them: as a hard bounce, so an address that is a contact already also
// leaves its lists. The source names the reason, so they can be found and released later. A check
// of a list decides the same and blocks nobody.
func suppressBouncingMailboxes(ctx context.Context, tx *sql.Tx, claimed map[int64]domain.EmailValidationClaimedRow, decisions []domain.EmailValidationDecision) error {
	bySource, all, seenAt := bouncingMailboxes(claimed, decisions)
	if len(all) == 0 {
		return nil
	}
	// All of them at once and in one order, before either source's own write.
	if err := lockEmailAddresses(ctx, tx, all); err != nil {
		return err
	}
	for _, source := range []string{domain.EmailSuppressionSourceFullMailbox, domain.EmailSuppressionSourceMailboxMissing} {
		if len(bySource[source]) == 0 {
			continue
		}
		if _, err := suppressEmails(ctx, tx, bySource[source], domain.ContactListStatusBounced, source, seenAt, time.Now().UTC()); err != nil {
			return err
		}
	}
	return nil
}

// bouncingMailboxes are the addresses of the decisions of an upload that mail would bounce from (a mailbox that is full or does not exist), by the source
// they are remembered under, all of them, and the moment of the last.
func bouncingMailboxes(claimed map[int64]domain.EmailValidationClaimedRow, decisions []domain.EmailValidationDecision) (bySource map[string][]string, all []string, seenAt time.Time) {
	bySource = map[string][]string{}
	for _, d := range decisions {
		row, ok := claimed[d.RowID]
		if !ok || row.JobKind != domain.EmailValidationJobUpload || d.State != domain.EmailValidationRowRejected || d.Stage != domain.EmailValidationStageProbe {
			continue
		}
		if source := suppressedSourceOf(d.ReasonCode); source != "" {
			email := strings.ToLower(row.Email)
			bySource[source], all, seenAt = append(bySource[source], email), append(all, email), d.CheckedAt.UTC()
		}
	}
	return bySource, all, seenAt
}

// checkedListResult is what a decided row of a "check a list" job says about its address, as the result stored on the
// contact, in the words an import stores (false: the mailbox was not asked, or nothing is decided). An "invalid" in doubt and a
// mailbox that gave no answer are no results: they say only that it was tried.
func checkedListResult(email, stage, state, result, reason string, at time.Time) (domain.EmailCheckWrite, bool) {
	check := domain.EmailCheckWrite{Email: domain.NormalizeEmail(email), Source: domain.EmailCheckSourceSMTPProbe, At: at}
	if stage != domain.EmailValidationStageProbe || at.IsZero() {
		return check, false
	}
	switch state {
	case domain.EmailValidationRowPassed:
		switch result {
		case domain.EmailValidationResultSafe:
			check.Status = domain.EmailCheckStatusValid
		case domain.EmailValidationResultRisky:
			check.Status, check.Reason = domain.EmailCheckStatusRisky, reason
		case domain.EmailValidationResultNotChecked:
			check.Status, check.Reason = domain.EmailCheckStatusUnchecked, reason
		default:
			return check, false
		}
	case domain.EmailValidationRowRejected:
		if source := suppressedSourceOf(reason); source != "" {
			check.Status, check.Reason = domain.EmailCheckStatusInvalid, source
		} else {
			check.Status, check.Reason = domain.EmailCheckStatusUnchecked, reason
		}
	default:
		return check, false
	}
	return check, true
}

// storeCheckedList stores results of a "check a list" on the contacts they are about, by the rule of contacts.setEmailChecks
// (the newer result stays; an address that is no contact is left out). It writes the result and nothing else: nobody is
// added, blocked or taken off a list. A contact somebody else is writing at that moment is passed over, not waited for; the
// end of the job stores what is still missing (storeFinishedLists).
func storeCheckedList(ctx context.Context, db interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, checks []domain.EmailCheckWrite) error {
	for start := 0; start < len(checks); start += domain.MaxEmailChecks {
		part := checks[start:min(start+domain.MaxEmailChecks, len(checks))]
		var updated, unknown int
		if err := db.QueryRowContext(ctx, setEmailChecksQuery, emailCheckArrays(part)...).Scan(&updated, &unknown); err != nil {
			return fmt.Errorf("failed to store the results of a checked list on its contacts: %w", err)
		}
	}
	return nil
}

// applyDecisions writes the decisions on the claimed rows and moves the jobs' counters and the day
// roll-up by exactly what changed. It runs inside the claiming transaction.
// applyEmailValidationDecisions writes the decisions on the claimed rows and moves the jobs' counters and the day
// roll-up by exactly what changed. It runs inside the claiming transaction. What a check of a server
// learned rides with it: the asked counts on the row, the day's answers and final noes per server, and
// a refusal's streak (with its stop, when it reaches the limit) — one transaction, so a count never
// runs ahead of its row.
func applyEmailValidationDecisions(ctx context.Context, tx *sql.Tx, claimed map[int64]domain.EmailValidationClaimedRow, decisions []domain.EmailValidationDecision, dayOf func(time.Time) string, sid string, peers bool, askedHost string) error {
	deltas := map[string]*jobDeltas{}
	rollup := map[rollupKey]int{}
	cancelledJobs := map[string]bool{}
	// The day's answers and final noes per server and provider, written with the decisions they came from.
	type serverDayKey struct{ day, server, group string }
	type serverDayCount struct{ answers, noes int }
	dayAnswers := map[serverDayKey]serverDayCount{}

	// A job cancelled while a worker held its rows does not get new work: rows it would send on to
	// a probe are cancelled instead.
	jobIDs := map[string]struct{}{}
	for _, c := range claimed {
		jobIDs[c.JobID] = struct{}{}
	}
	// F1: the addresses come first, in every decision path, as with every other writer of contact_lists (lockEmailAddresses, one global order): a final
	// "invalid" locked the jobs (below) before the address of its person, while a "full mailbox" took the address before its job, so two uploads of one
	// address, one of them with a second confirmation waiting on server 1 in the job of the other, waited for each other. Taken here for every decision
	// that may block an address, before anything else; suppressBouncingMailboxes takes them again (the same transaction holds them already).
	if _, bouncing, _ := bouncingMailboxes(claimed, decisions); len(bouncing) > 0 {
		if err := lockEmailAddresses(ctx, tx, bouncing); err != nil {
			return err
		}
	}
	// A refusal that reaches the limit stops the lane inside this transaction (noteMailInvalidWithRow), which moves the counters of other jobs. The
	// order of locks is the address, the state row of the server that refused, then the jobs by id (the claimed rows' jobs and the jobs the stop gives people back
	// in), then the counters: taken here, before the stop moves anything, so a decision of one server and a stop of another can not cross.
	if refusing := refusingServers(claimed, decisions, sid); len(refusing) > 0 {
		if _, err := tx.ExecContext(ctx, `SELECT id FROM email_validation_state WHERE id = ANY($1) ORDER BY id FOR UPDATE`, pq.Array(refusing)); err != nil {
			return fmt.Errorf("failed to lock the refusing servers' rows: %w", err)
		}
		if err := lockJobsInOrder(ctx, tx, sortedKeys(jobIDs), refusing); err != nil {
			return err
		}
		// A refusal of a check that was asked at the address the server had before another process saw the new one (ForgetAddress ran meanwhile, and
		// the row forgot what the old address taught it) counts for nothing: no wait, no count and no confirmation. The row stays exactly as it was
		// claimed, a first refusal an ordinary waiting row, a second check a second check with its note, and no try is used. The row's lock is held.
		if askedHost != "" {
			stale, err := staleRefusals(ctx, tx, refusing, askedHost, sid)
			if err != nil {
				return err
			}
			if len(stale) > 0 {
				decisions = slices.Clone(decisions)
				for i, d := range decisions {
					if !judgedByAddress(d) {
						continue
					}
					server := d.Server
					if server <= 0 {
						server, _ = strconv.Atoi(sid)
					}
					if stale[server] {
						decisions[i] = domain.EmailValidationDecision{RowID: d.RowID, LastError: staleAddressText}
					}
				}
			}
		}
	}
	if len(jobIDs) > 0 {
		ids := make([]string, 0, len(jobIDs))
		for id := range jobIDs {
			ids = append(ids, id)
		}
		rows, err := tx.QueryContext(ctx, `SELECT id FROM email_validation_jobs WHERE id = ANY($1) AND state = 'cancelled'`, pq.Array(ids))
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			cancelledJobs[id] = true
		}
		_ = rows.Close()
	}

	if err := suppressBouncingMailboxes(ctx, tx, claimed, decisions); err != nil {
		return err
	}

	var checkedList []domain.EmailCheckWrite
	for _, d := range decisions {
		row, ok := claimed[d.RowID]
		if !ok {
			continue
		}
		if row.JobKind == domain.EmailValidationJobCheck {
			if check, ok := checkedListResult(row.Email, d.Stage, d.State, d.Result, d.ReasonCode, d.CheckedAt); ok {
				checkedList = append(checkedList, check)
			}
		}
		job := deltas[row.JobID]
		if job == nil {
			job = &jobDeltas{rejects: map[string]int{}, pending: map[string]int{}}
			deltas[row.JobID] = job
		}
		newState := d.State
		if cancelledJobs[row.JobID] && (newState == domain.EmailValidationRowWaiting || newState == domain.EmailValidationRowRetry) {
			newState = domain.EmailValidationRowCancelled
		}

		if newState == "" {
			// A failure that is not an answer about the address: the row stays as it is.
			// The proof of a timeout that is owed (OwedServer) is kept on the row with the server it is owed by and since when. A pass that leaves the
			// row as it found it (no slot: "what its last check said stays on it") writes the same text and keeps the mark; a text that is another
			// failure's replaces it and clears the mark.
			var owedServer, owedAt interface{}
			if d.OwedServer > 0 && !d.OwedAt.IsZero() {
				owedServer, owedAt = d.OwedServer, d.OwedAt.UTC()
			}
			// G1: a row whose check stalled goes to the back of its line (stalled_at) and stays there until it is decided; another failure leaves the mark.
			var stalledAt interface{}
			if !d.StalledAt.IsZero() {
				stalledAt = d.StalledAt.UTC()
			}
			if _, err := tx.ExecContext(ctx, `UPDATE email_validation_rows SET
					owed_server = CASE WHEN $3::int > 0 THEN $3::int WHEN $2::text IS NOT DISTINCT FROM last_error THEN owed_server ELSE NULL END,
					owed_at = CASE WHEN $3::int > 0 THEN $4::timestamptz WHEN $2::text IS NOT DISTINCT FROM last_error THEN owed_at ELSE NULL END,
					stalled_at = COALESCE($5::timestamptz, stalled_at),
					proxy_servers = CASE WHEN $7::boolean THEN NULL
						WHEN $6::int > 0 AND NOT ($6::int = ANY(COALESCE(proxy_servers, '{}'::int[]))) THEN array_append(COALESCE(proxy_servers, '{}'::int[]), $6::int)
						ELSE proxy_servers END,
					last_error = $2
				WHERE id = $1`,
				d.RowID, nullable(d.LastError), owedServer, owedAt, stalledAt, d.ProxyServer, d.ProxyReset); err != nil {
				return err
			}
			continue
		}

		var retryAt interface{}
		if d.RetryAt != nil {
			retryAt = d.RetryAt.UTC()
		}
		var checkedAt interface{}
		if !d.CheckedAt.IsZero() && newState != domain.EmailValidationRowWaiting && newState != domain.EmailValidationRowCancelled && newState != domain.EmailValidationRowSkipped {
			checkedAt = d.CheckedAt.UTC()
		}
		contactClause := ""
		if newState == domain.EmailValidationRowPassed || newState == domain.EmailValidationRowRejected || newState == domain.EmailValidationRowSkipped || newState == domain.EmailValidationRowCancelled {
			contactClause = ", contact = NULL"
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_validation_rows SET
				state = $2, result = CASE WHEN $15::boolean THEN NULL ELSE COALESCE(NULLIF($3, ''), result) END,
				reason_code = CASE WHEN $17::boolean THEN NULL WHEN NULLIF($4, '') IS NOT NULL THEN $4
					WHEN $2 <> 'waiting' AND reason_code IN (`+mailMarkersAll+`) THEN NULL ELSE reason_code END,
				reason = COALESCE(NULLIF($5, ''), reason), detail = COALESCE(NULLIF($6, ''), detail),
				suggestion = COALESCE(NULLIF($7, ''), suggestion), stage = COALESCE(NULLIF($8, ''), stage), attempts = $9, retry_at = $10,
				last_error = NULLIF($11, ''), checked_at = COALESCE($12::timestamptz, checked_at),
				provider_group = COALESCE(NULLIF($13, ''), provider_group), lane = COALESCE(NULLIF($14, ''), lane), doubts = $16,
				server = CASE WHEN $18::int > 0 THEN $18::int ELSE server END, owed_server = NULL, owed_at = NULL, stalled_at = NULL, proxy_servers = NULL,
				first_server = CASE WHEN (CASE WHEN $17::boolean THEN NULL WHEN NULLIF($4, '') IS NOT NULL THEN $4
					WHEN $2 <> 'waiting' AND reason_code IN (`+mailMarkersAll+`) THEN NULL ELSE reason_code END) IN (`+mailNoteFamily+`)
					THEN COALESCE(NULLIF($19::int, 0), first_server) ELSE NULL END,
				asked = CASE WHEN $21::boolean AND $20::int > 0
					THEN jsonb_set(COALESCE(asked, '{}'::jsonb), ARRAY[$20::text], to_jsonb(COALESCE((COALESCE(asked, '{}'::jsonb) ->> $20::text), '0')::int + 1))
					ELSE asked END`+contactClause+`
			WHERE id = $1`,
			d.RowID, newState, d.Result, d.ReasonCode, d.Reason, d.Detail, d.Suggestion, d.Stage, d.Attempts, retryAt, d.LastError, checkedAt,
			nullable(d.ProviderGroup), nullable(d.Lane), d.ClearResult, d.Doubts, d.ClearReasonCode, d.Server, d.FirstServer, d.Server, d.Answered); err != nil {
			return fmt.Errorf("failed to write a decision: %w", err)
		}
		if d.Refusal != nil {
			// The refusal's count (and its stop, when it reaches the limit) rides with the row's own write: one transaction.
			refusedBy := strconv.Itoa(d.Server)
			if d.Server <= 0 {
				refusedBy = sid
			}
			if err := noteMailInvalidWithRow(ctx, tx, refusedBy, peers, d.Refusal.Limit, d.Refusal.Rests, d.CheckedAt); err != nil {
				return fmt.Errorf("failed to count the refusal with its row: %w", err)
			}
		}
		if d.Server > 0 && d.Day != "" {
			group := d.ProviderGroup
			if group == "" {
				group = row.ProviderGroup
			}
			// The mail-server lane keeps its own pace key (the starts are counted under it), so its
			// answers and noes are counted beside its starts.
			lane := d.Lane
			if lane == "" {
				lane = row.Lane
			}
			if lane == domain.EmailValidationLaneMicrosoftMail && group == domain.EmailValidationGroupMicrosoft {
				group = domain.EmailValidationPaceMicrosoftMail
			}
			key := serverDayKey{d.Day, strconv.Itoa(d.Server), group}
			c := dayAnswers[key]
			if d.Answered {
				c.answers++
			}
			if newState == domain.EmailValidationRowRejected && d.ReasonCode == domain.EmailValidationReasonInvalid {
				c.noes++
			}
			dayAnswers[key] = c
		}

		kind := row.JobKind
		switch row.State {
		case domain.EmailValidationRowStaged, domain.EmailValidationRowWaiting, domain.EmailValidationRowRetry:
			job.leave(row.State)
			job.pending[groupOrOther(row.ProviderGroup)]--
			if d.Detail == domain.EmailValidationDetailRecentCheck {
				job.rejects[checkedRecentlyKey]++
			}
			switch newState {
			case domain.EmailValidationRowWaiting, domain.EmailValidationRowRetry:
				job.enter(newState)
				newGroup := d.ProviderGroup
				if newGroup == "" {
					newGroup = row.ProviderGroup
				}
				job.pending[groupOrOther(newGroup)]++
			case domain.EmailValidationRowApproved:
				job.approved++
				job.passed(d.Result, 1)
				rollup[rollupKey{d.Day, kind, passedOutcome(d.Result), ""}]++
			case domain.EmailValidationRowPassed:
				job.passed(d.Result, 1)
				rollup[rollupKey{d.Day, kind, passedOutcome(d.Result), ""}]++
			case domain.EmailValidationRowRejected:
				job.rejected++
				job.rejects[d.ReasonCode]++
				rollup[rollupKey{d.Day, kind, "rejected", d.ReasonCode}]++
			case domain.EmailValidationRowSkipped:
				// Refused before any check (the suppression list): counted apart from rejected.
				job.suppressed++
				rollup[rollupKey{d.Day, kind, "suppressed", ""}]++
			case domain.EmailValidationRowCancelled:
				job.cancelled++
			}
		case domain.EmailValidationRowApproved:
			passedDay := d.Day
			if row.CheckedAt != nil && dayOf != nil {
				passedDay = dayOf(*row.CheckedAt)
			}
			switch newState {
			case domain.EmailValidationRowPassed:
				job.approved--
				if d.KeptStricter {
					job.rejects[keptStricterKey]++
				}
			case domain.EmailValidationRowSkipped:
				// Passed, then found to be a contact already (or on the suppression list) when it was
				// inserted: it moves from passed to skipped, and nothing was written for it. The -1
				// comes off the day it passed, the day of its checked_at.
				job.approved--
				job.passed(row.Result, -1)
				rollup[rollupKey{passedDay, kind, passedOutcome(row.Result), ""}]--
				if d.ReasonCode == domain.EmailValidationReasonSuppressed {
					job.suppressed++
					rollup[rollupKey{d.Day, kind, "suppressed", ""}]++
				} else {
					job.alreadyInCRM++
					rollup[rollupKey{d.Day, kind, "already_in_crm", ""}]++
				}
			case domain.EmailValidationRowRejected:
				// Passed, but its contact could not be written: it moves from passed to rejected.
				job.approved--
				job.passed(row.Result, -1)
				job.rejected++
				job.rejects[d.ReasonCode]++
				rollup[rollupKey{passedDay, kind, passedOutcome(row.Result), ""}]--
				rollup[rollupKey{d.Day, kind, "rejected", d.ReasonCode}]++
			}
		}
	}

	if err := storeCheckedList(ctx, tx, checkedList); err != nil {
		return err
	}

	// A real answer moves its group's window, so the group's trust brake is read again from the
	// rows just written (this transaction sees them) and kept on the gate's row.
	answered := map[string]time.Time{}
	for _, d := range decisions {
		if _, ok := claimed[d.RowID]; !ok || d.Stage != domain.EmailValidationStageProbe || d.ProviderGroup == "" {
			continue
		}
		real := ((d.State == domain.EmailValidationRowApproved || d.State == domain.EmailValidationRowPassed) &&
			(d.Result == domain.EmailValidationResultSafe || d.Result == domain.EmailValidationResultRisky)) ||
			(d.State == domain.EmailValidationRowRejected && d.ReasonCode == domain.EmailValidationReasonInvalid)
		if real {
			answered[d.ProviderGroup] = d.CheckedAt
		}
	}
	for group, at := range answered {
		if err := refreshBrake(ctx, tx, group, at, sid); err != nil {
			return err
		}
	}

	// The jobs' counters are written last, after the brake is refreshed, the jobs locked in the order of their id and written in it.
	jobOrder := sortedKeys(deltas)
	if err := lockJobsInOrder(ctx, tx, jobOrder, nil); err != nil {
		return err
	}
	for _, jobID := range jobOrder {
		d := deltas[jobID]
		rejects, err := json.Marshal(d.rejects)
		if err != nil {
			return err
		}
		pendingJSON, err := json.Marshal(d.pending)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_validation_jobs SET
				n_staged = n_staged + $2, n_waiting = n_waiting + $3, n_retry = n_retry + $4, n_approved = n_approved + $6,
				n_passed_safe = n_passed_safe + $7, n_passed_risky = n_passed_risky + $8, n_skipped = n_skipped + $9,
				n_not_checked = n_not_checked + $12, n_rejected = n_rejected + $10, n_cancelled = n_cancelled + $11,
				n_already_in_crm = n_already_in_crm + $13, n_suppressed = n_suppressed + $15, pending_groups = `+mergePendingSQL(14)+`,
				rejects = `+mergeRejectsSQL4+`, updated_at = NOW()
			WHERE id = $1`,
			jobID, d.staged, d.waiting, d.retry, string(rejects), d.approved, d.passedSafe, d.passedRisky, d.skipped, d.rejected, d.cancelled, d.notChecked, d.alreadyInCRM, string(pendingJSON), d.suppressed); err != nil {
			return fmt.Errorf("failed to move the job counters: %w", err)
		}
	}
	// The day's answers and final noes per server and provider, with the decisions they came from. B4: written AFTER the jobs are locked and their counters
	// moved, never before: the order of locks is the state rows, the jobs by id, the job counters, the day counts. (A decision that came back "invalid" locks
	// the job first, for its refusal, and then wants the day's row; one that wrote the day's row first and the job after it waited for it in the other direction.)
	dayKeys := make([]serverDayKey, 0, len(dayAnswers))
	for key := range dayAnswers {
		dayKeys = append(dayKeys, key)
	}
	slices.SortFunc(dayKeys, func(a, b serverDayKey) int {
		return strings.Compare(a.server+"|"+a.day+"|"+a.group, b.server+"|"+b.day+"|"+b.group)
	})
	for _, key := range dayKeys {
		c := dayAnswers[key]
		if c.answers <= 0 && c.noes <= 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO email_validation_server_days (day, server, provider_group, answers, noes) VALUES ($1::date, $2::int, $3, $4, $5)
			ON CONFLICT (server, day, provider_group) DO UPDATE SET answers = email_validation_server_days.answers + EXCLUDED.answers,
				noes = email_validation_server_days.noes + EXCLUDED.noes`, key.day, key.server, key.group, c.answers, c.noes); err != nil {
			return fmt.Errorf("failed to count the day's answers: %w", err)
		}
	}

	rollupKeys := make([]rollupKey, 0, len(rollup))
	for key := range rollup {
		rollupKeys = append(rollupKeys, key)
	}
	slices.SortFunc(rollupKeys, func(a, b rollupKey) int {
		return strings.Compare(a.day+"|"+a.kind+"|"+a.outcome+"|"+a.code, b.day+"|"+b.kind+"|"+b.outcome+"|"+b.code)
	})
	for _, key := range rollupKeys {
		n := rollup[key]
		if n == 0 || key.day == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO email_validation_daily (day, kind, outcome, code, n) VALUES ($1::date, $2, $3, $4, $5)
			ON CONFLICT (day, kind, outcome, code) DO UPDATE SET n = email_validation_daily.n + EXCLUDED.n`,
			key.day, key.kind, key.outcome, key.code, n); err != nil {
			return fmt.Errorf("failed to roll the day up: %w", err)
		}
	}
	return nil
}

// mergeRejectsSQL4 is mergeRejectsSQL with the reason counts at $5 ($4 is taken by n_retry here
// and the reason counts arrive at $5, so the text reads them from there).
const mergeRejectsSQL4 = mergeRejectsSQL

// staleAddressText is what the last error of a row says when the answer of a check that was asked at the old address of its server was not counted.
const staleAddressText = domain.EmailValidationStaleAddressText

// staleRefusals says, per server, whether its row last asked through another address than the one the bound repository's writes were asked
// through. Only the bound server (sid) is judged: a decision that names another is not this repository's to doubt. The rows are locked by the caller.
func staleRefusals(ctx context.Context, tx *sql.Tx, servers []int, askedHost, sid string) (map[int]bool, error) {
	out := map[int]bool{}
	bound, _ := strconv.Atoi(sid)
	for _, server := range servers {
		if server != bound {
			continue
		}
		var known sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT asked_host FROM email_validation_state WHERE id = $1`, server).Scan(&known); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, err
		}
		if known.Valid && known.String != "" && known.String != askedHost {
			out[server] = true
		}
	}
	return out, nil
}

// judgedByAddress says a decision is one that the address a check was asked through must stand behind (B2): it notes a refusal of the mail-server
// lane, or it rejects the person as invalid (from port 25 or the browser). What a check of the old address of a server answered is nobody's, once
// another process has seen the new address and forgotten what the old one taught.
func judgedByAddress(d domain.EmailValidationDecision) bool {
	return d.Refusal != nil || (d.State == domain.EmailValidationRowRejected && d.ReasonCode == domain.EmailValidationReasonInvalid)
}

// refusingServers are the servers (by id, once) whose refusal, or reject as invalid, a decision of this transaction notes: the stop that may follow it
// is theirs, and so is the address that is judged.
func refusingServers(claimed map[int64]domain.EmailValidationClaimedRow, decisions []domain.EmailValidationDecision, sid string) []int {
	var out []int
	for _, d := range decisions {
		if !judgedByAddress(d) {
			continue
		}
		if _, ok := claimed[d.RowID]; !ok {
			continue
		}
		server := d.Server
		if server <= 0 {
			server, _ = strconv.Atoi(sid)
		}
		if !slices.Contains(out, server) {
			out = append(out, server)
		}
	}
	slices.Sort(out)
	return out
}

// sortedKeys are the keys of a map in order.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func groupOrOther(group string) string {
	if group == "" {
		return domain.EmailValidationGroupOther
	}
	return group
}

func passedOutcome(result string) string {
	switch result {
	case domain.EmailValidationResultSafe:
		return "safe"
	case domain.EmailValidationResultRisky:
		return "risky"
	case domain.EmailValidationResultNotChecked:
		return "not_checked"
	default:
		return "skipped"
	}
}

func nullable(s string) interface{} {
	if s == "" {
		return nil
	}
	return s
}

func claimedMap(rows []domain.EmailValidationClaimedRow) map[int64]domain.EmailValidationClaimedRow {
	m := make(map[int64]domain.EmailValidationClaimedRow, len(rows))
	for _, r := range rows {
		m[r.ID] = r
	}
	return m
}

func (r *emailValidationRepository) ProcessStaged(ctx context.Context, workspaceID string, limit int, decide func([]domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error)) (int, error) {
	return r.processUndecided(ctx, workspaceID, `state = 'running' AND n_staged > 0`, `r.state = 'staged'`, limit, decide)
}

func (r *emailValidationRepository) ProcessSwitchedOff(ctx context.Context, workspaceID string, groups []string, limit int, decide func([]domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error)) (int, error) {
	if len(groups) == 0 {
		return 0, nil
	}
	return r.processUndecided(ctx, workspaceID, `state = 'running' AND n_waiting + n_retry > 0`,
		`r.state IN ('waiting', 'retry') AND COALESCE(r.provider_group, 'other') IN (`+quotedGroups(groups)+`)`, limit, decide)
}

// HasSwitchedOffWork reads the jobs' own counters, never their rows.
func (r *emailValidationRepository) HasSwitchedOffWork(ctx context.Context, workspaceID string, groups []string) (bool, error) {
	if len(groups) == 0 {
		return false, nil
	}
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	var has bool
	err = db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM email_validation_jobs
		               WHERE state = 'running' AND n_waiting + n_retry > 0 AND pending_groups ?| $1)`, pq.Array(groups)).Scan(&has)
	if err != nil {
		return false, dbCause(fmt.Errorf("failed to look for waiting rows of the groups: %w", err))
	}
	return has, nil
}

// UploadsWaitingByGroup is one sum over the running and paused uploads' pending_groups.
func (r *emailValidationRepository) UploadsWaitingByGroup(ctx context.Context, workspaceID string) (map[string]int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT g.key, SUM(g.value::int) FROM email_validation_jobs j, jsonb_each_text(j.pending_groups) g
		WHERE j.kind = 'upload' AND j.state IN ('running', 'paused') GROUP BY g.key`)
	if err != nil {
		return nil, dbCause(fmt.Errorf("failed to sum the waiting people of the uploads: %w", err))
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var group string
		var n int
		if err := rows.Scan(&group, &n); err != nil {
			return nil, err
		}
		out[group] = n
	}
	return out, rows.Err()
}

// RunningPendingByGroup: see the interface.
func (r *emailValidationRepository) RunningPendingByGroup(ctx context.Context, workspaceID string) (map[string]int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT g.key, SUM(g.value::int) FROM email_validation_jobs j, jsonb_each_text(j.pending_groups) g
		WHERE j.state = 'running' GROUP BY g.key`)
	if err != nil {
		return nil, dbCause(fmt.Errorf("failed to sum the waiting people of the running jobs: %w", err))
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var group string
		var n int
		if err := rows.Scan(&group, &n); err != nil {
			return nil, err
		}
		out[group] = n
	}
	return out, rows.Err()
}

// RunningPendingInLane: see the interface. The rows of a running job that wait or retry are the partial index
// idx_email_validation_rows_probe_order (job_id, row_number, id) WHERE state IN ('waiting', 'retry'); the lane is
// filtered on what that index finds, so it touches the waiting rows of the running jobs and no others.
func (r *emailValidationRepository) RunningPendingInLane(ctx context.Context, workspaceID, lane string) (int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	var n int
	if err := db.QueryRowContext(ctx, runningPendingInLaneSQL, lane).Scan(&n); err != nil {
		return 0, dbCause(fmt.Errorf("failed to count the people who wait in a lane: %w", err))
	}
	return n, nil
}

// runningPendingInLaneSQL counts the waiting and retrying rows of the running jobs in one lane ($1).
const runningPendingInLaneSQL = `
	SELECT COUNT(*) FROM email_validation_jobs j
	JOIN email_validation_rows r ON r.job_id = j.id AND r.state IN ('waiting', 'retry')
	WHERE j.state = 'running' AND r.lane = $1`

// MoveToLane needs no counter: a row keeps its state and its tries. The scope narrows the group's rows by
// their domain (hotmail.com, or every other domain: the lane depends on the domain), and a marker of a
// mail-server answer that waits for a good one is dropped, so a row that leaves that lane is an ordinary one.
func (r *emailValidationRepository) MoveToLane(ctx context.Context, workspaceID, group, scope, lane string, retryBy time.Time, limit int) (int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	scopeClause := ""
	switch scope {
	case domain.EmailValidationScopeHotmail:
		scopeClause = ` AND lower(split_part(r.email, '@', 2)) = '` + domain.EmailValidationHotmailDomain + `'`
	case domain.EmailValidationScopeOthers:
		scopeClause = ` AND lower(split_part(r.email, '@', 2)) <> '` + domain.EmailValidationHotmailDomain + `'`
	}
	res, err := db.ExecContext(ctx, `
		UPDATE email_validation_rows SET lane = $2, retry_at = CASE WHEN state = 'retry' THEN LEAST(retry_at, $4) WHEN reason_code IN (`+mailMarkersAll+`) THEN NULL ELSE retry_at END,
			reason_code = CASE WHEN reason_code IN (`+mailMarkersAll+`) THEN NULL ELSE reason_code END,
			first_server = CASE WHEN reason_code IN (`+mailMarkersAll+`) THEN NULL ELSE first_server END WHERE id IN (
			SELECT r.id FROM email_validation_rows r JOIN email_validation_jobs j ON j.id = r.job_id
			WHERE j.state IN ('running', 'paused') AND j.n_waiting + j.n_retry > 0 AND r.state IN ('waiting', 'retry')
			  AND r.provider_group = $1 AND r.lane <> $2`+scopeClause+` LIMIT $3 FOR UPDATE OF r SKIP LOCKED)`, group, lane, limit, retryBy.UTC())
	if err != nil {
		return 0, fmt.Errorf("failed to move waiting rows to another lane: %w", err)
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// mailMarkers are the reason codes a row of the mail-server lane carries while its "invalid" answer waits for a good
// answer of that lane (domain.EmailValidationReasonMSInvalidWaiting) and once it has one and the row is to be decided
// without being asked again (...Confirmed), in the first round and in the second (...WaitingAgain, ...ConfirmedAgain),
// as SQL constants. A row with one of them is asked by nobody: it has its own ways (see emailValidationWebProbeRow).
const mailMarkers = `'` + domain.EmailValidationReasonMSInvalidWaiting + `', '` + domain.EmailValidationReasonMSInvalidConfirmed + `', '` +
	domain.EmailValidationReasonMSInvalidWaitingAgain + `', '` + domain.EmailValidationReasonMSInvalidConfirmedAgain + `'`

// mailWaitingMarkers and mailConfirmedMarkers are the waiting ones and the confirmed ones of those, first round and second.
const mailWaitingMarkers = `'` + domain.EmailValidationReasonMSInvalidWaiting + `', '` + domain.EmailValidationReasonMSInvalidWaitingAgain + `'`
const mailConfirmedMarkers = `'` + domain.EmailValidationReasonMSInvalidConfirmed + `', '` + domain.EmailValidationReasonMSInvalidConfirmedAgain + `'`

// mailNoteFamily are the reason codes that carry the memory of a first refusal and so the server that gave it (first_server): the note itself,
// and the second round of the wait (the second refusal waiting for its confirmation, or confirmed), through which the memory is kept (it is
// remembered again when the second refusal is released). The server of the note is cleared whenever the row leaves them.
const mailNoteFamily = `'` + domain.EmailValidationReasonMSInvalidOnce + `', '` + domain.EmailValidationReasonMSInvalidWaitingAgain + `', '` +
	domain.EmailValidationReasonMSInvalidConfirmedAgain + `'`

// mailMarkersAll is mailMarkers and the memory of a first refusal (domain.EmailValidationReasonMSInvalidOnce, on a
// second check that IS asked): what a move to another lane, a cancel and any other decision forget (a stop by silence or by the control
// at hotmail.com, a pause, a start by hand and the end of a rest do not; a stop that proves a spell of refusals takes it back from
// the second checks not due yet: takeBackYoungNotes).
const mailMarkersAll = mailMarkers + `, '` + domain.EmailValidationReasonMSInvalidOnce + `'`

// processUndecided claims undecided rows of the jobs and rows the two conditions name, in file
// order, and applies what decide makes of them, in one transaction.
func (r *emailValidationRepository) processUndecided(ctx context.Context, workspaceID, jobCondition, rowCondition string, limit int, decide func([]domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error)) (int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	jobIDs, err := runningJobIDs(ctx, tx, jobCondition)
	if err != nil {
		return 0, err
	}
	var claimed []domain.EmailValidationClaimedRow
	for _, jobID := range jobIDs {
		if len(claimed) >= limit {
			break
		}
		rows, err := tx.QueryContext(ctx, `
			SELECT `+claimedColumns+` FROM email_validation_rows r JOIN email_validation_jobs j ON j.id = r.job_id
			WHERE r.job_id = $1 AND `+rowCondition+` ORDER BY r.row_number, r.id LIMIT $2 FOR UPDATE OF r SKIP LOCKED`, jobID, limit-len(claimed))
		if err != nil {
			return 0, fmt.Errorf("failed to claim undecided rows: %w", err)
		}
		for rows.Next() {
			c, err := scanClaimed(rows)
			if err != nil {
				_ = rows.Close()
				return 0, err
			}
			claimed = append(claimed, c)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return 0, err
		}
		_ = rows.Close()
	}
	if len(claimed) == 0 {
		return 0, nil
	}
	decisions, err := decide(claimed)
	if err != nil {
		return 0, err
	}
	if err := applyEmailValidationDecisions(ctx, tx, claimedMap(claimed), decisions, nil, r.sid(), r.peers, r.askedHost); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(claimed), nil
}

func (r *emailValidationRepository) ProcessApproved(ctx context.Context, workspaceID string, limit int, mix domain.EmailValidationMix, at time.Time, day string, dayOf func(time.Time) string, insert func(*sql.Tx, []domain.EmailValidationClaimedRow) (map[int64]domain.EmailValidationInsertOutcome, error)) (int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	// A cancelled job still inserts the rows it approved before it was cancelled.
	jobIDs, err := runningJobIDs(ctx, tx, `n_approved > 0 AND kind = 'upload'`)
	if err != nil {
		return 0, err
	}
	var claimed []domain.EmailValidationClaimedRow
	for _, jobID := range jobIDs {
		// The people a check passed first, then as many without one as may join now.
		if claimed, err = claimApproved(ctx, tx, jobID, `r.result IS DISTINCT FROM 'not_checked'`, limit); err != nil {
			return 0, err
		}
		if room := limit - len(claimed); room > 0 {
			allowed, err := uncheckedAllowed(ctx, tx, jobID, mix)
			if err != nil {
				return 0, err
			}
			if allowed > 0 {
				unchecked, err := claimApproved(ctx, tx, jobID, `r.result = 'not_checked'`, min(allowed, room))
				if err != nil {
					return 0, err
				}
				claimed = append(claimed, unchecked...)
			}
		}
		if len(claimed) > 0 {
			break // one job at a time: its rows share the lists they are subscribed to
		}
	}
	if len(claimed) == 0 {
		return 0, nil
	}
	// The contacts, every list and the rows' own state are written on this one transaction: if
	// insert fails, or the commit does, nothing of it is kept and every row stays approved.
	outcomes, err := insertApproved(ctx, tx, claimed, insert)
	if err != nil {
		// A database refusal is named by its code, never by the values it was given (an address).
		return 0, dbCause(err)
	}
	now := at.UTC()
	decisions := make([]domain.EmailValidationDecision, 0, len(claimed))
	for _, c := range claimed {
		if outcome, special := outcomes[c.ID]; special && outcome.Kind != domain.EmailValidationInsertKeptStricter {
			d := domain.EmailValidationDecision{RowID: c.ID, Stage: domain.EmailValidationStageRules, Attempts: c.Attempts, CheckedAt: now, Day: day}
			switch outcome.Kind {
			case domain.EmailValidationInsertAlreadyContact:
				d.State, d.ReasonCode, d.Reason, d.ClearResult = domain.EmailValidationRowSkipped, domain.EmailValidationReasonAlreadyContact, outcome.Reason, true
			case domain.EmailValidationInsertSuppressed:
				d.State, d.ReasonCode, d.Reason, d.ClearResult = domain.EmailValidationRowSkipped, domain.EmailValidationReasonSuppressed, outcome.Reason, true
			case domain.EmailValidationInsertRefused:
				d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, domain.EmailValidationReasonInsertFailed, outcome.Reason
			default:
				d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, domain.EmailValidationReasonNotImported, outcome.Reason
			}
			decisions = append(decisions, d)
			continue
		}
		decisions = append(decisions, domain.EmailValidationDecision{
			RowID: c.ID, State: domain.EmailValidationRowPassed, Result: c.Result, Attempts: c.Attempts, CheckedAt: now,
			KeptStricter: outcomes[c.ID].Kind == domain.EmailValidationInsertKeptStricter,
		})
	}
	if err := applyEmailValidationDecisions(ctx, tx, claimedMap(claimed), decisions, dayOf, r.sid(), r.peers, r.askedHost); err != nil {
		return 0, dbCause(err)
	}
	if err := tx.Commit(); err != nil {
		return 0, dbCause(err)
	}
	return len(claimed), nil
}

// claimApproved claims approved rows of a job in file order.
func claimApproved(ctx context.Context, tx *sql.Tx, jobID, which string, limit int) ([]domain.EmailValidationClaimedRow, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT `+claimedColumns+` FROM email_validation_rows r JOIN email_validation_jobs j ON j.id = r.job_id
		WHERE r.job_id = $1 AND r.state = 'approved' AND `+which+` ORDER BY r.row_number, r.id LIMIT $2 FOR UPDATE OF r SKIP LOCKED`, jobID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to claim approved rows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var claimed []domain.EmailValidationClaimedRow
	for rows.Next() {
		c, err := scanClaimed(rows)
		if err != nil {
			return nil, err
		}
		claimed = append(claimed, c)
	}
	return claimed, rows.Err()
}

// readyUncheckedSQL counts the people of a job ($1) who wait to join without a check. It reads the
// approved rows' own small index.
const readyUncheckedSQL = `SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state = 'approved' AND result = 'not_checked'`

// probeRejectCodes are the reject reasons a mailbox check ends in.
var probeRejectCodes = []string{domain.EmailValidationReasonInvalid, domain.EmailValidationReasonFullMailbox, domain.EmailValidationReasonUnknown,
	domain.EmailValidationReasonNoAnswer, domain.EmailValidationReasonInDoubt}

// uncheckedAllowed is how many people without a check may join the job's lists now (see
// EmailValidationMix). Everything is read from the stored counters, so a restart or a pause changes
// nothing. The advisory lock lets one worker at a time take them: two would both count the same room. A
// paused job takes none; a cancelled one has none left but those a worker held at the time.
func uncheckedAllowed(ctx context.Context, tx *sql.Tx, jobID string, mix domain.EmailValidationMix) (int, error) {
	var ready int
	if err := tx.QueryRowContext(ctx, readyUncheckedSQL, jobID).Scan(&ready); err != nil || ready == 0 {
		return 0, err
	}
	var locked bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('email_validation_mix:' || $1, 0))`, jobID).Scan(&locked); err != nil || !locked {
		return 0, err
	}
	job, err := scanEmailValidationJob(tx.QueryRowContext(ctx, `SELECT `+emailValidationJobColumns+` FROM email_validation_jobs WHERE id = $1`, jobID))
	if err != nil {
		return 0, err
	}
	if job.State == domain.EmailValidationJobPaused {
		return 0, nil
	}
	// Counted again now that the lock is held: another worker may have taken some meanwhile.
	if err := tx.QueryRowContext(ctx, readyUncheckedSQL, jobID).Scan(&ready); err != nil {
		return 0, err
	}
	counts := domain.EmailValidationMixCounts{Decided: job.PassedSafe + job.PassedRisky, Unchecked: job.NotChecked, Ready: ready}
	for _, code := range probeRejectCodes {
		counts.Decided += job.RejectReasons[code]
	}
	for group, n := range job.PendingGroups {
		switch {
		case n <= 0 || slices.Contains(mix.Off, group):
		case slices.Contains(mix.Still, group):
			counts.Still += n
		default:
			counts.Pending += n
		}
	}
	return counts.Allowed(), nil
}

// rowFault reports a database refusal that is about the values of ONE row: a data exception
// (class 22: a value too long for its column, out of range, not text the type can hold), a null
// or check violation, or a unique violation of a value the row carries. A lost connection, a
// missing table or list (a foreign key), a deadlock or a full disk is a fault of the batch, not of
// a row, and is never read as one.
func rowFault(err error) bool {
	var pqErr *pq.Error
	if !errors.As(err, &pqErr) {
		return false
	}
	code := string(pqErr.Code)
	return strings.HasPrefix(code, "22") || code == "23502" || code == "23514" || code == "23505"
}

// emailValidationAllRefusedMin is the size from which a batch in which every row is refused is
// read as the batch's fault and kept approved; a smaller one ends row by row.
const emailValidationAllRefusedMin = 10

// insertApproved writes a batch of approved rows' contacts on the claiming transaction. One
// contact the database refuses must not hold the rest, so on a refusal that is about a row's own
// values the batch is written again row by row, each under a savepoint: the refused row is told
// apart (EmailValidationInsertRefused, the code of the refusal and no value), the others go in. A
// fault that is not about a row is returned as it is: nothing is kept and every row stays
// approved. So is a batch of emailValidationAllRefusedMin rows or more in which EVERY row is
// refused (a fault that hits everyone is the batch's, not theirs); in a smaller one - the last
// batch of a file, two or three rows - each refused row ends as insert_failed, or the job would
// never end.
func insertApproved(ctx context.Context, tx *sql.Tx, claimed []domain.EmailValidationClaimedRow, insert func(*sql.Tx, []domain.EmailValidationClaimedRow) (map[int64]domain.EmailValidationInsertOutcome, error)) (map[int64]domain.EmailValidationInsertOutcome, error) {
	if _, err := tx.ExecContext(ctx, `SAVEPOINT ev_batch`); err != nil {
		return nil, err
	}
	outcomes, err := insert(tx, claimed)
	if err == nil {
		_, _ = tx.ExecContext(ctx, `RELEASE SAVEPOINT ev_batch`)
		return outcomes, nil
	}
	if !rowFault(err) {
		return nil, err
	}
	if _, rollbackErr := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT ev_batch`); rollbackErr != nil {
		return nil, err
	}
	refused := func(cause error) domain.EmailValidationInsertOutcome {
		return domain.EmailValidationInsertOutcome{Kind: domain.EmailValidationInsertRefused, Reason: "The contact could not be stored: " + dbCause(cause).Error()}
	}
	if len(claimed) == 1 {
		return map[int64]domain.EmailValidationInsertOutcome{claimed[0].ID: refused(err)}, nil
	}
	merged := map[int64]domain.EmailValidationInsertOutcome{}
	failed := 0
	for _, row := range claimed {
		if _, err := tx.ExecContext(ctx, `SAVEPOINT ev_row`); err != nil {
			return nil, err
		}
		one, rowErr := insert(tx, []domain.EmailValidationClaimedRow{row})
		if rowErr == nil {
			_, _ = tx.ExecContext(ctx, `RELEASE SAVEPOINT ev_row`)
			for id, outcome := range one {
				merged[id] = outcome
			}
			continue
		}
		if !rowFault(rowErr) {
			return nil, rowErr
		}
		if _, err := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT ev_row`); err != nil {
			return nil, rowErr
		}
		_, _ = tx.ExecContext(ctx, `RELEASE SAVEPOINT ev_row`)
		merged[row.ID] = refused(rowErr)
		failed++
	}
	if failed == len(claimed) && len(claimed) >= emailValidationAllRefusedMin {
		return nil, err
	}
	return merged, nil
}

// emailValidationProbeRow is the shape of a row that may be probed next: a row waiting for a
// probe, or a retry whose time has come.
// A waiting row may carry a time it is not asked before (retry_at: the trust guard doubted its
// "invalid"); the row is due when that time has come, or when it has none.
const emailValidationProbeRow = `((r.state = 'waiting' AND (r.retry_at IS NULL OR r.retry_at <= $1)) OR (r.state = 'retry' AND r.retry_at <= $1)) AND r.lane = $2`

// emailValidationWebProbeRow is the same for the lanes of the Microsoft checks that have a second check
// (the web lane and the mail-server lane), where a retry is a second check
// and waits for proof (domain.EmailValidationLaneRetryProofChecks): at least that many first checks of
// the lane got an answer since $3 (a check without one, and a second check, prove nothing), or no first
// check of the lane is due in any running job (a group left aside does not count). $4 is the number of
// checks. The proof is two uncorrelated subqueries inside
// the retry branch only: a pass of a lane that has no due retry row never runs them, and every other
// lane keeps emailValidationProbeRow. HasProbeWork and ProcessNextProbe both use it, so what one
// reports is what the other claims. A row whose "invalid" answer of the mail-server lane waits for a
// good one, or is confirmed and to be decided without a check, is never asked (it has its own ways:
// the two lanes of EmailValidationLaneMailConfirmed and ...Released), and is no first check due either.
func (r *emailValidationRepository) emailValidationWebProbeRow(skipGroups []string, prefix string) string {
	notMarked := func(alias string) string {
		return ` AND COALESCE(` + alias + `.reason_code, '') NOT IN (` + mailMarkers + `)` + r.notOwedByOthers(alias)
	}
	// The proof of a second check counts the bound server's own checks only (R6). With another server able to ask a stop and a resume do not
	// move the second checks (R6), so this server does not ask them before RetryAfterRest after it went on by itself or was started by hand.
	own, rested := ` AND c.server = `+r.sid(), ``
	if r.peers {
		rested = ` AND COALESCE((SELECT ` + prefix + `restarted_at FROM email_validation_state WHERE id = ` + r.sid() + `), '-infinity'::timestamptz) + INTERVAL '` +
			strconv.Itoa(int(domain.EmailValidationLaneRetryAfterRest/time.Second)) + ` seconds' <= $1`
	}
	return `((r.state = 'waiting' AND (r.retry_at IS NULL OR r.retry_at <= $1)` + notMarked("r") + `)
		OR (r.state = 'retry' AND r.retry_at <= $1` + notMarked("r") + rested + ` AND (
			(SELECT COUNT(*) FROM email_validation_lane_checks c WHERE c.lane = $2 AND c.at > $3 AND c.answered AND NOT c.second` + own + `) >= $4
			OR NOT EXISTS (SELECT 1 FROM email_validation_rows f JOIN email_validation_jobs fj ON fj.id = f.job_id
				WHERE fj.state = 'running' AND fj.n_waiting > 0 AND f.state = 'waiting' AND (f.retry_at IS NULL OR f.retry_at <= $1)
				AND f.lane = $2` + notMarked("f") + emailValidationGroupClauseOf("f", skipGroups) + `))))
		AND r.lane = $2`
}

// emailValidationProbeCondition is the condition of the rows a lane may probe now, and the arguments
// it takes after now ($1) and the lane ($2): none for a lane without second-check proof. The two housekeeping lanes take the bound
// server's own rows only (R2): a refusal is confirmed and decided through the guard of the server that refused.
func (r *emailValidationRepository) emailValidationProbeCondition(now time.Time, lane string, skipGroups []string) (string, []any) {
	switch lane {
	case domain.EmailValidationLaneMailConfirmed:
		return `r.state = 'waiting' AND r.reason_code IN (` + mailConfirmedMarkers + `) AND (r.retry_at IS NULL OR r.retry_at <= $1) AND r.lane = $2` + r.ownRows("r"),
			[]any{now, domain.EmailValidationLaneMicrosoftMail}
	case domain.EmailValidationLaneMailReleased:
		return `r.state = 'waiting' AND r.reason_code IN (` + mailWaitingMarkers + `) AND r.retry_at <= $1 AND r.lane = $2` + r.ownRows("r"),
			[]any{now, domain.EmailValidationLaneMicrosoftMail}
	case domain.EmailValidationLaneWeb, domain.EmailValidationLaneMicrosoftMail:
		since := now.Add(-domain.EmailValidationLaneRetryProofWindow).UTC()
		return r.emailValidationWebProbeRow(skipGroups, lanePrefix(lane)), []any{now, lane, since, domain.EmailValidationLaneRetryProofChecks}
	}
	return emailValidationProbeRow + r.notOwedByOthers("r"), []any{now, lane}
}

// notOwedByOthers leaves aside the people whose timeout another server is owed a proof for, for EmailValidationOwedHold (C3): a person whose check
// timed out while that server's control inbox could not be asked is that server's to ask again once it has asked its control inbox, or two servers
// would take the person by turns for ever, each leaving its control owed. With one server every such mark is its own, and nothing is left aside.
func (r *emailValidationRepository) notOwedByOthers(alias string) string {
	// B10: the hold ends at once when the server it is owed to can not ask any more (off, taken out, blocked, at rest, stranded): any other server may
	// take the person. Told which servers can ask, the repository leaves the person aside only while its owner is one of them.
	ownerGone := ""
	if r.ableSet {
		list := make([]string, len(r.able))
		for i, id := range r.able {
			list[i] = strconv.Itoa(id)
		}
		ownerGone = ` OR NOT (` + alias + `.owed_server = ANY(ARRAY[` + strings.Join(list, ",") + `]::int[]))`
	}
	return ` AND (` + alias + `.owed_at IS NULL OR ` + alias + `.owed_server = ` + r.sid() + ` OR ` + alias + `.owed_at <= $1::timestamptz - INTERVAL '` +
		strconv.Itoa(int(domain.EmailValidationOwedHold/time.Second)) + ` seconds'` + ownerGone + `)`
}

// ownRows leaves the rows whose last answer another server gave to that server: with server 1 only, every row reads as its own (R11: the
// statement is the one it always was).
func (r *emailValidationRepository) ownRows(alias string) string {
	return ` AND ` + alias + `.server = ` + r.sid()
}

func (r *emailValidationRepository) HasProbeWork(ctx context.Context, workspaceID string, now time.Time, lane string, skipGroups []string) (bool, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	groupClause := emailValidationGroupClause(skipGroups)
	condition, args := r.emailValidationProbeCondition(now, lane, skipGroups)
	var has bool
	err = db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM email_validation_jobs j
			WHERE j.state = 'running' AND j.n_waiting + j.n_retry > 0
			  AND EXISTS (SELECT 1 FROM email_validation_rows r WHERE r.job_id = j.id
			              AND `+condition+groupClause+`))`, args...).Scan(&has)
	if err != nil {
		return false, fmt.Errorf("failed to look for probe work: %w", err)
	}
	return has, nil
}

// NextProbeOrder: see the interface. The order is the one ProcessNextProbe claims in: the rows whose check never stalled first (G1), the jobs by
// their creation, then the rows of a job by their line in the file.
func (r *emailValidationRepository) NextProbeOrder(ctx context.Context, workspaceID string, now time.Time, lane string, skipGroups []string) (domain.EmailValidationProbeOrder, bool, error) {
	var order domain.EmailValidationProbeOrder
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return order, false, err
	}
	condition, args := r.emailValidationProbeCondition(now, lane, skipGroups)
	err = db.QueryRowContext(ctx, `
		SELECT j.created_at, j.id, r.row_number, r.id FROM email_validation_rows r JOIN email_validation_jobs j ON j.id = r.job_id
		WHERE j.state = 'running' AND j.n_waiting + j.n_retry > 0 AND `+condition+emailValidationGroupClause(skipGroups)+`
		ORDER BY (r.stalled_at IS NOT NULL), j.created_at, j.id, r.row_number, r.id LIMIT 1`, args...).Scan(&order.JobCreatedAt, &order.JobID, &order.RowNumber, &order.RowID)
	if errors.Is(err, sql.ErrNoRows) {
		return order, false, nil
	}
	if err != nil {
		return order, false, fmt.Errorf("failed to look for the next row to probe: %w", err)
	}
	return order, true, nil
}

// emailValidationGroupClause leaves out the groups at their pace limit (or switched off), so the
// claim takes the next address of another group instead and the order holds within each.
func emailValidationGroupClause(skipGroups []string) string {
	return emailValidationGroupClauseOf("r", skipGroups)
}

// emailValidationGroupClauseOf is the same for the rows of another alias.
func emailValidationGroupClauseOf(alias string, skipGroups []string) string {
	if len(skipGroups) == 0 {
		return ""
	}
	return " AND COALESCE(" + alias + ".provider_group, 'other') NOT IN (" + quotedGroups(skipGroups) + ")"
}

// quotedGroups is a list of provider groups as SQL text constants.
func quotedGroups(groups []string) string {
	quoted := make([]string, 0, len(groups))
	for _, group := range groups {
		quoted = append(quoted, "'"+strings.ReplaceAll(group, "'", "''")+"'")
	}
	return strings.Join(quoted, ",")
}

func (r *emailValidationRepository) ProcessNextProbe(ctx context.Context, workspaceID string, now time.Time, lane string, skipGroups []string, probe func(domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error)) (bool, error) {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	jobIDs, err := runningJobIDs(ctx, tx, `state = 'running' AND n_waiting + n_retry > 0`)
	if err != nil {
		return false, err
	}
	groupClause := emailValidationGroupClause(skipGroups)
	condition, args := r.emailValidationProbeCondition(now, lane, skipGroups)
	jobArg := fmt.Sprintf("$%d", len(args)+1)
	var claimed *domain.EmailValidationClaimedRow
	// G1: the rows whose check stalled (stalled_at) go to the back of the line: every job's other rows first, then those, the oldest stall first. So one
	// address whose check always stalls is never the first one asked again right after a rest, and the people behind it are decided.
	for _, pass := range []struct{ filter, order string }{
		{` AND r.stalled_at IS NULL`, `r.row_number, r.id`},
		{` AND r.stalled_at IS NOT NULL`, `r.stalled_at, r.row_number, r.id`},
	} {
		for _, jobID := range jobIDs {
			row := tx.QueryRowContext(ctx, `
				SELECT `+claimedColumns+` FROM email_validation_rows r JOIN email_validation_jobs j ON j.id = r.job_id
				WHERE r.job_id = `+jobArg+` AND `+condition+groupClause+pass.filter+`
				ORDER BY `+pass.order+` LIMIT 1 FOR UPDATE OF r SKIP LOCKED`, append(append([]any{}, args...), jobID)...)
			c, err := scanClaimed(row)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return false, fmt.Errorf("failed to claim a row to probe: %w", err)
			}
			claimed = &c
			break
		}
		if claimed != nil {
			break
		}
	}
	if claimed == nil {
		return false, nil
	}
	decision, err := probe(*claimed)
	if err != nil {
		return true, err
	}
	decision.RowID = claimed.ID
	if err := applyEmailValidationDecisions(ctx, tx, map[int64]domain.EmailValidationClaimedRow{claimed.ID: *claimed}, []domain.EmailValidationDecision{decision}, nil, sid, r.peers, r.askedHost); err != nil {
		return true, err
	}
	if err := tx.Commit(); err != nil {
		return true, err
	}
	return true, nil
}

// lanePrefix is the prefix of a lane's columns in the gate's one row: the browser lane's web_, the mail-server
// lane's mail_. One code and one counter for both: the SQL below is the same text with the prefix put in
// (a closed set of two, never a value of a request).
func lanePrefix(lane string) string {
	if lane == domain.EmailValidationLaneMicrosoftMail {
		return "mail_"
	}
	return "web_"
}

// restUntilSQL is when the stopped lane's rest is over. A stop from before there were rests has
// none: it rests the first one, counted from the stop.
func restUntilSQL(prefix string) string {
	return `COALESCE(` + prefix + `rest_until, ` + prefix + `stopped_at + INTERVAL '12 hours')`
}

// laneStateColumns are the columns of one lane's stop, in the order scanLaneState reads them.
func laneStateColumns(prefix string) string {
	return prefix + `stopped, ` + prefix + `stopped_at, ` + prefix + `stopped_silent, ` + prefix + `stopped_of, ` + prefix + `stopped_window, ` +
		prefix + `a_silent, ` + prefix + `a_of, ` + prefix + `b_silent, ` + prefix + `b_of, ` + restUntilSQL(prefix) + `, ` + prefix + `rest_hours, ` +
		prefix + `restarted_at, ` + prefix + `restarted_by, ` + prefix + `restart_reason, ` + prefix + `second_asked, ` + prefix + `second_answered, ` + prefix + `stop_reason`
}

// laneStateScan are what scanLaneState reads the columns into.
type laneStateScan struct {
	state                                          domain.EmailValidationLaneState
	stoppedAt, restUntil, restartedAt              sql.NullTime
	stoppedWindow, restartedBy, restartReason, why sql.NullString
}

func (l *laneStateScan) dest() []any {
	st := &l.state
	return []any{&st.Stopped, &l.stoppedAt, &st.StoppedSilent, &st.StoppedOf, &l.stoppedWindow, &st.ASilent, &st.AOf, &st.BSilent, &st.BOf,
		&l.restUntil, &st.RestHours, &l.restartedAt, &l.restartedBy, &l.restartReason, &st.SecondAsked, &st.SecondAnswered, &l.why}
}

func (l *laneStateScan) result() domain.EmailValidationLaneState {
	st := l.state
	st.StoppedWindow, st.RestartedBy, st.RestartReason, st.StopReason = l.stoppedWindow.String, l.restartedBy.String, l.restartReason.String, l.why.String
	if l.stoppedAt.Valid {
		t := l.stoppedAt.Time
		st.StoppedAt = &t
	}
	if l.restartedAt.Valid {
		t := l.restartedAt.Time
		st.RestartedAt = &t
	}
	if l.restUntil.Valid && st.Stopped {
		t := l.restUntil.Time
		st.RestUntil = &t
	}
	return st
}

// ---- the pace gate -------------------------------------------------------------------------------

// timeAndCount reads a nullable time and a nullable count as pointers.
func timeAndCount(at sql.NullTime, checks sql.NullInt64) (*time.Time, *int) {
	var t *time.Time
	var n *int
	if at.Valid {
		v := at.Time
		t = &v
	}
	if checks.Valid {
		v := int(checks.Int64)
		n = &v
	}
	return t, n
}

func readGate(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, forUpdate bool, sid string) (domain.EmailValidationGate, error) {
	var g domain.EmailValidationGate
	var day, lastErr, testStatus, testErr, blocked, controlState sql.NullString
	var started, inFlight, webInFlight, success, errAt, testAt, blockedAt, canaryAt, listedAt, controlAt, controlSince, confirmAsked, catchAllAt, restingUntil sql.NullTime
	var testOK, canaryOK sql.NullBool
	var controlSinceChecks, hotmailChecks sql.NullInt64
	var hotmailAt, hotmailUnreliableAt, controlUnreliableAt sql.NullTime
	var hotmailState sql.NullString
	var hotmailUnreliableChecks, controlUnreliableChecks sql.NullInt64
	var acceptsAllDay, proofRefused sql.NullString
	var proofRefusedAt sql.NullTime
	var restRowID, restRowTries sql.NullInt64
	var rejectedBefore int
	var refusalPeople sql.NullInt64
	var brakesJSON []byte
	var web, mail laneStateScan
	query := `SELECT to_char(day, 'YYYY-MM-DD'), probes_today, last_started_at, in_flight_until, web_in_flight_until, last_success_at,
		last_error, last_error_at, last_test_at, last_test_ok, last_test_status, last_test_error,
		blocked_reason, blocked_at, canary_at, canary_ok, no_answer_streak, ip_listed_at, canary_wanted, brakes,
		` + laneStateColumns("web_") + `,
		` + laneStateColumns("mail_") + `,
		mail_control_at, mail_control_state, mail_control_since,
		CASE WHEN mail_control_check_id IS NULL THEN NULL ELSE
			(SELECT COUNT(*) FROM email_validation_lane_checks c WHERE c.lane = '` + domain.EmailValidationLaneMicrosoftMail + `' AND c.server = ` + sid + ` AND c.id > mail_control_check_id) END,
		mail_control_wanted, mail_invalid_streak, mail_confirm_asked_at,
		mail_hotmail_control_at, mail_hotmail_control_state,
		CASE WHEN mail_hotmail_control_check_id IS NULL THEN NULL ELSE
			(SELECT COUNT(*) FROM email_validation_lane_checks c WHERE c.lane = '` + domain.EmailValidationLaneMicrosoftMail + `' AND c.server = ` + sid + ` AND c.id > mail_hotmail_control_check_id) END,
		mail_hotmail_control_wanted, mail_hotmail_control_accepted,
		mail_hotmail_control_rested, mail_hotmail_control_unreliable_at,
		CASE WHEN mail_hotmail_control_unreliable_check_id IS NULL THEN NULL ELSE
			(SELECT COUNT(*) FROM email_validation_lane_checks c WHERE c.lane = '` + domain.EmailValidationLaneMicrosoftMail + `' AND c.server = ` + sid + ` AND c.id > mail_hotmail_control_unreliable_check_id) END,
		mail_control_rested, mail_control_failed, mail_control_unreliable_at,
		CASE WHEN mail_control_unreliable_check_id IS NULL THEN NULL ELSE
			(SELECT COUNT(*) FROM email_validation_lane_checks c WHERE c.lane = '` + domain.EmailValidationLaneMicrosoftMail + `' AND c.server = ` + sid + ` AND c.id > mail_control_unreliable_check_id) END,
		mail_hotmail_control_failed, to_char(mail_accepts_all_day, 'YYYY-MM-DD'), mail_accepts_all_passed,
		mail_proof_refused, mail_proof_refused_at, mail_proof_pending, mail_rejected_before, mail_refusal_people,
		mail_proof_catchall, mail_proof_catchall_at, resting_until, rest_bad_tries, rest_row_id, rest_row_tries, COALESCE(asked_host, '')
		FROM email_validation_state WHERE id = ` + sid + ``
	if forUpdate {
		query += ` FOR UPDATE`
	}
	dests := []any{&day, &g.ProbesToday, &started, &inFlight, &webInFlight, &success, &lastErr, &errAt,
		&testAt, &testOK, &testStatus, &testErr, &blocked, &blockedAt, &canaryAt, &canaryOK, &g.NoAnswerStreak, &listedAt, &g.CanaryWanted, &brakesJSON}
	dests = append(dests, web.dest()...)
	dests = append(dests, mail.dest()...)
	dests = append(dests, &controlAt, &controlState, &controlSince, &controlSinceChecks, &g.MailControl.Wanted, &g.MailInvalidStreak, &confirmAsked,
		&hotmailAt, &hotmailState, &hotmailChecks, &g.HotmailControl.Wanted, &g.HotmailControl.Accepted,
		&g.HotmailControl.Rested, &hotmailUnreliableAt, &hotmailUnreliableChecks,
		&g.MailControl.Rested, &g.MailControl.Failed, &controlUnreliableAt, &controlUnreliableChecks,
		&g.HotmailControl.Failed, &acceptsAllDay, &g.AcceptsAllPassed, &proofRefused, &proofRefusedAt, &g.MailProofPending, &rejectedBefore, &refusalPeople,
		&g.MailProofCatchAll, &catchAllAt, &restingUntil, &g.RestBadTries, &restRowID, &restRowTries, &g.AskedHost)
	if err := q.QueryRowContext(ctx, query).Scan(dests...); err != nil {
		return g, err
	}
	w := web.result()
	g.WebStopped, g.WebStoppedAt, g.WebStoppedSilent, g.WebStoppedOf, g.WebStoppedWindow = w.Stopped, w.StoppedAt, w.StoppedSilent, w.StoppedOf, w.StoppedWindow
	g.WebASilent, g.WebAOf, g.WebBSilent, g.WebBOf = w.ASilent, w.AOf, w.BSilent, w.BOf
	g.WebRestUntil, g.WebRestHours, g.WebRestartedAt, g.WebRestartedBy, g.WebRestartReason = w.RestUntil, w.RestHours, w.RestartedAt, w.RestartedBy, w.RestartReason
	g.WebSecondAsked, g.WebSecondAnswered = w.SecondAsked, w.SecondAnswered
	g.Mail = mail.result()
	g.Mail.RejectedBefore = rejectedBefore
	if refusalPeople.Valid {
		g.Mail.RefusalPeople = int(refusalPeople.Int64)
	}
	g.MailControl.State = controlState.String
	if controlAt.Valid {
		t := controlAt.Time
		g.MailControl.At = &t
	}
	if controlSince.Valid {
		t := controlSince.Time
		g.MailControl.Since = &t
	}
	if controlSinceChecks.Valid {
		n := int(controlSinceChecks.Int64)
		g.MailControl.ChecksSince = &n
	}
	g.HotmailControl.State = hotmailState.String
	if hotmailAt.Valid {
		t := hotmailAt.Time
		g.HotmailControl.At = &t
	}
	if hotmailChecks.Valid {
		n := int(hotmailChecks.Int64)
		g.HotmailControl.ChecksSince = &n
	}
	g.HotmailControl.UnreliableAt, g.HotmailControl.UnreliableChecks = timeAndCount(hotmailUnreliableAt, hotmailUnreliableChecks)
	g.MailControl.UnreliableAt, g.MailControl.UnreliableChecks = timeAndCount(controlUnreliableAt, controlUnreliableChecks)
	g.AcceptsAllDay, g.MailProofRefused = acceptsAllDay.String, proofRefused.String
	if proofRefusedAt.Valid {
		t := proofRefusedAt.Time
		g.MailProofRefusedAt = &t
	}
	if confirmAsked.Valid {
		t := confirmAsked.Time
		g.MailConfirmAskedAt = &t
	}
	if catchAllAt.Valid {
		t := catchAllAt.Time
		g.MailProofCatchAllAt = &t
	}
	g.RestingUntil = nullTimePtr(restingUntil)
	g.RestRowID, g.RestRowTries = restRowID.Int64, int(restRowTries.Int64)
	g.Brakes = parseBrakes(brakesJSON)
	g.Day = day.String
	if started.Valid {
		t := started.Time
		g.LastStartedAt = &t
	}
	if inFlight.Valid {
		t := inFlight.Time
		g.InFlightUntil = &t
	}
	if webInFlight.Valid {
		t := webInFlight.Time
		g.WebInFlightUntil = &t
	}
	if success.Valid {
		t := success.Time
		g.LastSuccessAt = &t
	}
	g.LastError = lastErr.String
	if errAt.Valid {
		t := errAt.Time
		g.LastErrorAt = &t
	}
	if testAt.Valid {
		g.LastTest = &domain.EmailValidationLastTest{At: testAt.Time, OK: testOK.Bool, Status: testStatus.String, Error: testErr.String}
	}
	g.BlockedReason = blocked.String
	if blockedAt.Valid {
		t := blockedAt.Time
		g.BlockedAt = &t
	}
	if canaryAt.Valid {
		t := canaryAt.Time
		g.CanaryAt = &t
	}
	if canaryOK.Valid {
		v := canaryOK.Bool
		g.CanaryOK = &v
	}
	if listedAt.Valid {
		t := listedAt.Time
		g.IPListedAt = &t
	}
	return g, nil
}

func (r *emailValidationRepository) AcquireProbeSlot(ctx context.Context, workspaceID string, req domain.EmailValidationSlotRequest) (domain.EmailValidationSlot, error) {
	sid := r.sid()
	var slot domain.EmailValidationSlot
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return slot, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return slot, err
	}
	defer func() { _ = tx.Rollback() }()

	lane := req.Lane
	if lane == "" {
		lane = domain.EmailValidationLanePort25
	}
	// The mail-server lane is not a slot of its own: it takes the port-25 lane's (its starts a minute, one
	// at a time), under its own pace key. Only its stop is its own.
	stopLane := lane
	if lane == domain.EmailValidationLaneMicrosoftMail {
		lane = domain.EmailValidationLanePort25
	}
	// The row lock is the single flight of both lanes: two workers asking at once are served one
	// after the other, whatever lane they ask for.
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return slot, err
	}
	// Kept as long as the longest gap a group may have: forgotten earlier, a slow group would be
	// asked too soon.
	if _, err := tx.ExecContext(ctx, `DELETE FROM email_validation_pace_starts WHERE started_at < $1`, req.Now.Add(-domain.EmailValidationMaxPaceWindow-time.Minute)); err != nil {
		return slot, err
	}
	// R7: the daily cap is one number over all servers, checked and counted atomically. With a cap the state rows are locked in the order of their
	// id, whatever server asks, and their counts of the day are added; two servers asking at the same moment never go over it by one. Without a cap
	// only the bound server's own row is locked, as it always was.
	capped := req.DailyCap > 0 && !req.DontCount
	if capped {
		if _, err := tx.ExecContext(ctx, `SELECT id FROM email_validation_state ORDER BY id FOR UPDATE`); err != nil {
			return slot, fmt.Errorf("failed to lock the servers' rows: %w", err)
		}
	}
	previous, err := readGate(ctx, tx, true, sid)
	if err != nil {
		return slot, fmt.Errorf("failed to read the pace gate: %w", err)
	}
	slot.Previous = previous
	slot.Current = previous

	// A stopped Microsoft lane stays stopped, whoever asks and whenever: only a workspace owner
	// starting it again opens it.
	if (stopLane == domain.EmailValidationLaneWeb && previous.WebStopped) || (stopLane == domain.EmailValidationLaneMicrosoftMail && previous.Mail.Stopped) {
		return slot, nil
	}
	// The lane's single flight: one probe of the lane at a time.
	inFlight := previous.InFlightUntil
	if lane == domain.EmailValidationLaneWeb {
		inFlight = previous.WebInFlightUntil
	}
	if inFlight != nil && inFlight.After(req.Now) {
		return slot, nil
	}
	// The rolling windows: the group's own pace in its own window, and the port-25 lane's shared
	// ceiling in a minute.
	groupWindow := req.GroupWindow
	if groupWindow <= 0 {
		groupWindow = time.Minute
	}
	var groupStarts, laneStarts int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FILTER (WHERE provider_group = $2 AND started_at > $4), COUNT(*) FILTER (WHERE lane = $3 AND started_at > $1)
		FROM email_validation_pace_starts WHERE server = `+sid+` AND started_at > LEAST($1::timestamptz, $4::timestamptz)`,
		req.Now.Add(-time.Minute), req.Group, lane, req.Now.Add(-groupWindow)).Scan(&groupStarts, &laneStarts); err != nil {
		return slot, fmt.Errorf("failed to read the pace windows: %w", err)
	}
	if req.GroupPace <= 0 || groupStarts >= req.GroupPace {
		return slot, nil
	}
	if lane == domain.EmailValidationLanePort25 && laneStarts >= domain.EmailValidationLaneCeiling(req.LanePace) {
		return slot, nil
	}
	startAt := req.Now
	// The checker's own gate is a bucket (two at once, then one at the rate), not a count of any sixty seconds: the starts of the last minutes of this
	// server's port-25 slot (the controls included, as everybody) go through the same bucket, in the one place it is written
	// (domain.EmailValidationBucketAllows). The rolling count above stays as the hard ceiling.
	if lane == domain.EmailValidationLanePort25 {
		starts, err := bucketStarts(ctx, tx, sid, req.Now)
		if err != nil {
			return slot, err
		}
		// The start is never earlier than the last one: a request that waited for the lock is counted from the moment of the start in front of it.
		if n := len(starts); n > 0 && starts[n-1].After(startAt) {
			startAt = starts[n-1]
		}
		if !domain.EmailValidationBucketAllows(starts, req.LanePace, startAt) {
			return slot, nil
		}
	}
	today := previous.ProbesToday
	if previous.Day != req.Day {
		today = 0
	}
	if !req.DontCount {
		if capped {
			// What every server started today (the rows are locked): the cap is theirs together. Each row keeps its own count.
			var all int
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(probes_today), 0) FROM email_validation_state WHERE day = $1::date`, req.Day).Scan(&all); err != nil {
				return slot, fmt.Errorf("failed to add the servers' counts of the day: %w", err)
			}
			if all >= req.DailyCap {
				return slot, nil
			}
		}
		today++
	}
	until := req.Now.Add(req.Lease)
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_pace_starts (started_at, lane, provider_group, server) VALUES ($1, $2, $3, `+sid+`)`,
		startAt, lane, req.Group); err != nil {
		return slot, err
	}
	// The day's starts per server and provider (the status shows the split of the checks of today on STARTS, not answers: a server that asks
	// and gets silence is not one that asks less), in the same transaction as the start itself.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO email_validation_server_days (day, server, provider_group, starts) VALUES ($1::date, `+sid+`, $2, 1)
		ON CONFLICT (server, day, provider_group) DO UPDATE SET starts = email_validation_server_days.starts + 1`, req.Day, req.Group); err != nil {
		return slot, err
	}
	if lane == domain.EmailValidationLaneWeb {
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_validation_state SET day = $1::date, probes_today = $2, last_started_at = $3,
				web_in_flight_until = $4, web_in_flight_token = $5 WHERE id = `+sid+``,
			req.Day, today, req.Now, until, req.Token); err != nil {
			return slot, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_validation_state SET day = $1::date, probes_today = $2, last_started_at = $3,
				in_flight_until = $4, in_flight_token = $5 WHERE id = `+sid+``,
			req.Day, today, req.Now, until, req.Token); err != nil {
			return slot, err
		}
	}
	if err := tx.Commit(); err != nil {
		return slot, err
	}
	slot.Acquired = true
	slot.Current = domain.EmailValidationGate{Day: req.Day, ProbesToday: today, LastStartedAt: previous.LastStartedAt,
		InFlightUntil: previous.InFlightUntil, WebInFlightUntil: previous.WebInFlightUntil,
		LastSuccessAt: previous.LastSuccessAt, LastError: previous.LastError, LastErrorAt: previous.LastErrorAt, LastTest: previous.LastTest}
	if lane == domain.EmailValidationLaneWeb {
		slot.Current.WebInFlightUntil = &until
	} else {
		slot.Current.InFlightUntil = &until
	}
	return slot, nil
}

func (r *emailValidationRepository) ReleaseProbeSlot(ctx context.Context, workspaceID, token string, refund bool) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	refundBy := 0
	if refund {
		refundBy = 1
	}
	// The token names the lane it holds; the other lane's lease is never touched.
	_, err = db.ExecContext(ctx, `
		UPDATE email_validation_state SET
			in_flight_until = CASE WHEN in_flight_token = $1 THEN NULL ELSE in_flight_until END,
			in_flight_token = CASE WHEN in_flight_token = $1 THEN NULL ELSE in_flight_token END,
			web_in_flight_until = CASE WHEN web_in_flight_token = $1 THEN NULL ELSE web_in_flight_until END,
			web_in_flight_token = CASE WHEN web_in_flight_token = $1 THEN NULL ELSE web_in_flight_token END,
			probes_today = GREATEST(probes_today - (CASE WHEN in_flight_token = $1 OR web_in_flight_token = $1 THEN $2 ELSE 0 END), 0)
		WHERE id = `+sid+` AND (in_flight_token = $1 OR web_in_flight_token = $1)`, token, refundBy)
	return err
}

// HoldProbeSlot moves the end of the lease the token holds to until, in the same statement that
// gives the call back to the day's count (when refund): the lane stays taken for the wait the
// checker named, the claiming transaction of the row is never kept open for it.
func (r *emailValidationRepository) HoldProbeSlot(ctx context.Context, workspaceID, token string, until time.Time, refund bool) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	refundBy := 0
	if refund {
		refundBy = 1
	}
	_, err = db.ExecContext(ctx, `
		UPDATE email_validation_state SET
			in_flight_until = CASE WHEN in_flight_token = $1 THEN $2::timestamptz ELSE in_flight_until END,
			web_in_flight_until = CASE WHEN web_in_flight_token = $1 THEN $2::timestamptz ELSE web_in_flight_until END,
			probes_today = GREATEST(probes_today - (CASE WHEN in_flight_token = $1 OR web_in_flight_token = $1 THEN $3 ELSE 0 END), 0)
		WHERE id = `+sid+` AND (in_flight_token = $1 OR web_in_flight_token = $1)`, token, until.UTC(), refundBy)
	return err
}

// ---- the pace windows and the trust guard --------------------------------------------------------

// bucketStarts are the starts of one server's port-25 slot in the last EmailValidationBucketLookback, oldest first, as the bucket replays them: EVERY
// start the slot holds, also one stamped a little later than the moment of the request that asks (B9: a request that waited for the state row's lock
// carries a moment from before the start the request in front of it wrote).
func bucketStarts(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, sid string, now time.Time) ([]time.Time, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT started_at FROM email_validation_pace_starts WHERE server = `+sid+` AND lane = $1 AND started_at > $2 ORDER BY started_at`,
		domain.EmailValidationLanePort25, now.Add(-domain.EmailValidationBucketLookback))
	if err != nil {
		return nil, fmt.Errorf("failed to read the starts the bucket is replayed over: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []time.Time
	for rows.Next() {
		var at time.Time
		if err := rows.Scan(&at); err != nil {
			return nil, err
		}
		out = append(out, at)
	}
	return out, rows.Err()
}

func (r *emailValidationRepository) PaceSnapshot(ctx context.Context, workspaceID string, now time.Time, windows map[string]time.Duration) (domain.EmailValidationPace, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return domain.EmailValidationPace{}, err
	}
	snapshot := domain.EmailValidationPace{GroupStarts: map[string]int{}, RecentStarts: map[string]int{}, OldestStartAt: map[string]time.Time{}, LastStartAt: map[string]time.Time{}}
	gate, err := readGate(ctx, db, false, r.sid())
	if errors.Is(err, sql.ErrNoRows) {
		return snapshot, nil
	}
	if err != nil {
		return snapshot, fmt.Errorf("failed to read the pace gate: %w", err)
	}
	if gate.InFlightUntil != nil && gate.InFlightUntil.After(now) {
		free := *gate.InFlightUntil
		snapshot.Port25FreeAt = &free
	}
	if gate.WebInFlightUntil != nil && gate.WebInFlightUntil.After(now) {
		free := *gate.WebInFlightUntil
		snapshot.WebFreeAt = &free
	}
	// Every start of the last hour (a few hundred at the paces in use), oldest first: each group is counted in its own
	// window, the same one AcquireProbeSlot counts in, and the lanes in the last minute.
	rows, err := db.QueryContext(ctx, `
		SELECT lane, COALESCE(provider_group, 'other'), started_at
		FROM email_validation_pace_starts WHERE server = `+r.sid()+` AND started_at > $1 ORDER BY started_at`, now.Add(-domain.EmailValidationMaxPaceWindow))
	if err != nil {
		return snapshot, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var lane, group string
		var started time.Time
		if err := rows.Scan(&lane, &group, &started); err != nil {
			return snapshot, err
		}
		if lane != domain.EmailValidationLaneWeb {
			snapshot.LastStartAt[group] = started // oldest first, so the last one wins
			if started.After(now.Add(-domain.EmailValidationTurnShareWindow)) {
				snapshot.RecentStarts[group]++
			}
			if started.After(now.Add(-domain.EmailValidationBucketLookback)) && !started.After(now) {
				snapshot.Port25StartTimes = append(snapshot.Port25StartTimes, started) // oldest first: what the bucket is replayed over
			}
		}
		window := windows[group]
		if window <= 0 {
			window = time.Minute
		}
		if started.After(now.Add(-window)) {
			if snapshot.GroupStarts[group] == 0 {
				snapshot.OldestStartAt[group] = started
			}
			snapshot.GroupStarts[group]++
		}
		if !started.After(now.Add(-time.Minute)) {
			continue
		}
		if lane == domain.EmailValidationLaneWeb {
			snapshot.WebStarts++
			continue
		}
		if snapshot.Port25Starts == 0 {
			oldest := started
			snapshot.Port25OldestStart = &oldest
		}
		snapshot.Port25Starts++
	}
	return snapshot, snapshotErr(rows)
}

func snapshotErr(rows *sql.Rows) error { return rows.Err() }

// answerWindowSQL reads a group's last real answers: how many ($2 at most), and how many of them
// were rejected as invalid. A real answer is what the checker said about the mailbox: safe or
// risky (the row passed or was approved with that result) or invalid (the row was rejected with
// reason code invalid and an empty result: that is how the worker writes a verdict). No answer,
// unknown, a contact the database refuses (insert_failed), an invalid in doubt (in_doubt) and a
// full mailbox (full_mailbox: few, and the index does not hold them) are not counted. The
// predicate is the one of idx_email_validation_rows_answers.
const answerWindowSQL = `
	SELECT COUNT(*), COUNT(*) FILTER (WHERE state = 'rejected') FROM (
		SELECT state FROM email_validation_rows WHERE provider_group = $1 AND stage = 'probe' AND server = $3
			AND ((state IN ('approved', 'passed') AND result IN ('safe', 'risky'))
				OR (state = 'rejected' AND reason_code = 'invalid'))
		ORDER BY checked_at DESC, id DESC LIMIT $2) recent`

// RecentMailboxChecks: see the interface.
func (r *emailValidationRepository) RecentMailboxChecks(ctx context.Context, workspaceID string, emails []string, since time.Time) (map[string]domain.EmailCheckWrite, error) {
	checks := map[string]domain.EmailCheckWrite{}
	if len(emails) == 0 {
		return checks, nil
	}
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT c.email, c.email_check_status, COALESCE(c.email_check_reason, ''), c.email_check_at FROM contacts c
		WHERE c.email = ANY($1) AND c.email_check_source = $2 AND c.email_check_status IN ('valid', 'risky', 'invalid') AND c.email_check_at > $3
		  AND NOT EXISTS (SELECT 1 FROM email_suppression_lifts l WHERE l.email = c.email AND l.lifted_at > c.email_check_at)`,
		pq.Array(emails), domain.EmailCheckSourceSMTPProbe, since.UTC())
	if err != nil {
		return nil, fmt.Errorf("failed to read the recent mailbox checks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		check := domain.EmailCheckWrite{Source: domain.EmailCheckSourceSMTPProbe}
		if err := rows.Scan(&check.Email, &check.Status, &check.Reason, &check.At); err != nil {
			return nil, fmt.Errorf("failed to scan a recent mailbox check: %w", err)
		}
		checks[check.Email] = check
	}
	return checks, rows.Err()
}

// brakeHolds is the trust brake's rule over a window.
func brakeHolds(answers, invalid int) bool {
	return invalid >= domain.EmailValidationBrakeMin && float64(invalid) >= domain.EmailValidationBrakeShare*float64(answers)
}

// refreshBrake reads the group's window again and keeps the brake on the gate's row: set, with
// the moment it began to hold, while it holds; cleared when the window recovers.
func refreshBrake(ctx context.Context, tx *sql.Tx, group string, at time.Time, sid string) error {
	var answers, invalid int
	if err := tx.QueryRowContext(ctx, answerWindowSQL, group, domain.EmailValidationBrakeWindow, sid).Scan(&answers, &invalid); err != nil {
		return fmt.Errorf("failed to read the group's answer window: %w", err)
	}
	if !brakeHolds(answers, invalid) {
		_, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET brakes = brakes - $1::text WHERE id = `+sid+` AND brakes ? $1::text`, group)
		return err
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE email_validation_state SET brakes = jsonb_set(brakes, ARRAY[$1::text],
			jsonb_build_object('invalid', $2::int, 'of', $3::int, 'since', COALESCE(brakes -> $1::text -> 'since', to_jsonb($4::text)))) WHERE id = `+sid+``,
		group, invalid, answers, at.UTC().Format(time.RFC3339Nano))
	return err
}

// parseBrakes reads the gate's brakes, in the order of the provider groups.
func parseBrakes(raw []byte) []domain.EmailValidationBrake {
	var stored map[string]struct {
		Invalid int       `json:"invalid"`
		Of      int       `json:"of"`
		Since   time.Time `json:"since"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &stored) != nil {
		return nil
	}
	var out []domain.EmailValidationBrake
	for _, group := range domain.EmailValidationGroupsInOrder {
		if b, ok := stored[group]; ok {
			out = append(out, domain.EmailValidationBrake{ProviderGroup: group, Invalid: b.Invalid, Of: b.Of, Since: b.Since})
		}
	}
	return out
}

// GroupAnswerWindow answers the group's last real probe answers and how many were invalid: the
// share brake of the trust guard (Build B's BRAKE_WINDOW, crm_smtp_probe.py line 81). A real
// answer is what the checker said about the mailbox: safe or risky (the row passed or was
// approved with that result) or invalid (the row was rejected with reason code invalid, an empty
// result: that is how the worker writes a verdict). No answer, unknown, a contact the database
// refused (insert_failed) and an invalid in doubt (in_doubt) are not answers.
func (r *emailValidationRepository) GroupAnswerWindow(ctx context.Context, workspaceID, group string, window int) (int, int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, 0, err
	}
	var answers, invalid int
	err = db.QueryRowContext(ctx, answerWindowSQL, group, window, r.serverID()).Scan(&answers, &invalid)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to read the group's answer window: %w", err)
	}
	return answers, invalid, nil
}

// SetBlocked records the fault that stops the worker; an empty reason clears it.
func (r *emailValidationRepository) SetBlocked(ctx context.Context, workspaceID, reason string, at time.Time) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	var reasonArg interface{}
	var atArg interface{}
	if reason != "" {
		reasonArg, atArg = reason, at
	}
	_, err = db.ExecContext(ctx, `
		UPDATE email_validation_state SET blocked_reason = $1, blocked_at = $2 WHERE id = `+sid+``, reasonArg, atArg)
	return err
}

// RecordLaneCheck records one check of a lane of the Microsoft checks (the browser's or the mail server's)
// in the window of its address and stops the lane when more than the window's limit of its last 30 checks
// since the lane's last restart got no answer: window a (every Microsoft domain except outlook.com) at its
// limit, window b (outlook.com) at its own, either one stopping the whole lane. A second check (second) is
// stored and counted like a first one. The gate's row is locked for it, so two workers never both stop it
// or miscount, the count is read back from the stored checks, and both windows' counts are kept on
// the gate's row for the status. The columns are the lane's by prefix: one counter, one code.
func (r *emailValidationRepository) RecordLaneCheck(ctx context.Context, workspaceID, lane, window string, at time.Time, answered, second bool, limits domain.EmailValidationLaneLimits) (domain.EmailValidationLaneCheckResult, error) {
	sid := r.sid()
	var result domain.EmailValidationLaneCheckResult
	if window != domain.EmailValidationLaneWindowB {
		window = domain.EmailValidationLaneWindowA
	}
	prefix := lanePrefix(lane)
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return result, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return result, err
	}
	var already bool
	var since int64
	var lastRest int
	if err := tx.QueryRowContext(ctx, `SELECT `+prefix+`stopped, `+prefix+`since_check_id, `+prefix+`rest_hours FROM email_validation_state WHERE id = `+sid+` FOR UPDATE`).Scan(&already, &since, &lastRest); err != nil {
		return result, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_lane_checks (lane, lane_window, at, answered, second, server) VALUES ($1, $2, $3, $4, $5, `+sid+`)`, lane, window, at.UTC(), answered, second); err != nil {
		return result, err
	}
	var of, silent int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*), COUNT(*) FILTER (WHERE NOT answered) FROM (
			SELECT answered FROM email_validation_lane_checks WHERE lane = $1 AND server = `+sid+` AND lane_window = $2 AND id > $3 ORDER BY id DESC LIMIT $4) w`,
		lane, window, since, domain.EmailValidationLaneWindow).Scan(&of, &silent); err != nil {
		return result, err
	}
	// Only the last hundred checks of each window are kept: more than the window ever reads.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM email_validation_lane_checks WHERE lane = $1 AND server = `+sid+` AND lane_window = $2 AND id < COALESCE(
			(SELECT id FROM email_validation_lane_checks WHERE lane = $1 AND server = `+sid+` AND lane_window = $2 ORDER BY id DESC OFFSET 100 LIMIT 1), 0)`, lane, window); err != nil {
		return result, err
	}
	limit := limits.A
	column := prefix + "a"
	if window == domain.EmailValidationLaneWindowB {
		limit, column = limits.B, prefix+"b"
	}
	if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET `+column+`_silent = $1, `+column+`_of = $2 WHERE id = `+sid+``, silent, of); err != nil {
		return result, err
	}
	if !already && silent > limit {
		stop, err := stopLane(ctx, tx, sid, r.peers, lane, at, window, silent, of, lastRest, since, "", limits.Rests, time.Time{})
		if err != nil {
			return result, err
		}
		result.Stopped, result.StoppedBy = true, window
		result.RestUntil, result.RestHours = stop.until, stop.hours
	}
	var aSilent, aOf, bSilent, bOf int
	if err := tx.QueryRowContext(ctx, `SELECT `+prefix+`a_silent, `+prefix+`a_of, `+prefix+`b_silent, `+prefix+`b_of FROM email_validation_state WHERE id = `+sid+``).Scan(&aSilent, &aOf, &bSilent, &bOf); err != nil {
		return result, err
	}
	result.A = domain.EmailValidationLaneWindowCount{Silent: aSilent, Of: aOf, Max: limits.A}
	result.B = domain.EmailValidationLaneWindowCount{Silent: bSilent, Of: bOf, Max: limits.B}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}

// laneStopped is what stopping a lane came to.
type laneStopped struct {
	until time.Time
	hours int
	// rejectedBefore is how many people housekeeping had rejected as invalid in the hours before a proven spell (countRejectedBefore); 0 for
	// every other stop.
	rejectedBefore int
	// refusalPeople is how many different people the refusals in a row came from, at a stop for refusals; 0 for every other stop.
	refusalPeople int
}

// countRejectedBefore is how many people of the mail-server lane were rejected as invalid in the EmailValidationMailRejectedLookBack before
// "at": every one of them was on a second confirmation, for nobody is rejected on one. It runs where a spell of refusals is proven, so that
// the stop's log line and the status can say who was rejected on answers that may have been the spell's. The WHERE names the partial index
// idx_email_validation_rows_answers (provider group, checked_at), whose predicate is the probe's real answers; the lane is the filter.
func countRejectedBefore(ctx context.Context, tx *sql.Tx, sid string, at time.Time) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM email_validation_rows r WHERE r.provider_group = $1 AND r.stage = $2 AND r.state = $3 AND r.reason_code = $4
		  AND r.lane = $5 AND r.checked_at >= $6 AND r.checked_at <= $7 AND r.server = `+sid+``,
		domain.EmailValidationGroupMicrosoft, domain.EmailValidationStageProbe, domain.EmailValidationRowRejected, domain.EmailValidationReasonInvalid,
		domain.EmailValidationLaneMicrosoftMail, at.UTC().Add(-domain.EmailValidationMailRejectedLookBack), at.UTC()).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("failed to count the people rejected before a spell of refusals: %w", err)
	}
	return n, nil
}

// releaseMailInvalidWaiting frees every row that waits for a confirmation of its "invalid" answer, on the open
// transaction, which holds the gate's row. An "invalid" of the mail-server lane may have been a refusal of our own server, so
// one from before a stop, a pause or a start by hand is never confirmed by a good answer after it: the person is asked
// again. What it becomes depends on the round:
//
//   - A first refusal that waits (ms_invalid_waiting) is an ordinary waiting row again: the marker and the time are gone,
//     the tries and the place are kept.
//   - A second refusal that waits (ms_invalid_waiting_again) is a second check again, with the first refusal remembered
//     (state retry, ms_invalid_once), due at secondCheckAt: the first refusal WAS confirmed, and that stays true. The row
//     changes from waiting to retry here, so the job's counters (n_waiting, n_retry) move with it, by the same number per
//     job, in the same statement.
//
// The memory of a first refusal that was confirmed (ms_invalid_once on a second check) is not touched here: only takeBackYoungNotes
// forgets it, and only at a stop that proves a spell of refusals or when the proof was refused and the next one answered. Rows that were already confirmed (ms_invalid_confirmed, ...again) stay confirmed. Rows held by a worker right now are
// skipped, never waited for. dueBy leaves the rows whose wait was over by then to the worker, which ends it with a try used
// (a paused job's are still there when the rest is over). Returns how many were released.
func releaseMailInvalidWaiting(ctx context.Context, tx *sql.Tx, sid string, dueBy *time.Time, secondCheckAt time.Time) (int, error) {
	if err := lockMailJobs(ctx, tx, sid); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE email_validation_rows SET reason_code = NULL, retry_at = NULL WHERE id IN (
			SELECT r.id FROM email_validation_rows r WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code = $3 AND r.server = `+sid+`
			  AND ($2::timestamptz IS NULL OR r.retry_at > $2)
			ORDER BY r.id FOR UPDATE SKIP LOCKED)`,
		domain.EmailValidationLaneMicrosoftMail, dueBy, domain.EmailValidationReasonMSInvalidWaiting)
	if err != nil {
		return 0, fmt.Errorf("failed to release the answers that wait for a good one: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	var second int
	err = tx.QueryRowContext(ctx, `
		WITH moved AS (
			UPDATE email_validation_rows SET state = 'retry', reason_code = $3, retry_at = $4 WHERE id IN (
				SELECT r.id FROM email_validation_rows r WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code = $5 AND r.server = `+sid+`
				  AND ($2::timestamptz IS NULL OR r.retry_at > $2)
				ORDER BY r.id FOR UPDATE SKIP LOCKED)
			RETURNING job_id
		), per_job AS (
			SELECT job_id, COUNT(*) AS n FROM moved GROUP BY job_id
		), counted AS (
			UPDATE email_validation_jobs j SET n_waiting = j.n_waiting - p.n, n_retry = j.n_retry + p.n, updated_at = NOW()
			FROM per_job p WHERE j.id = p.job_id RETURNING p.n
		)
		SELECT COALESCE((SELECT SUM(n) FROM per_job), 0)`,
		domain.EmailValidationLaneMicrosoftMail, dueBy, domain.EmailValidationReasonMSInvalidOnce, secondCheckAt.UTC(),
		domain.EmailValidationReasonMSInvalidWaitingAgain).Scan(&second)
	if err != nil {
		return 0, fmt.Errorf("failed to make the second refusals that wait second checks: %w", err)
	}
	return int(n) + second, nil
}

// lockJobsInOrder takes the locks of the jobs whose counters a transaction is about to move, all at once and in the order of their id (round 3, point 3
// and C5): every transaction that changes the counters of more than one job (a release, a stop, a decision with its stop) calls it before the first
// counter, so two of them can not wait for each other. Besides the jobs named, it locks the jobs that have second waits or second confirmations of
// the servers named (the rows a release of those servers moves from waiting to retry, and so the only ones whose counters it moves). A job that has
// nothing of the kind is not locked. The lock is the one the counters' own UPDATE takes (FOR NO KEY UPDATE: rows may still be inserted for the job),
// so it is taken earlier and in order, never stronger. Locks held already are held again at no cost.
func lockJobsInOrder(ctx context.Context, tx *sql.Tx, jobIDs []string, servers []int) error {
	if len(jobIDs) == 0 && len(servers) == 0 {
		return nil
	}
	ids := slices.Clone(jobIDs)
	if ids == nil {
		ids = []string{}
	}
	if len(servers) == 0 {
		if _, err := tx.ExecContext(ctx, `SELECT j.id FROM email_validation_jobs j WHERE j.id = ANY($1) ORDER BY j.id FOR NO KEY UPDATE`, pq.Array(ids)); err != nil {
			return fmt.Errorf("failed to lock the jobs in the order of their id: %w", err)
		}
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		SELECT j.id FROM email_validation_jobs j
		WHERE j.id = ANY($1) OR j.id IN (
			SELECT r.job_id FROM email_validation_rows r
			WHERE r.lane = $2 AND r.state = 'waiting' AND r.server = ANY($3) AND r.reason_code IN ($4, $5))
		ORDER BY j.id FOR NO KEY UPDATE OF j`,
		pq.Array(ids), domain.EmailValidationLaneMicrosoftMail, pq.Array(servers),
		domain.EmailValidationReasonMSInvalidWaitingAgain, domain.EmailValidationReasonMSInvalidConfirmedAgain)
	if err != nil {
		return fmt.Errorf("failed to lock the jobs in the order of their id: %w", err)
	}
	return nil
}

// lockMailJobs locks, in the order of their id, the jobs whose counters a release of server sid's waiting people moves.
func lockMailJobs(ctx context.Context, tx *sql.Tx, sid string) error {
	server, err := strconv.Atoi(sid)
	if err != nil {
		return err
	}
	return lockJobsInOrder(ctx, tx, nil, []int{server})
}

// takeBackYoungNotes is what a proven spell of refusals does to the confirmations made during it. It takes back the memory of a first refusal
// (ms_invalid_once) from every second check whose time has not come at "at": it was
// confirmed less than ask_again_hours ago, which may have been inside the spell of refusals that is now seen (a Microsoft that refuses most checks for
// some hours, one "safe" in between that confirmed up to five real people, then the lane stops for refusals in a row). The row stays a second
// check with its tries and its place, behind the rest like the others, and a refusal it gets then is the first again: the note never was
// one. A note that was due already is from before the spell and stays.
//
// A first confirmation that is no note yet (ms_invalid_confirmed: a good answer marked the waiting person, housekeeping makes the note a
// moment later, and not while the job is paused or the worker is held) is taken back too: the person is an ordinary waiting row again, the
// marker and the time gone, the tries and the place kept. The row is in state waiting before and after, so the job's counters do not move.
//
// A second confirmation (ms_invalid_confirmed_again) that housekeeping has not decided yet is a second check again, with the first refusal
// remembered, as releaseMailInvalidWaiting makes of a second refusal that still waits: the first refusal is from before the spell, but the
// second one and the good answer that confirmed it are from the spell. State retry, ms_invalid_once, the tries kept, due at secondCheckAt (a
// stop: behind the rest; without one: EmailValidationLaneRetryAfterRest after the moment). The row changes from waiting to retry, so the
// job's counters (n_waiting, n_retry) move with it, by the same number per job, in the same statement.
//
// It must run before the stop moves the times. On the open transaction, which holds the gate's row; rows held by a worker are skipped, never
// waited for. Returns how many were taken back or made second checks again.
func takeBackYoungNotes(ctx context.Context, tx *sql.Tx, sid string, at, secondCheckAt time.Time) (int, error) {
	if err := lockMailJobs(ctx, tx, sid); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE email_validation_rows SET reason_code = NULL, first_server = NULL WHERE id IN (
			SELECT r.id FROM email_validation_rows r WHERE r.lane = $1 AND r.state = 'retry' AND r.reason_code = $2 AND r.retry_at > $3
			  AND COALESCE(r.first_server, 1) = `+sid+`
			ORDER BY r.id FOR UPDATE SKIP LOCKED)`,
		domain.EmailValidationLaneMicrosoftMail, domain.EmailValidationReasonMSInvalidOnce, at.UTC())
	if err != nil {
		return 0, fmt.Errorf("failed to take back the first refusals that were confirmed during a spell of refusals: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	rest, err := releaseConfirmedMail(ctx, tx, sid, secondCheckAt)
	if err != nil {
		return 0, err
	}
	return int(n) + rest, nil
}

// releaseConfirmedMail makes what a good answer of server sid confirmed and housekeeping has not decided yet undecided again, on the open
// transaction: a first confirmation (ms_invalid_confirmed, no note yet) is an ordinary waiting row again, the marker and the time gone, the tries and the
// place kept (the row is waiting before and after, so the job's counters do not move); a second confirmation (ms_invalid_confirmed_again) is a second
// check again with the first refusal remembered (state retry, ms_invalid_once, due at secondCheckAt), and its job's counters move with it. Rows held by
// a worker are skipped, never waited for. Returns how many.
func releaseConfirmedMail(ctx context.Context, tx *sql.Tx, sid string, secondCheckAt time.Time) (int, error) {
	if err := lockMailJobs(ctx, tx, sid); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE email_validation_rows SET reason_code = NULL, retry_at = NULL WHERE id IN (
			SELECT r.id FROM email_validation_rows r WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code = $2 AND r.server = `+sid+`
			ORDER BY r.id FOR UPDATE SKIP LOCKED)`,
		domain.EmailValidationLaneMicrosoftMail, domain.EmailValidationReasonMSInvalidConfirmed)
	if err != nil {
		return 0, fmt.Errorf("failed to take back the first confirmations that were no note yet: %w", err)
	}
	confirmed, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	// Last, so that the notes just made are not the ones the first statement takes back: their time is not at "at" but later.
	var again int
	err = tx.QueryRowContext(ctx, `
		WITH moved AS (
			UPDATE email_validation_rows SET state = 'retry', reason_code = $2, retry_at = $3 WHERE id IN (
				SELECT r.id FROM email_validation_rows r WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code = $4 AND r.server = `+sid+`
				ORDER BY r.id FOR UPDATE SKIP LOCKED)
			RETURNING job_id
		), per_job AS (
			SELECT job_id, COUNT(*) AS n FROM moved GROUP BY job_id
		), counted AS (
			UPDATE email_validation_jobs j SET n_waiting = j.n_waiting - p.n, n_retry = j.n_retry + p.n, updated_at = NOW()
			FROM per_job p WHERE j.id = p.job_id RETURNING p.n
		)
		SELECT COALESCE((SELECT SUM(n) FROM per_job), 0)`,
		domain.EmailValidationLaneMicrosoftMail, domain.EmailValidationReasonMSInvalidOnce, secondCheckAt.UTC(),
		domain.EmailValidationReasonMSInvalidConfirmedAgain).Scan(&again)
	if err != nil {
		return 0, fmt.Errorf("failed to make the second confirmations of a spell of refusals second checks again: %w", err)
	}
	return int(confirmed) + again, nil
}

// stopLane stops the lane on the open transaction, which holds the gate's row: the rest is the next of 12, 24
// and 48 hours (domain.EmailValidationNextRestHours, by how many checks the lane made since it was last
// started; the hours stored and doubled next time are those), and it ends not before notBefore when that is set (zero: no such
// time; the day's limit of the accepts-all reading sets the next 00:00 UTC, so the rest never ends on the day whose count stopped it,
// and only the end moves, never the hours), the second checks still to come wait until it is over and first checks have shown that Microsoft
// answers again, and the made-up control is made not fresh. window and the counts are the ones that stopped
// it ("" and 0 for a stop that is no count: a refusal text, six refusals in a row); why says in words what
// stopped it when it was no count. The row being checked right now is held by its worker, which gives it the
// same time (RestUntil): it is skipped here, never waited for.
func stopLane(ctx context.Context, tx *sql.Tx, sid string, peers bool, lane string, at time.Time, window string, silent, of, lastRest int, since int64, why string, rests domain.EmailValidationLaneRests, notBefore time.Time) (laneStopped, error) {
	prefix := lanePrefix(lane)
	if lane == domain.EmailValidationLaneMicrosoftMail {
		// The jobs of the people this stop gives back are locked before the first of them is moved, in the order of their id: the rule of the order
		// of locks (the state row, which the caller holds, then the jobs by id, then the counters).
		if err := lockMailJobs(ctx, tx, sid); err != nil {
			return laneStopped{}, err
		}
	}
	var made int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_validation_lane_checks WHERE lane = $1 AND server = `+sid+` AND id > $2`, lane, since).Scan(&made); err != nil {
		return laneStopped{}, err
	}
	hours := rests.NextRestHours(lastRest, made)
	until := at.UTC().Add(time.Duration(hours) * time.Hour)
	if until.Before(notBefore) {
		until = notBefore.UTC()
	}
	// The second checks that this stop turns into second checks again are due behind the rest, as always; with another server able to ask (R6)
	// they are due 2 hours after the stop, for that server may go on asking them.
	secondAt := until.Add(domain.EmailValidationLaneRetryAfterRest)
	if peers {
		secondAt = at.UTC().Add(domain.EmailValidationLaneRetryAfterRest)
	}
	refusalPeople := 0
	rejectedBefore := 0
	if lane == domain.EmailValidationLaneMicrosoftMail && (domain.EmailValidationMailStopIsRefusals(why) || why == domain.EmailValidationMailStopRefused) {
		// How many different people the refusals in a row came from, before the stop moves their rows ("6 refusals from 5 people").
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(DISTINCT email) FROM email_validation_rows r
			WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code IN (`+mailWaitingMarkers+`) AND r.server = `+sid,
			domain.EmailValidationLaneMicrosoftMail).Scan(&refusalPeople); err != nil {
			return laneStopped{}, err
		}
		// A stop that proves a spell of refusals (refusals in a row, a refusal text): the confirmations made during it are taken back
		// before the stop moves the times, which is how the ones not due yet are told from the ones from before the spell. The second
		// confirmations that are not decided yet are second checks again, behind the rest. The people housekeeping rejected in the hours before
		// are counted: the stop says how many.
		// A refused proving mailbox that waits for the next one's answer (mail_proof_pending) took them back at that moment already
		// (NoteMailProofRefused), and nobody can have confirmed anybody since (ConfirmMailInvalid waits while it is pending): doing it again
		// would take back the notes that moment made of the second confirmations.
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT mail_proof_pending FROM email_validation_state WHERE id = `+sid+``).Scan(&pending); err != nil {
			return laneStopped{}, err
		}
		if !pending {
			if _, err := takeBackYoungNotes(ctx, tx, sid, at, secondAt); err != nil {
				return laneStopped{}, err
			}
		}
		var err error
		if rejectedBefore, err = countRejectedBefore(ctx, tx, sid, at); err != nil {
			return laneStopped{}, err
		}
	}
	// A stop of the mail-server lane writes the numbers whatever its kind: the next proven spell writes them anew, any other stop makes them 0.
	rejectedColumn := ""
	if lane == domain.EmailValidationLaneMicrosoftMail {
		rejectedColumn = `, mail_rejected_before = ` + strconv.Itoa(rejectedBefore) + `, mail_refusal_people = ` + strconv.Itoa(refusalPeople)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_validation_state SET `+prefix+`stopped = TRUE, `+prefix+`stopped_at = $1, `+prefix+`stopped_silent = $2, `+prefix+`stopped_of = $3, `+prefix+`stopped_window = $4,
			`+prefix+`rest_until = $5, `+prefix+`rest_hours = $6, `+prefix+`stop_reason = $7,
			`+prefix+`restarted_at = NULL, `+prefix+`restarted_by = NULL, `+prefix+`restart_reason = NULL`+rejectedColumn+mailFreshnessReset(lane)+` WHERE id = `+sid+``,
		at.UTC(), silent, of, nullable(window), until, hours, nullable(why)); err != nil {
		return laneStopped{}, err
	}
	if !peers {
		// With another server able to ask the second checks are not moved (R6): the server that rested does not ask them before the time after
		// its rest (a condition in its own claim), and the others go on asking them.
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_validation_rows SET retry_at = $2 WHERE id IN (
				SELECT r.id FROM email_validation_rows r WHERE r.state = 'retry' AND r.lane = $1 AND r.retry_at < $2
				ORDER BY r.id FOR UPDATE SKIP LOCKED)`,
			lane, until.Add(domain.EmailValidationLaneRetryAfterRest)); err != nil {
			return laneStopped{}, err
		}
	}
	// Whatever stopped the mail lane, an "invalid" from before the stop is not confirmed by a good answer after the rest.
	switch {
	case lane == domain.EmailValidationLaneMicrosoftMail && domain.EmailValidationMailStopIsRefusals(why):
		// Six refusals in a row: the answers that made the stop end with the rest as a wait of 24 hours does, with a try
		// used. Kept as they were, the same people would be asked first again, and six dead mailboxes in a row would
		// stop the lane after every rest for ever.
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_validation_rows SET retry_at = $2 WHERE id IN (
				SELECT r.id FROM email_validation_rows r WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code IN (`+mailWaitingMarkers+`) AND r.server = `+sid+`
				ORDER BY r.id FOR UPDATE SKIP LOCKED)`,
			lane, until); err != nil {
			return laneStopped{}, err
		}
	case lane == domain.EmailValidationLaneMicrosoftMail:
		// The ones waiting for a second confirmation become second checks, behind the rest like the others.
		if _, err := releaseMailInvalidWaiting(ctx, tx, sid, nil, secondAt); err != nil {
			return laneStopped{}, err
		}
	}
	return laneStopped{until: until, hours: hours, rejectedBefore: rejectedBefore, refusalPeople: refusalPeople}, nil
}

// StopLane: see the interface.
func (r *emailValidationRepository) StopLane(ctx context.Context, workspaceID, lane string, at time.Time, why string, rests domain.EmailValidationLaneRests) (domain.EmailValidationLaneCheckResult, error) {
	sid := r.sid()
	var result domain.EmailValidationLaneCheckResult
	prefix := lanePrefix(lane)
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return result, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return result, err
	}
	// B2: the stop of a refusal of the old address stops nothing at the new one (a repository that was not bound to an address is never "stale").
	if stale, err := r.staleAddress(ctx, tx); err != nil {
		return result, err
	} else if stale {
		return result, tx.Commit()
	}
	var already bool
	var since int64
	var lastRest int
	if err := tx.QueryRowContext(ctx, `SELECT `+prefix+`stopped, `+prefix+`since_check_id, `+prefix+`rest_hours FROM email_validation_state WHERE id = `+sid+` FOR UPDATE`).Scan(&already, &since, &lastRest); err != nil {
		return result, err
	}
	if already {
		return result, tx.Commit()
	}
	stop, err := stopLane(ctx, tx, sid, r.peers, lane, at, "", 0, 0, lastRest, since, why, rests, time.Time{})
	if err != nil {
		return result, err
	}
	result.Stopped, result.RestUntil, result.RestHours, result.RejectedBefore, result.RefusalPeople = true, stop.until, stop.hours, stop.rejectedBefore, stop.refusalPeople
	if err := tx.Commit(); err != nil {
		return result, err
	}
	return result, nil
}

// NoteMailInvalid: see the interface. The gate's row is locked first, then the rows (held ones skipped, never waited
// for): the same order as every other statement of the lanes, so two workers never wait for each other.
func (r *emailValidationRepository) ReadMailInvalid(ctx context.Context, workspaceID string, at time.Time, limit int, rests domain.EmailValidationLaneRests) (domain.EmailValidationMailInvalid, error) {
	sid := r.sid()
	var result domain.EmailValidationMailInvalid
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return result, err
	}
	var streak, lastRest int
	var already bool
	var since int64
	var restUntil sql.NullTime
	err = db.QueryRowContext(ctx, `SELECT mail_invalid_streak, mail_stopped, mail_since_check_id, mail_rest_hours, mail_rest_until FROM email_validation_state WHERE id = `+sid).
		Scan(&streak, &already, &since, &lastRest, &restUntil)
	if errors.Is(err, sql.ErrNoRows) {
		streak, already, since, lastRest, restUntil = 0, false, 0, 0, sql.NullTime{}
	} else if err != nil {
		return result, err
	}
	streak++
	result.Streak = streak
	if already {
		// An answer that comes in while the lane rests (a check that began before the stop) is from before it too: it waits
		// for nothing. The ones before it have what the stop gave them (RestUntil is what the worker gives a second check).
		if restUntil.Valid {
			result.RestUntil = restUntil.Time
		}
		result.Released = true
		return result, nil
	}
	if streak < limit {
		return result, nil
	}
	// This is the one that makes the limit: none of them is ever confirmed, and their rows wait for the end of the rest.
	// What the rest will be is read here (for the decision's own time and the log line); the write rides with the row.
	var made int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_validation_lane_checks WHERE lane = $1 AND server = `+sid+` AND id > $2`,
		domain.EmailValidationLaneMicrosoftMail, since).Scan(&made); err != nil {
		return result, err
	}
	hours := rests.NextRestHours(lastRest, made)
	result.Stopped, result.RestUntil, result.RestHours = true, at.Add(time.Duration(hours)*time.Hour), hours
	if result.RejectedBefore, err = countRejectedQuery(ctx, db, sid, at); err != nil {
		return result, err
	}
	result.RefusalPeople, err = r.countRefusalPeople(ctx, db)
	return result, err
}

// countRefusalPeople is how many different people the refusals in a row (the "invalid" answers of the bound server that wait for a good one)
// came from: a stop's log line and the status say it, so that a spell that kept asking the same few is not read as a wide one.
func (r *emailValidationRepository) countRefusalPeople(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}) (int, error) {
	var people int
	err := q.QueryRowContext(ctx, `SELECT COUNT(DISTINCT email) FROM email_validation_rows r
		WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code IN (`+mailWaitingMarkers+`) AND r.server = `+r.sid(), domain.EmailValidationLaneMicrosoftMail).Scan(&people)
	return people, err
}

// countRejectedQuery is countRejectedBefore over a single connection (the read before a decision).
func countRejectedQuery(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, sid string, at time.Time) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM email_validation_rows r WHERE r.provider_group = $1 AND r.stage = $2 AND r.state = $3 AND r.reason_code = $4
		  AND r.lane = $5 AND r.checked_at >= $6 AND r.checked_at <= $7 AND r.server = `+sid,
		domain.EmailValidationGroupMicrosoft, domain.EmailValidationStageProbe, domain.EmailValidationRowRejected, domain.EmailValidationReasonInvalid,
		domain.EmailValidationLaneMicrosoftMail, at.UTC().Add(-domain.EmailValidationMailRejectedLookBack), at.UTC()).Scan(&n)
	return n, err
}

// noteMailInvalidWithRow writes the refusal a decision noted, on the open claiming transaction that
// wrote the row (applyEmailValidationDecisions): the streak — and the stop, when this is the refusal
// that reaches the limit — can not run ahead of the row it belongs to. A worker killed between the
// checker's answer and this commit loses the count with the row, never keeps it without the row.
func noteMailInvalidWithRow(ctx context.Context, tx *sql.Tx, sid string, peers bool, limit int, rests domain.EmailValidationLaneRests, at time.Time) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	var streak, lastRest int
	var already bool
	var since int64
	if err := tx.QueryRowContext(ctx, `SELECT mail_invalid_streak, mail_stopped, mail_since_check_id, mail_rest_hours FROM email_validation_state WHERE id = `+sid+` FOR UPDATE`).
		Scan(&streak, &already, &since, &lastRest); err != nil {
		return err
	}
	if already {
		// An answer that comes in while the lane rests (a check that began before the stop) is from before it too.
		_, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET mail_invalid_streak = 0 WHERE id = `+sid)
		return err
	}
	streak++
	if streak < limit {
		_, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET mail_invalid_streak = $1 WHERE id = `+sid, streak)
		return err
	}
	// The sixth: none of them is ever confirmed. Their rows wait for the end of the rest (see stopLane).
	_, err := stopLane(ctx, tx, sid, peers, domain.EmailValidationLaneMicrosoftMail, at, "", 0, 0, lastRest, since, domain.EmailValidationMailStopRefusalsText(limit), rests, time.Time{})
	return err
}

// ConfirmMailInvalid: see the interface.
func (r *emailValidationRepository) ConfirmMailInvalid(ctx context.Context, workspaceID string, askedAt time.Time) (int, error) {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return 0, err
	}
	// A good answer of a check that was asked at the address the server had before another process saw the new one confirms nobody.
	if stale, err := r.staleAddress(ctx, tx); err != nil {
		return 0, err
	} else if stale {
		return 0, tx.Commit()
	}
	// A good answer that comes in while the lane rests is from before the stop and confirms nobody.
	// Nor does one while the first refusal of the mailbox that proves the lane waits for the next one's answer: that refusal may be the first
	// sign of a spell, and a good answer in between is how a spell confirms people (ReleaseMailInvalidAfterProof).
	var resting, pending bool
	if err := tx.QueryRowContext(ctx, `UPDATE email_validation_state SET mail_invalid_streak = 0 WHERE id = `+sid+` RETURNING mail_stopped, mail_proof_pending`).Scan(&resting, &pending); err != nil {
		return 0, err
	}
	if resting || pending {
		return 0, tx.Commit()
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE email_validation_rows SET reason_code = CASE reason_code WHEN $2 THEN $3 ELSE $4 END, retry_at = NULL WHERE id IN (
			SELECT r.id FROM email_validation_rows r WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code IN (`+mailWaitingMarkers+`) AND r.retry_at > $6 AND r.retry_at <= $5 AND r.server = `+sid+`
			ORDER BY r.id FOR UPDATE SKIP LOCKED)`,
		domain.EmailValidationLaneMicrosoftMail, domain.EmailValidationReasonMSInvalidWaiting, domain.EmailValidationReasonMSInvalidConfirmed,
		domain.EmailValidationReasonMSInvalidConfirmedAgain, askedAt.UTC().Add(domain.EmailValidationMailInvalidWait), askedAt.UTC())
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return int(n), tx.Commit()
}

// NewestMailInvalidAt: see the interface.
func (r *emailValidationRepository) NewestMailInvalidAt(ctx context.Context, workspaceID string) (*time.Time, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	var until sql.NullTime
	if err := db.QueryRowContext(ctx, `
		SELECT MAX(r.retry_at) FROM email_validation_rows r WHERE r.lane = $1 AND r.state = 'waiting' AND r.reason_code IN (`+mailWaitingMarkers+`) AND r.server = `+r.sid(),
		domain.EmailValidationLaneMicrosoftMail).Scan(&until); err != nil {
		return nil, err
	}
	if !until.Valid {
		return nil, nil
	}
	at := until.Time.Add(-domain.EmailValidationMailInvalidWait)
	return &at, nil
}

// HasMailInvalidWaiting: see the interface.
func (r *emailValidationRepository) HasMailInvalidWaiting(ctx context.Context, workspaceID string) (bool, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	var has bool
	err = db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM email_validation_jobs j WHERE j.state = 'running' AND j.n_waiting > 0
			AND EXISTS (SELECT 1 FROM email_validation_rows r WHERE r.job_id = j.id AND r.lane = $1 AND r.state = 'waiting' AND r.reason_code IN (`+mailWaitingMarkers+`) AND r.server = `+r.sid()+`))`,
		domain.EmailValidationLaneMicrosoftMail).Scan(&has)
	if err != nil {
		return false, fmt.Errorf("failed to look for the answers that wait for a good one: %w", err)
	}
	return has, nil
}

// NewestMailSafe: see the interface.
func (r *emailValidationRepository) NewestMailSafe(ctx context.Context, workspaceID, skip string) (string, bool, error) {
	return r.newestMailSafe(ctx, workspaceID, "", skip)
}

// NewestHotmailSafe: see the interface.
func (r *emailValidationRepository) NewestHotmailSafe(ctx context.Context, workspaceID, skip string) (string, bool, error) {
	return r.newestMailSafe(ctx, workspaceID, ` AND lower(split_part(r.email, '@', 2)) = '`+domain.EmailValidationHotmailDomain+`'`, skip)
}

func (r *emailValidationRepository) newestMailSafe(ctx context.Context, workspaceID, only, skip string) (string, bool, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return "", false, err
	}
	var email string
	err = db.QueryRowContext(ctx, `
		SELECT r.email FROM email_validation_rows r WHERE r.lane = $1 AND r.state IN ('approved', 'passed') AND r.result = 'safe' AND r.checked_at IS NOT NULL`+only+`
			AND EXISTS (SELECT 1 FROM contacts c WHERE c.email = r.email)
			AND NOT EXISTS (SELECT 1 FROM email_suppressions s WHERE s.email = lower(r.email))
			AND lower(r.email) <> lower($2)
		ORDER BY r.checked_at DESC, r.id DESC LIMIT 1`, domain.EmailValidationLaneMicrosoftMail, skip).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("failed to look for a mailbox that passed: %w", err)
	}
	return email, true, nil
}

// NoteMailProofRefused: see the interface. In one transaction: the gate's row first (the first refusal is pending from then on), then the notes
// younger than ask_again_hours are taken back and the second confirmations not decided yet are second checks again (takeBackYoungNotes), for the first refused proof may be the first sign of a spell of refusals
// and the lane may never hear of a second one (it may stop for silence, be paused or be started by hand, which forget the pending refusal).
func (r *emailValidationRepository) NoteMailProofRefused(ctx context.Context, workspaceID, email string, at time.Time) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	// B2: a proof that was refused at the old address of the server (another process has seen the new one and forgotten what the old taught) takes
	// back nothing at the new one, and is no first refusal.
	if stale, err := r.staleAddress(ctx, tx); err != nil {
		return err
	} else if stale {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO email_validation_state (id, mail_proof_refused, mail_proof_refused_at, mail_proof_pending) VALUES (`+sid+`, $1, $2, TRUE)
		ON CONFLICT (id) DO UPDATE SET mail_proof_refused = EXCLUDED.mail_proof_refused, mail_proof_refused_at = EXCLUDED.mail_proof_refused_at, mail_proof_pending = TRUE`,
		email, at.UTC()); err != nil {
		return err
	}
	if _, err := takeBackYoungNotes(ctx, tx, sid, at, at.UTC().Add(domain.EmailValidationLaneRetryAfterRest)); err != nil {
		return err
	}
	return tx.Commit()
}

// ReleaseMailInvalidAfterProof: see the interface. The gate's row is locked first, then the rows (held ones skipped, never waited for): the same
// order as every other statement of the lanes. The spell is proven here, so the people housekeeping rejected in the hours before are counted and
// kept on the gate's row (mail_rejected_before), and returned for the log line. The notes were taken back and the second confirmations made second checks
// again when the first refusal was pending (NoteMailProofRefused), so that is not done a second time then; with none pending (a stale answer after a
// pause) it is done here.
func (r *emailValidationRepository) ReleaseMailInvalidAfterProof(ctx context.Context, workspaceID string, at time.Time) (released, rejectedBefore int, err error) {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, 0, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return 0, 0, err
	}
	if stale, err := r.staleAddress(ctx, tx); err != nil {
		return 0, 0, err
	} else if stale {
		return 0, 0, tx.Commit() // the proof was asked at the old address of the server: it proves nothing about the new one
	}
	var resting, pending bool
	if err := tx.QueryRowContext(ctx, `SELECT mail_stopped, mail_proof_pending FROM email_validation_state WHERE id = `+sid+` FOR UPDATE`).Scan(&resting, &pending); err != nil {
		return 0, 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET mail_invalid_streak = 0, mail_proof_pending = FALSE WHERE id = `+sid+``); err != nil {
		return 0, 0, err
	}
	if resting {
		// A good answer that comes in while the lane rests is from before the stop: the stop released them already.
		return 0, 0, tx.Commit()
	}
	secondCheckAt := at.UTC().Add(domain.EmailValidationLaneRetryAfterRest)
	if !pending {
		// With the first refusal pending the notes were taken back when it was refused (NoteMailProofRefused), and nobody has been confirmed
		// since: doing it again would take back the notes that moment made of the second confirmations.
		if _, err := takeBackYoungNotes(ctx, tx, sid, at, secondCheckAt); err != nil {
			return 0, 0, err
		}
	}
	if rejectedBefore, err = countRejectedBefore(ctx, tx, sid, at); err != nil {
		return 0, 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET mail_rejected_before = $1 WHERE id = `+sid+``, rejectedBefore); err != nil {
		return 0, 0, err
	}
	released, err = releaseMailInvalidWaiting(ctx, tx, sid, nil, secondCheckAt)
	if err != nil {
		return 0, 0, err
	}
	return released, rejectedBefore, tx.Commit()
}

// SetMailConfirmAsked: see the interface.
func (r *emailValidationRepository) SetMailConfirmAsked(ctx context.Context, workspaceID string, at time.Time) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO email_validation_state (id, mail_confirm_asked_at) VALUES (`+sid+`, $1)
		ON CONFLICT (id) DO UPDATE SET mail_confirm_asked_at = EXCLUDED.mail_confirm_asked_at, mail_proof_catchall = 0, mail_proof_catchall_at = NULL`, at.UTC())
	return err
}

// NoteMailProofCatchAll: see the interface.
func (r *emailValidationRepository) NoteMailProofCatchAll(ctx context.Context, workspaceID string, at time.Time) (int, error) {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	var n int
	err = db.QueryRowContext(ctx, `
		INSERT INTO email_validation_state (id, mail_proof_catchall, mail_proof_catchall_at) VALUES (`+sid+`, 1, $1)
		ON CONFLICT (id) DO UPDATE SET
			mail_proof_catchall = CASE WHEN email_validation_state.mail_proof_catchall_at IS NULL OR $1::timestamptz - email_validation_state.mail_proof_catchall_at > $2::interval
				THEN 1 ELSE email_validation_state.mail_proof_catchall + 1 END,
			mail_proof_catchall_at = EXCLUDED.mail_proof_catchall_at
		RETURNING mail_proof_catchall`, at.UTC(), fmt.Sprintf("%d seconds", int(domain.EmailValidationMailProofCatchAllStale.Seconds()))).Scan(&n)
	return n, err
}

// RecordMailControl: see the interface.
func (r *emailValidationRepository) RecordMailControl(ctx context.Context, workspaceID, state string, at time.Time) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	if stale, err := r.staleAddress(ctx, tx); err != nil {
		return err
	} else if stale {
		return tx.Commit() // the control was asked at the old address of the server: it says nothing about the new one
	}
	// Fresh for the next 50 checks of the lane: counted from the last one made now. A distrust has no freshness.
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_validation_state SET mail_control_at = $1, mail_control_since = CASE WHEN mail_control_state = $2 THEN COALESCE(mail_control_since, $1) ELSE $1 END,
			mail_control_state = $2, mail_control_wanted = FALSE,
			mail_control_check_id = CASE WHEN $2 = $3 THEN COALESCE((SELECT MAX(id) FROM email_validation_lane_checks WHERE lane = $4 AND server = `+sid+`), 0) ELSE NULL END
		WHERE id = `+sid+``, at.UTC(), state, domain.EmailValidationControlGood, domain.EmailValidationLaneMicrosoftMail); err != nil {
		return err
	}
	// A good control ends what a bad one after a rest began: the lane rests first again when it goes bad, nothing is read for what it is worth.
	if state == domain.EmailValidationControlGood {
		if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET mail_control_rested = FALSE, mail_control_failed = 0, mail_control_unreliable_at = NULL, mail_control_unreliable_check_id = NULL WHERE id = `+sid+``); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetMailControlWanted: see the interface.
func (r *emailValidationRepository) SetMailControlWanted(ctx context.Context, workspaceID string, wanted bool) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO email_validation_state (id, mail_control_wanted) VALUES (`+sid+`, $1)
		ON CONFLICT (id) DO UPDATE SET mail_control_wanted = EXCLUDED.mail_control_wanted`, wanted)
	return err
}

// RecordHotmailControlGood: see the interface.
func (r *emailValidationRepository) RecordHotmailControlGood(ctx context.Context, workspaceID string, at time.Time) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	if stale, err := r.staleAddress(ctx, tx); err != nil {
		return err
	} else if stale {
		return tx.Commit()
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_validation_state SET mail_hotmail_control_at = $1, mail_hotmail_control_state = $2, mail_hotmail_control_wanted = FALSE,
			mail_hotmail_control_accepted = 0, mail_hotmail_control_failed = 0, mail_hotmail_control_rested = FALSE, mail_hotmail_control_unreliable_at = NULL, mail_hotmail_control_unreliable_check_id = NULL,
			mail_hotmail_control_check_id = COALESCE((SELECT MAX(id) FROM email_validation_lane_checks WHERE lane = $3 AND server = `+sid+`), 0)
		WHERE id = `+sid+``, at.UTC(), domain.EmailValidationControlGood, domain.EmailValidationLaneMicrosoftMail); err != nil {
		return err
	}
	return tx.Commit()
}

// NoteHotmailControlAccepted: see the interface. The gate's row is locked first, as for every statement of the lanes.
func (r *emailValidationRepository) NoteHotmailControlAccepted(ctx context.Context, workspaceID string, at time.Time, limit int, rests domain.EmailValidationLaneRests) (domain.EmailValidationHotmailAccepted, error) {
	sid := r.sid()
	var result domain.EmailValidationHotmailAccepted
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return result, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return result, err
	}
	var accepted, lastRest int
	var already, rested bool
	var since int64
	var unreliableAt sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT mail_hotmail_control_accepted, mail_stopped, mail_since_check_id, mail_rest_hours, mail_hotmail_control_rested, mail_hotmail_control_unreliable_at FROM email_validation_state WHERE id = `+sid+` FOR UPDATE`).
		Scan(&accepted, &already, &since, &lastRest, &rested, &unreliableAt); err != nil {
		return result, err
	}
	if already {
		// An answer that comes in while the lane rests (a check that began before the stop) says nothing now.
		result.Released = true
		return result, tx.Commit()
	}
	accepted++
	result.Accepted = accepted
	if accepted < limit {
		// Not good, and owed again: asked again at the next slot.
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_validation_state SET mail_hotmail_control_accepted = $1, mail_hotmail_control_state = '', mail_hotmail_control_at = $2,
				mail_hotmail_control_check_id = NULL, mail_hotmail_control_wanted = TRUE WHERE id = `+sid+``, accepted, at.UTC()); err != nil {
			return result, err
		}
		return result, tx.Commit()
	}
	if rested {
		// The lane rested for this control already and it was not good since: Microsoft accepts every address there, and resting again
		// would never end an import (the same person first again, the control asked again, the lane stopped again). The "safe" answers
		// are read as at any server that accepts every address, for as long as a good control would be fresh; nothing is owed.
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_validation_state SET mail_hotmail_control_accepted = 0, mail_hotmail_control_state = '', mail_hotmail_control_at = $1, mail_hotmail_control_wanted = FALSE,
				mail_hotmail_control_check_id = NULL, mail_hotmail_control_unreliable_at = $1,
				mail_hotmail_control_unreliable_check_id = COALESCE((SELECT MAX(id) FROM email_validation_lane_checks WHERE lane = $2 AND server = `+sid+`), 0)
			WHERE id = `+sid+``, at.UTC(), domain.EmailValidationLaneMicrosoftMail); err != nil {
			return result, err
		}
		result.AcceptsAll, result.Began = true, true
		return result, tx.Commit()
	}
	stop, err := stopLane(ctx, tx, sid, r.peers, domain.EmailValidationLaneMicrosoftMail, at, "", 0, 0, lastRest, since, domain.EmailValidationMailStopHotmailAccepts, rests, time.Time{})
	if err != nil {
		return result, err
	}
	// Nobody was decided on it, and nothing is owed: what the people at hotmail.com need is a good control after the rest. If it is
	// not good then either, the lane does not rest again (see above).
	if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET mail_hotmail_control_state = '', mail_hotmail_control_wanted = FALSE, mail_hotmail_control_rested = TRUE WHERE id = `+sid+``); err != nil {
		return result, err
	}
	result.Stopped, result.RestUntil, result.RestHours = true, stop.until, stop.hours
	return result, tx.Commit()
}

// controlColumns are the columns of one made-up control in the gate's row, so that the silent answers of the two controls are counted by one code:
// the one at outlook.com (mail_control_) and the one at hotmail.com (mail_hotmail_control_). The prefix is one of the two, never a value of a request.
type controlColumns struct {
	prefix string
	// beganEvery: every time the reading begins is "Began", not only the first time since the control was last good.
	beganEvery bool
	// alsoWhenBegun is what else the begin of the reading writes.
	alsoWhenBegun string
}

var (
	outlookControlColumns = controlColumns{prefix: "mail_control_"}
	hotmailControlColumns = controlColumns{prefix: "mail_hotmail_control_", beganEvery: true,
		alsoWhenBegun: `, mail_hotmail_control_accepted = 0, mail_hotmail_control_state = ''`}
)

// noteControlFailed counts one silent or unknown answer of a made-up control while the lane rested for it already and it was not good since.
// The gate's row is locked first, as for every statement of the lanes.
func (r *emailValidationRepository) noteControlFailed(ctx context.Context, workspaceID string, at time.Time, limit int, c controlColumns) (domain.EmailValidationControlFailed, error) {
	sid := r.sid()
	var result domain.EmailValidationControlFailed
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return result, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return result, err
	}
	var failed int
	var rested, already bool
	var unreliableAt sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT `+c.prefix+`failed, `+c.prefix+`rested, mail_stopped, `+c.prefix+`unreliable_at FROM email_validation_state WHERE id = `+sid+` FOR UPDATE`).
		Scan(&failed, &rested, &already, &unreliableAt); err != nil {
		return result, err
	}
	if !rested {
		return result, tx.Commit()
	}
	result.Counted = true
	if already {
		// An answer that comes in while the lane rests (a check that began before the stop) says nothing now.
		return result, tx.Commit()
	}
	failed++
	result.Failed = failed
	if failed < limit {
		if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET `+c.prefix+`failed = $1 WHERE id = `+sid+``, failed); err != nil {
			return result, err
		}
		return result, tx.Commit()
	}
	// As many as made the lane stop before, again after a rest: the answers that need the control are read for what they are worth for as long
	// as a good control would be fresh, and the control is not owed until it has run out.
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_validation_state SET `+c.prefix+`failed = 0, `+c.prefix+`wanted = FALSE, `+c.prefix+`unreliable_at = $1,
			`+c.prefix+`unreliable_check_id = COALESCE((SELECT MAX(id) FROM email_validation_lane_checks WHERE lane = $2 AND server = `+sid+`), 0)`+c.alsoWhenBegun+`
		WHERE id = `+sid+``, at.UTC(), domain.EmailValidationLaneMicrosoftMail); err != nil {
		return result, err
	}
	result.Failed, result.Began = 0, c.beganEvery || !unreliableAt.Valid
	return result, tx.Commit()
}

// setControlRested records that the lane rested because of a made-up control: its next failure does not stop the lane again.
func (r *emailValidationRepository) setControlRested(ctx context.Context, workspaceID string, c controlColumns) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO email_validation_state (id, `+c.prefix+`rested) VALUES (`+sid+`, TRUE)
		ON CONFLICT (id) DO UPDATE SET `+c.prefix+`rested = TRUE`)
	return err
}

// NoteMailControlFailed: see the interface.
func (r *emailValidationRepository) NoteMailControlFailed(ctx context.Context, workspaceID string, at time.Time, limit int) (domain.EmailValidationControlFailed, error) {
	return r.noteControlFailed(ctx, workspaceID, at, limit, outlookControlColumns)
}

// SetMailControlRested: see the interface.
func (r *emailValidationRepository) SetMailControlRested(ctx context.Context, workspaceID string) error {
	return r.setControlRested(ctx, workspaceID, outlookControlColumns)
}

// NoteHotmailControlFailed: see the interface.
func (r *emailValidationRepository) NoteHotmailControlFailed(ctx context.Context, workspaceID string, at time.Time, limit int) (domain.EmailValidationControlFailed, error) {
	return r.noteControlFailed(ctx, workspaceID, at, limit, hotmailControlColumns)
}

// SetHotmailControlRested: see the interface.
func (r *emailValidationRepository) SetHotmailControlRested(ctx context.Context, workspaceID string) error {
	return r.setControlRested(ctx, workspaceID, hotmailControlColumns)
}

// nextMidnightUTC is the next 00:00 UTC after t, when the day's count of the accepts-all reading starts anew.
func nextMidnightUTC(t time.Time) time.Time {
	utc := t.UTC()
	return time.Date(utc.Year(), utc.Month(), utc.Day()+1, 0, 0, 0, 0, time.UTC)
}

// PassAcceptsAll: see the interface. The gate's row is locked first, as for every statement of the lanes.
func (r *emailValidationRepository) PassAcceptsAll(ctx context.Context, workspaceID string, at time.Time, day string, limit int, rests domain.EmailValidationLaneRests) (domain.EmailValidationAcceptsAllPass, error) {
	sid := r.sid()
	var result domain.EmailValidationAcceptsAllPass
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return result, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return result, err
	}
	// R8: at most EmailValidationAcceptsAllPerDay people a day over ALL servers together: the state rows are locked in the order of their id and
	// the counts of the day added, so two servers at the same moment never pass one too many. Each row keeps its own count.
	if _, err := tx.ExecContext(ctx, `SELECT id FROM email_validation_state ORDER BY id FOR UPDATE`); err != nil {
		return result, err
	}
	var own, lastRest int
	var already bool
	var since int64
	var storedDay sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT mail_accepts_all_passed, to_char(mail_accepts_all_day, 'YYYY-MM-DD'), mail_stopped, mail_since_check_id, mail_rest_hours FROM email_validation_state WHERE id = `+sid).
		Scan(&own, &storedDay, &already, &since, &lastRest); err != nil {
		return result, err
	}
	if storedDay.String != day {
		own = 0
	}
	var passed int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(mail_accepts_all_passed), 0) FROM email_validation_state WHERE mail_accepts_all_day = $1::date`, day).Scan(&passed); err != nil {
		return result, err
	}
	if already {
		// An answer that comes in while the lane rests (a check that began before the stop) is decided by nobody now.
		result.Released, result.Passed = true, passed
		return result, tx.Commit()
	}
	if passed >= limit {
		// The day's limit: this person is not passed, keeps her try and her place, and the lane rests as the first time, with the hours it
		// would rest anyway, but not before the next 00:00 UTC, when the count starts anew: the lane does not stop a second time for the same day's limit.
		stop, err := stopLane(ctx, tx, sid, r.peers, domain.EmailValidationLaneMicrosoftMail, at, "", 0, 0, lastRest, since, domain.EmailValidationMailStopHotmailAccepts, rests, nextMidnightUTC(at))
		if err != nil {
			return result, err
		}
		result.Stopped, result.Passed, result.RestUntil, result.RestHours = true, passed, stop.until, stop.hours
		return result, tx.Commit()
	}
	passed++
	own++
	if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET mail_accepts_all_day = $1::date, mail_accepts_all_passed = $2 WHERE id = `+sid, day, own); err != nil {
		return result, err
	}
	result.Allowed, result.Passed = true, passed
	return result, tx.Commit()
}

// SetHotmailControlWanted: see the interface.
func (r *emailValidationRepository) SetHotmailControlWanted(ctx context.Context, workspaceID string, wanted bool) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO email_validation_state (id, mail_hotmail_control_wanted) VALUES (`+sid+`, $1)
		ON CONFLICT (id) DO UPDATE SET mail_hotmail_control_wanted = EXCLUDED.mail_hotmail_control_wanted`, wanted)
	return err
}

// InvalidateMailControl: see the interface. A pause of Microsoft is like a stop for the "invalid" answers that wait: the
// gate's row is locked first, then the rows, and they are ordinary waiting rows again.
func (r *emailValidationRepository) InvalidateMailControl(ctx context.Context, workspaceID string, at time.Time) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO email_validation_state (id) VALUES (`+sid+`) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE email_validation_state SET mail_control_check_id = NULL, mail_invalid_streak = 0, mail_hotmail_control_check_id = NULL, mail_hotmail_control_accepted = 0, mail_proof_pending = FALSE`+mailUnreliableRunOut+mailRestedForgotten+` WHERE id = `+sid+``); err != nil {
		return err
	}
	if _, err := releaseMailInvalidWaiting(ctx, tx, sid, nil, at); err != nil {
		return err
	}
	return tx.Commit()
}

// RecordLaneSecondTry: see the interface.
func (r *emailValidationRepository) RecordLaneSecondTry(ctx context.Context, workspaceID, lane string, answered bool) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	prefix := lanePrefix(lane)
	_, err = db.ExecContext(ctx, `
		INSERT INTO email_validation_state (id, `+prefix+`second_asked, `+prefix+`second_answered) VALUES (`+sid+`, 1, $1)
		ON CONFLICT (id) DO UPDATE SET `+prefix+`second_asked = email_validation_state.`+prefix+`second_asked + 1,
			`+prefix+`second_answered = email_validation_state.`+prefix+`second_answered + EXCLUDED.`+prefix+`second_answered`, map[bool]int{true: 1}[answered])
	return err
}

// ResumeLane: see the interface. The UPDATE of the gate's row decides: it takes the row's lock, so the
// second worker waits for the first to commit and then finds the lane running. The second checks are
// moved in the same transaction, behind rows another worker holds (they are skipped, never waited for).
func (r *emailValidationRepository) ResumeLane(ctx context.Context, workspaceID, lane string, at time.Time, rests domain.EmailValidationLaneRests) (bool, error) {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	prefix := lanePrefix(lane)
	res, err := tx.ExecContext(ctx, `
		UPDATE email_validation_state SET `+prefix+`stopped = FALSE, `+prefix+`restarted_at = $1, `+prefix+`restarted_by = $2,
			`+prefix+`restart_reason = NULL, `+prefix+`rest_until = NULL, `+prefix+`rest_hours = CASE WHEN `+prefix+`rest_hours <= 0 THEN $3 ELSE `+prefix+`rest_hours END,
			`+prefix+`a_silent = 0, `+prefix+`a_of = 0, `+prefix+`b_silent = 0, `+prefix+`b_of = 0,
			`+prefix+`since_check_id = COALESCE((SELECT MAX(id) FROM email_validation_lane_checks WHERE lane = $4 AND server = `+sid+`), 0)`+mailFreshnessReset(lane)+mailRefusalPeopleReset(lane)+`
		WHERE id = `+sid+` AND `+prefix+`stopped AND `+restUntilSQL(prefix)+` <= $1`,
		at.UTC(), domain.EmailValidationLaneRestartedBySelf, rests.Normal().FirstHours, lane)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	if lane == domain.EmailValidationLaneMicrosoftMail {
		if _, err := releaseMailInvalidWaiting(ctx, tx, sid, &at, at); err != nil {
			return false, err
		}
	}
	// Whoever left the second checks where they are (the version before, a server that was down, a
	// pause that outlasted the rest), none of them comes before the first checks of people never asked. With another server able to ask (R6) they
	// are not moved: this server does not ask them before RetryAfterRest after it went on (a condition in its own claim), and the others may.
	if !r.peers {
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_validation_rows SET retry_at = $2 WHERE id IN (
				SELECT r.id FROM email_validation_rows r WHERE r.state = 'retry' AND r.lane = $1 AND r.retry_at < $2
				ORDER BY r.id FOR UPDATE SKIP LOCKED)`,
			lane, at.UTC().Add(domain.EmailValidationLaneRetryAfterRest)); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// mailFreshnessReset is what a stop, a rest that is over and a start by hand do to the mail-server lane
// besides: the made-up controls (the special answer's, and the one of the "safe" answers at hotmail.com) must be asked again
// before their answers are read, the made-up addresses at hotmail.com that were not refused in a row start from none, and the "invalid"
// answers in a row start from none. The browser lane has neither.
func mailFreshnessReset(lane string) string {
	if lane != domain.EmailValidationLaneMicrosoftMail {
		return ""
	}
	return `, mail_control_check_id = NULL, mail_invalid_streak = 0, mail_hotmail_control_check_id = NULL, mail_hotmail_control_accepted = 0, mail_proof_pending = FALSE` +
		mailUnreliableRunOut
}

// mailRefusalPeopleReset clears how many people the refusals in a row came from when the mail lane goes on again: the
// number belongs to the stop, and the status shows it only while the lane rests.
func mailRefusalPeopleReset(lane string) string {
	if lane != domain.EmailValidationLaneMicrosoftMail {
		return ""
	}
	return `, mail_refusal_people = NULL`
}

// mailUnreliableRunOut is what a stop, a rest that is over and a start by hand also do: the made-up controls were good, bad or never
// asked, and "bad again after a rest" has to be seen again: the reading of the answers for what they are worth runs out (the control is
// asked again at the next answer that needs it) and the silent answers of the control at outlook.com start from none. That the lane
// rested for a control (mail_control_rested) is not forgotten by it: only a good control, a pause and a start by hand forget it
// (mailRestedForgotten).
const mailUnreliableRunOut = `, mail_hotmail_control_unreliable_check_id = NULL, mail_control_unreliable_check_id = NULL, mail_control_failed = 0, mail_hotmail_control_failed = 0`

// mailRestedForgotten is what a pause and a start by hand do besides (with mailUnreliableRunOut): what the lane learned of the two
// controls is forgotten, so the next failure is the first again, and the lane rests before anything is read for what it is worth.
const mailRestedForgotten = `, mail_hotmail_control_rested = FALSE, mail_hotmail_control_unreliable_at = NULL, mail_control_rested = FALSE, mail_control_unreliable_at = NULL`

// RestartLane starts a stopped lane again and keeps who, when and why on the stop's own record. The
// next rest is the first one again, and the second checks come between 2 and second_try_hours (12 by default) from now: the
// ones the long rest put later come earlier, the ones that were due before the first checks wait for them. A second check that has a note
// (ms_invalid_once) keeps its own time when that is later than the upper bound, for ask_again_hours may be longer than second_try_hours.
func (r *emailValidationRepository) RestartLane(ctx context.Context, workspaceID, lane, by, reason string, at time.Time, rests domain.EmailValidationLaneRests) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	prefix := lanePrefix(lane)
	var stopped bool
	err = tx.QueryRowContext(ctx, `SELECT `+prefix+`stopped FROM email_validation_state WHERE id = `+sid+` FOR UPDATE`).Scan(&stopped)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !stopped) {
		return domain.ErrEmailValidationLaneNotStopped
	}
	if err != nil {
		return err
	}
	forgotten := ""
	if lane == domain.EmailValidationLaneMicrosoftMail {
		forgotten = mailRestedForgotten
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE email_validation_state SET `+prefix+`stopped = FALSE, `+prefix+`restarted_at = $1, `+prefix+`restarted_by = $2, `+prefix+`restart_reason = $3,
			`+prefix+`rest_until = NULL, `+prefix+`rest_hours = 0,
			`+prefix+`a_silent = 0, `+prefix+`a_of = 0, `+prefix+`b_silent = 0, `+prefix+`b_of = 0,
			`+prefix+`since_check_id = COALESCE((SELECT MAX(id) FROM email_validation_lane_checks WHERE lane = $4 AND server = `+sid+`), 0)`+mailFreshnessReset(lane)+mailRefusalPeopleReset(lane)+forgotten+` WHERE id = `+sid+``,
		at.UTC(), by, reason, lane); err != nil {
		return err
	}
	if lane == domain.EmailValidationLaneMicrosoftMail {
		if _, err := releaseMailInvalidWaiting(ctx, tx, sid, nil, at); err != nil {
			return err
		}
	}
	// A second check that has a note (ms_invalid_once) has its own time, which ask_again_hours made (up to 48 hours, more than second_try_hours may
	// be): it is never moved earlier than that, so only the lower bound applies to it, which moves it later. With another server able to ask (R6)
	// nothing is moved: this server does not ask second checks before RetryAfterRest after it was started (a condition in its own claim), and
	// the others go on asking them; a note is never moved earlier by anybody (R5).
	if !r.peers {
		if _, err := tx.ExecContext(ctx, `
			UPDATE email_validation_rows SET retry_at = CASE WHEN reason_code = $4 THEN GREATEST(retry_at, $2) ELSE LEAST(GREATEST(retry_at, $2), $3) END WHERE id IN (
				SELECT r.id FROM email_validation_rows r WHERE r.state = 'retry' AND r.lane = $1
				  AND (r.retry_at < $2 OR (r.retry_at > $3 AND r.reason_code IS DISTINCT FROM $4))
				ORDER BY r.id FOR UPDATE SKIP LOCKED)`,
			lane, at.UTC().Add(domain.EmailValidationLaneRetryAfterRest), at.UTC().Add(rests.SecondTry()), domain.EmailValidationReasonMSInvalidOnce); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetCanaryWanted records that a control check is owed (or no longer).
func (r *emailValidationRepository) SetCanaryWanted(ctx context.Context, workspaceID string, wanted bool) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE email_validation_state SET canary_wanted = $1 WHERE id = `+sid+``, wanted)
	return err
}

// ProbeTimes answers whether a row of the job is due for a probe, and when the first of the rows
// that is not due yet becomes so: the two facts the job's waiting reason and next start need.
func (r *emailValidationRepository) ProbeTimes(ctx context.Context, workspaceID, jobID string, now time.Time) (bool, *time.Time, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return false, nil, err
	}
	var due bool
	var next sql.NullTime
	err = db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM email_validation_rows r WHERE r.job_id = $1
		               AND ((r.state = 'waiting' AND (r.retry_at IS NULL OR r.retry_at <= $2)) OR (r.state = 'retry' AND r.retry_at <= $2))),
		       (SELECT MIN(r.retry_at) FROM email_validation_rows r WHERE r.job_id = $1 AND r.state IN ('waiting', 'retry') AND r.retry_at > $2)`,
		jobID, now.UTC()).Scan(&due, &next)
	if err != nil {
		return false, nil, fmt.Errorf("failed to read the times of the job's rows: %w", err)
	}
	if next.Valid {
		t := next.Time
		return due, &t, nil
	}
	return due, nil, nil
}

// SetIPListed records that the probe's IP is listed (at), or clears it (nil). The column says SINCE WHEN the address has been listed, so a look
// that finds it listed again keeps the moment of the first look of this listing and sets it only while it is empty: the worker looks every few
// seconds, and a moment written by every look would stay seconds old for ever and "listed for more than an hour" would never be reached.
// Clearing (a look that finds the address clean) empties it; the next listing then begins its own hour.
func (r *emailValidationRepository) SetIPListed(ctx context.Context, workspaceID string, at *time.Time) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	if at == nil {
		_, err = db.ExecContext(ctx, `UPDATE email_validation_state SET ip_listed_at = NULL WHERE id = `+sid+``)
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE email_validation_state SET ip_listed_at = COALESCE(ip_listed_at, $1) WHERE id = `+sid+``, at.UTC())
	return err
}

// RecordCanary writes what the control inbox answered and when.
func (r *emailValidationRepository) RecordCanary(ctx context.Context, workspaceID string, at time.Time, ok bool) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	// One statement, so nothing comes in between the look at the address and the write: an answer of the control inbox that was asked at the old
	// address of the server says nothing about the new one.
	// B6: a safe control inbox ends the spell of failures (a server that answers its control is not one that has only failures), as a person's answer does.
	_, err = db.ExecContext(ctx, `UPDATE email_validation_state SET canary_at = $1, canary_ok = $2, canary_wanted = FALSE,
		failing_since = CASE WHEN $2::boolean THEN NULL ELSE failing_since END
		WHERE id = `+sid+` AND ($3::text = '' OR asked_host IS NULL OR asked_host = '' OR asked_host = $3::text)`, at, ok, r.askedHost)
	return err
}

// NoteNoAnswer records a probe attempt that ended without an answer and answers the streak.
func (r *emailValidationRepository) NoteNoAnswer(ctx context.Context, workspaceID string, at time.Time) (int, error) {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	var streak int
	err = db.QueryRowContext(ctx, `
		UPDATE email_validation_state SET no_answer_streak = no_answer_streak + 1 WHERE id = `+sid+` RETURNING no_answer_streak`).Scan(&streak)
	return streak, err
}

// NoteAnswered resets the streak without an answer.
func (r *emailValidationRepository) NoteAnswered(ctx context.Context, workspaceID string, at time.Time) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE email_validation_state SET no_answer_streak = 0 WHERE id = `+sid+``)
	return err
}

func (r *emailValidationRepository) GateState(ctx context.Context, workspaceID, day string) (domain.EmailValidationGate, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return domain.EmailValidationGate{}, err
	}
	g, err := readGate(ctx, db, false, r.sid())
	if errors.Is(err, sql.ErrNoRows) {
		return domain.EmailValidationGate{Day: day}, nil
	}
	if err != nil {
		return g, fmt.Errorf("failed to read the pace gate: %w", err)
	}
	if g.Day != day {
		g.ProbesToday = 0
		g.Day = day
	}
	return g, nil
}

func (r *emailValidationRepository) RecordProbeResult(ctx context.Context, workspaceID string, at time.Time, errText string) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	if errText == "" {
		// A success ends the failures: the hour of "only failures" begins again with the next failure.
		_, err = db.ExecContext(ctx, `UPDATE email_validation_state SET last_success_at = $1, failing_since = NULL WHERE id = `+sid+``, at)
	} else {
		// failing_since is when the failures BEGAN (the first one after the last success): a later failure keeps it, so a server that fails every
		// few seconds is found failing for an hour, whatever process looks, and a restart does not begin the hour again.
		_, err = db.ExecContext(ctx, `UPDATE email_validation_state SET last_error = $2, last_error_at = $1, failing_since = COALESCE(failing_since, $1) WHERE id = `+sid+``, at, errText)
	}
	return err
}

func (r *emailValidationRepository) RecordTest(ctx context.Context, workspaceID string, test domain.EmailValidationLastTest) error {
	sid := r.sid()
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO email_validation_state (id, last_test_at, last_test_ok, last_test_status, last_test_error) VALUES (`+sid+`, $1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET last_test_at = EXCLUDED.last_test_at, last_test_ok = EXCLUDED.last_test_ok,
			last_success_at = CASE WHEN EXCLUDED.last_test_ok THEN GREATEST(COALESCE(email_validation_state.last_success_at, EXCLUDED.last_test_at), EXCLUDED.last_test_at) ELSE email_validation_state.last_success_at END,
			failing_since = CASE WHEN EXCLUDED.last_test_ok THEN NULL ELSE email_validation_state.failing_since END,
			last_test_status = EXCLUDED.last_test_status, last_test_error = EXCLUDED.last_test_error,
			blocked_reason = CASE WHEN EXCLUDED.last_test_ok THEN NULL ELSE email_validation_state.blocked_reason END,
			blocked_at = CASE WHEN EXCLUDED.last_test_ok THEN NULL ELSE email_validation_state.blocked_at END`,
		test.At, test.OK, nullable(test.Status), nullable(test.Error))
	return err
}

// ---- upkeep --------------------------------------------------------------------------------------

func (r *emailValidationRepository) FinishDoneJobs(ctx context.Context, workspaceID string, at time.Time) (int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	const done = `state = 'running' AND n_staged + n_waiting + n_retry + n_approved = 0 AND total > 0`
	if err := storeFinishedLists(ctx, db, done); err != nil {
		return 0, err
	}
	res, err := db.ExecContext(ctx, `
		UPDATE email_validation_jobs SET state = 'finished', finished_at = $1, updated_at = NOW()
		WHERE `+done, at)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// storeFinishedLists stores, before a "check a list" job is finished, the results its contacts don't have: the ones that
// somebody else was writing when their answer came (see storeCheckedList). One job after the other, the oldest first, and
// each part a statement of its own, so no contact is held longer than its part takes.
func storeFinishedLists(ctx context.Context, db *sql.DB, done string) error {
	jobs, err := queryStrings(ctx, db, `SELECT id FROM email_validation_jobs WHERE `+done+` AND kind = $1 ORDER BY created_at, id`, domain.EmailValidationJobCheck)
	if err != nil {
		return fmt.Errorf("failed to read the finished lists: %w", err)
	}
	for _, id := range jobs {
		checks, err := missingListResults(ctx, db, id)
		if err != nil {
			return err
		}
		if err := storeCheckedList(ctx, db, checks); err != nil {
			return err
		}
	}
	return nil
}

func queryStrings(ctx context.Context, db *sql.DB, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

// missingListResults are the results of a checked list that are newer than what their contact says.
func missingListResults(ctx context.Context, db *sql.DB, jobID string) ([]domain.EmailCheckWrite, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT r.email, r.stage, r.state, COALESCE(r.result, ''), COALESCE(r.reason_code, ''), r.checked_at
		FROM email_validation_rows r JOIN contacts c ON c.email = r.email
		WHERE r.job_id = $1 AND r.stage = 'probe' AND r.state IN ('passed', 'rejected') AND r.checked_at IS NOT NULL
		  AND (c.email_check_at IS NULL OR c.email_check_at < r.checked_at)`, jobID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the results of a checked list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var checks []domain.EmailCheckWrite
	for rows.Next() {
		var email, stage, state, result, reason string
		var at time.Time
		if err := rows.Scan(&email, &stage, &state, &result, &reason, &at); err != nil {
			return nil, err
		}
		if check, ok := checkedListResult(email, stage, state, result, reason, at); ok {
			checks = append(checks, check)
		}
	}
	return checks, rows.Err()
}

func (r *emailValidationRepository) RecountJob(ctx context.Context, workspaceID, jobID string) (*domain.EmailValidationJob, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	job, err := r.GetJob(ctx, workspaceID, jobID)
	if err != nil {
		return nil, err
	}
	err = db.QueryRowContext(ctx, `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE state = 'staged'), COUNT(*) FILTER (WHERE state = 'waiting'), COUNT(*) FILTER (WHERE state = 'retry'),
		       COUNT(*) FILTER (WHERE state = 'approved'),
		       COUNT(*) FILTER (WHERE state IN ('approved', 'passed') AND result = 'safe'),
		       COUNT(*) FILTER (WHERE state IN ('approved', 'passed') AND result = 'risky'),
		       COUNT(*) FILTER (WHERE state IN ('approved', 'passed') AND result = 'delivered'),
		       COUNT(*) FILTER (WHERE state IN ('approved', 'passed') AND result = 'not_checked'),
		       COUNT(*) FILTER (WHERE state = 'rejected'), COUNT(*) FILTER (WHERE state = 'cancelled'),
		       COUNT(*) FILTER (WHERE state = 'skipped' AND COALESCE(reason_code, '') <> 'suppressed'),
		       COUNT(*) FILTER (WHERE state = 'skipped' AND reason_code = 'suppressed')
		FROM email_validation_rows WHERE job_id = $1`, jobID).
		Scan(&job.Total, &job.Staged, &job.Waiting, &job.Retry, &job.Approved, &job.PassedSafe, &job.PassedRisky, &job.Skipped, &job.NotChecked, &job.Rejected, &job.Cancelled, &job.AlreadyInCRM, &job.Suppressed)
	if err != nil {
		return nil, fmt.Errorf("failed to recount the job: %w", err)
	}
	groups, err := db.QueryContext(ctx, `SELECT COALESCE(provider_group, 'other'), COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state IN ('staged', 'waiting', 'retry') GROUP BY 1`, jobID)
	if err != nil {
		return nil, err
	}
	job.PendingGroups = map[string]int{}
	for groups.Next() {
		var group string
		var n int
		if err := groups.Scan(&group, &n); err != nil {
			_ = groups.Close()
			return nil, err
		}
		job.PendingGroups[group] = n
	}
	if err := groups.Err(); err != nil {
		_ = groups.Close()
		return nil, err
	}
	_ = groups.Close()
	rows, err := db.QueryContext(ctx, `SELECT COALESCE(reason_code, ''), COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state = 'rejected' GROUP BY 1`, jobID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	job.RejectReasons = map[string]int{}
	for rows.Next() {
		var code string
		var n int
		if err := rows.Scan(&code, &n); err != nil {
			return nil, err
		}
		job.RejectReasons[code] = n
	}
	return job, rows.Err()
}

func (r *emailValidationRepository) Purge(ctx context.Context, workspaceID string, jobsBefore time.Time, rollupBefore string) (int, error) {
	db, err := r.db(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM email_validation_jobs WHERE state IN ('finished', 'cancelled') AND finished_at < $1`, jobsBefore)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if rollupBefore != "" {
		if _, err := db.ExecContext(ctx, `DELETE FROM email_validation_daily WHERE day < $1::date`, rollupBefore); err != nil {
			return int(n), err
		}
	}
	return int(n), nil
}
