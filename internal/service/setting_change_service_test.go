package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/logger"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// fakeSettingChangeRepository is the record of changes as the service and the keeper see it.
type fakeSettingChangeRepository struct {
	mu          sync.Mutex
	allowed     []string
	request     domain.ListSettingChangesRequest
	page        *domain.SettingChangePage
	listErr     error
	failures    []domain.SettingChangeFailure
	failuresErr error
	cleaned     []int
	cleanErr    error
	rewrites    int
	rewriteErr  error
}

func (f *fakeSettingChangeRepository) List(_ context.Context, req domain.ListSettingChangesRequest, allowed []string) (*domain.SettingChangePage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.request, f.allowed = req, allowed
	return f.page, f.listErr
}
func (f *fakeSettingChangeRepository) Failures(context.Context) ([]domain.SettingChangeFailure, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failures, f.failuresErr
}
func (f *fakeSettingChangeRepository) Clean(_ context.Context, keepDays int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleaned = append(f.cleaned, keepDays)
	return 5, f.cleanErr
}
func (f *fakeSettingChangeRepository) RewriteSecretNames(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rewrites++
	return f.rewriteErr
}

func newSettingChangeServiceFixture(t *testing.T, membership *domain.UserWorkspace, userType domain.UserType) (*SettingChangeService, *fakeSettingChangeRepository) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Error(gomock.Any()).AnyTimes()
	auth := mocks.NewMockAuthService(ctrl)
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws-1").
		DoAndReturn(func(ctx context.Context, _ string) (context.Context, *domain.User, *domain.UserWorkspace, error) {
			return context.WithValue(ctx, domain.UserTypeKey, string(userType)), &domain.User{ID: "caller"}, membership, nil
		}).AnyTimes()
	repo := &fakeSettingChangeRepository{page: &domain.SettingChangePage{Changes: []domain.SettingChange{}}}
	return NewSettingChangeService(auth, repo, log), repo
}

func TestSettingChangeService_List_Rights(t *testing.T) {
	read := func(resources ...domain.PermissionResource) domain.UserPermissions {
		permissions := domain.UserPermissions{}
		for _, resource := range resources {
			permissions[resource] = domain.ResourcePermissions{Read: true}
		}
		return permissions
	}
	everything := []string{"workspaces", "sender_domains", "night_pauses", "automations", "broadcasts"}
	cases := []struct {
		name     string
		role     string
		perms    domain.UserPermissions
		userType domain.UserType
		allowed  []string // nil: refused
	}{
		{"an owner sees everything", "owner", domain.FullPermissions, domain.UserTypeUser, everything},
		{"a key that reads the workspace sees the settings and not the flows or broadcasts", "member", read(domain.PermissionResourceWorkspace), domain.UserTypeAPIKey,
			[]string{"workspaces", "sender_domains", "night_pauses"}},
		{"a key that also reads the flows", "member", read(domain.PermissionResourceWorkspace, domain.PermissionResourceAutomations), domain.UserTypeAPIKey,
			[]string{"workspaces", "sender_domains", "night_pauses", "automations"}},
		{"a key that reads all three", "member", read(domain.PermissionResourceWorkspace, domain.PermissionResourceAutomations, domain.PermissionResourceBroadcasts), domain.UserTypeAPIKey, everything},
		{"a key that reads the flows and not the workspace is refused", "member", read(domain.PermissionResourceAutomations), domain.UserTypeAPIKey, nil},
		{"a member who reads the workspace is no owner and no key", "member", read(domain.PermissionResourceWorkspace), domain.UserTypeUser, nil},
		{"a member with nothing", "member", domain.UserPermissions{}, domain.UserTypeUser, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, repo := newSettingChangeServiceFixture(t, &domain.UserWorkspace{UserID: "caller", WorkspaceID: "ws-1", Role: c.role, Permissions: c.perms}, c.userType)
			page, err := svc.List(context.Background(), domain.ListSettingChangesRequest{WorkspaceID: "ws-1"})
			if c.allowed == nil {
				var denied *domain.PermissionError
				require.ErrorAs(t, err, &denied)
				assert.Nil(t, page)
				assert.Nil(t, repo.allowed, "nothing was read")
				return
			}
			require.NoError(t, err)
			assert.NotNil(t, page)
			assert.ElementsMatch(t, c.allowed, repo.allowed)
			assert.Equal(t, domain.SettingChangeDefaultLimit, repo.request.Limit, "the default page")
		})
	}

	t.Run("a table the key may not read is refused when asked for by name", func(t *testing.T) {
		svc, repo := newSettingChangeServiceFixture(t, &domain.UserWorkspace{UserID: "caller", WorkspaceID: "ws-1", Role: "member", Permissions: read(domain.PermissionResourceWorkspace)}, domain.UserTypeAPIKey)
		_, err := svc.List(context.Background(), domain.ListSettingChangesRequest{WorkspaceID: "ws-1", What: "broadcasts"})
		var denied *domain.PermissionError
		require.ErrorAs(t, err, &denied)
		assert.Nil(t, repo.allowed)
	})

	t.Run("a request that is not valid is refused before anything is read", func(t *testing.T) {
		svc, repo := newSettingChangeServiceFixture(t, &domain.UserWorkspace{UserID: "caller", WorkspaceID: "ws-1", Role: "owner", Permissions: domain.FullPermissions}, domain.UserTypeUser)
		for _, req := range []domain.ListSettingChangesRequest{
			{WorkspaceID: "ws-1", Limit: 201},
			{WorkspaceID: "ws-1", What: "contacts"},
			{WorkspaceID: "ws-1", Cursor: "not a cursor"},
			{},
		} {
			_, err := svc.List(context.Background(), req)
			var invalid domain.ValidationError
			assert.ErrorAs(t, err, &invalid, "%+v", req)
		}
		assert.Nil(t, repo.allowed)
	})

	t.Run("a failure of the read comes back", func(t *testing.T) {
		svc, repo := newSettingChangeServiceFixture(t, &domain.UserWorkspace{UserID: "caller", WorkspaceID: "ws-1", Role: "owner", Permissions: domain.FullPermissions}, domain.UserTypeUser)
		repo.listErr = errors.New("database gone")
		_, err := svc.List(context.Background(), domain.ListSettingChangesRequest{WorkspaceID: "ws-1"})
		assert.ErrorContains(t, err, "database gone")
	})
}

func TestSettingChangeCursor_RoundTrip(t *testing.T) {
	cursor := domain.SettingChangeCursor{At: time.Date(2026, 12, 14, 9, 30, 0, 123456000, time.UTC), Source: domain.SettingChangeSourceWorkspace, ID: 42}
	decoded, err := domain.DecodeSettingChangeCursor(cursor.Encode())
	require.NoError(t, err)
	assert.True(t, cursor.At.Equal(decoded.At))
	assert.Equal(t, cursor.Source, decoded.Source)
	assert.Equal(t, cursor.ID, decoded.ID)
	for _, bad := range []string{"", "x", "e30", cursor.Encode() + "!"} {
		_, err := domain.DecodeSettingChangeCursor(bad)
		assert.Error(t, err, bad)
	}
}

// recordingLog keeps what the keeper wrote.
type recordingLog struct {
	mu      sync.Mutex
	entries []map[string]interface{}
	fields  map[string]interface{}
	parent  *recordingLog
}

func newRecordingLog() *recordingLog { return &recordingLog{fields: map[string]interface{}{}} }

func (l *recordingLog) root() *recordingLog {
	if l.parent != nil {
		return l.parent.root()
	}
	return l
}
func (l *recordingLog) write(level, msg string) {
	root := l.root()
	root.mu.Lock()
	defer root.mu.Unlock()
	entry := map[string]interface{}{"level": level, "msg": msg}
	for k, v := range l.fields {
		entry[k] = v
	}
	root.entries = append(root.entries, entry)
}
func (l *recordingLog) Debug(msg string) { l.write("debug", msg) }
func (l *recordingLog) Info(msg string)  { l.write("info", msg) }
func (l *recordingLog) Warn(msg string)  { l.write("warn", msg) }
func (l *recordingLog) Error(msg string) { l.write("error", msg) }
func (l *recordingLog) Fatal(msg string) { l.write("fatal", msg) }
func (l *recordingLog) WithField(key string, value interface{}) logger.Logger {
	fields := map[string]interface{}{key: value}
	for k, v := range l.fields {
		fields[k] = v
	}
	return &recordingLog{fields: fields, parent: l}
}
func (l *recordingLog) WithFields(fields map[string]interface{}) logger.Logger {
	next := l.WithField("", nil).(*recordingLog)
	delete(next.fields, "")
	for k, v := range fields {
		next.fields[k] = v
	}
	return next
}
func (l *recordingLog) withEvent(event string) []map[string]interface{} {
	root := l.root()
	root.mu.Lock()
	defer root.mu.Unlock()
	var out []map[string]interface{}
	for _, entry := range root.entries {
		if entry["event"] == event {
			out = append(out, entry)
		}
	}
	return out
}

// The keeper writes one error line when a count of failures grew, none while it stands, and one line when it has been quiet for an hour; it
// says an old failure once at its first look, and cleans and rewrites through the repository.
func TestSettingChangeKeeper_Check(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	failure := func(count int64, at time.Time) []domain.SettingChangeFailure {
		return []domain.SettingChangeFailure{{Source: domain.SettingChangeSourceWorkspace, WorkspaceID: "ws-1", Table: "sender_domains", Failures: count, LastFailedAt: at, LastSQLState: "42P01"}}
	}
	newKeeper := func() (*SettingChangeKeeper, *fakeSettingChangeRepository, *recordingLog, *time.Time) {
		repo := &fakeSettingChangeRepository{}
		log := newRecordingLog()
		keeper := NewSettingChangeKeeper(repo, 400, log)
		clock := now
		keeper.now = func() time.Time { return clock }
		return keeper, repo, log, &clock
	}

	t.Run("a count that grew is one error line, and a quiet hour after it one more", func(t *testing.T) {
		keeper, repo, log, clock := newKeeper()
		repo.failures = nil
		keeper.Check(context.Background())
		assert.Empty(t, log.withEvent(SettingChangeRecordFailedEvent))

		repo.failures = failure(1, now)
		*clock = now.Add(5 * time.Minute)
		keeper.Check(context.Background())
		lines := log.withEvent(SettingChangeRecordFailedEvent)
		require.Len(t, lines, 1)
		assert.Equal(t, "error", lines[0]["level"])
		assert.Equal(t, "sender_domains", lines[0]["table"])
		assert.Equal(t, "ws-1", lines[0]["workspace_id"])
		assert.EqualValues(t, 1, lines[0]["failures"])

		// the same count again: nothing more
		*clock = now.Add(10 * time.Minute)
		keeper.Check(context.Background())
		assert.Len(t, log.withEvent(SettingChangeRecordFailedEvent), 1)
		assert.Empty(t, log.withEvent(SettingChangeRecordQuietEvent), "not yet an hour")

		// it grew
		repo.failures = failure(4, now.Add(11*time.Minute))
		*clock = now.Add(15 * time.Minute)
		keeper.Check(context.Background())
		assert.Len(t, log.withEvent(SettingChangeRecordFailedEvent), 2)

		// quiet for an hour
		*clock = now.Add(15*time.Minute + 59*time.Minute)
		keeper.Check(context.Background())
		assert.Empty(t, log.withEvent(SettingChangeRecordQuietEvent))
		*clock = now.Add(15*time.Minute + 61*time.Minute)
		keeper.Check(context.Background())
		keeper.Check(context.Background())
		assert.Len(t, log.withEvent(SettingChangeRecordQuietEvent), 1, "said once")
	})

	t.Run("a failure counted before the start is said once when it is recent, and not when it is old", func(t *testing.T) {
		keeper, repo, log, _ := newKeeper()
		repo.failures = failure(2, now.Add(-time.Hour))
		keeper.Check(context.Background())
		keeper.Check(context.Background())
		assert.Len(t, log.withEvent(SettingChangeRecordFailedEvent), 1)

		keeper, repo, log, _ = newKeeper()
		repo.failures = failure(2, now.Add(-72*time.Hour))
		keeper.Check(context.Background())
		assert.Empty(t, log.withEvent(SettingChangeRecordFailedEvent))
	})

	t.Run("a read that fails is an error line of its own", func(t *testing.T) {
		keeper, repo, log, _ := newKeeper()
		repo.failuresErr = errors.New("no connection")
		keeper.Check(context.Background())
		assert.Empty(t, log.withEvent(SettingChangeRecordFailedEvent))
		require.Len(t, log.root().entries, 1)
		assert.Equal(t, "error", log.root().entries[0]["level"])
	})

	t.Run("the cleaning keeps the days it is given", func(t *testing.T) {
		keeper, repo, log, _ := newKeeper()
		keeper.Clean(context.Background())
		assert.Equal(t, []int{400}, repo.cleaned)
		repo.cleanErr = errors.New("locked")
		keeper.Clean(context.Background())
		assert.Equal(t, "error", log.root().entries[len(log.root().entries)-1]["level"])
	})
}
