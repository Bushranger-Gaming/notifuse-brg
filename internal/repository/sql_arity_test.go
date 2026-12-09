package repository

import (
	"database/sql"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// sqlmock's default matcher is a regexp substring match, and the argument check
// compares against the Go-side list only: a statement with 14 placeholders
// handed 15 arguments passes every such test and fails on a real PostgreSQL
// ("bind message supplies 15 parameters, but prepared statement requires 14").
// arityRecorder closes that hole. It is a sqlmock query matcher that
//
//   - requires the executed text to equal the expected text exactly (modulo
//     whitespace) when an expected text is given, so the whole statement is
//     pinned and not a prefix of it, and
//   - records the placeholders of every statement it is shown, so a test can
//     assert that the statement binds exactly as many parameters as the code
//     handed it, with none skipped.
type arityRecorder struct {
	statements []string
}

var placeholderPattern = regexp.MustCompile(`\$(\d+)`)

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// match is the sqlmock.QueryMatcherFunc. An empty expected text accepts any
// statement (used where only the arity matters).
func (a *arityRecorder) match(expected, actual string) error {
	a.statements = append(a.statements, actual)
	if expected == "" {
		return nil
	}
	if collapseSpace(expected) != collapseSpace(actual) {
		return fmt.Errorf("statement text differs\n expected: %s\n   actual: %s", collapseSpace(expected), collapseSpace(actual))
	}
	return nil
}

// placeholders returns the distinct $N numbers of a statement, ascending.
func placeholders(statement string) []int {
	seen := map[int]bool{}
	var out []int
	for _, m := range placeholderPattern.FindAllStringSubmatch(statement, -1) {
		n, _ := strconv.Atoi(m[1])
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out
}

// arityMismatch describes how a statement's placeholders differ from the
// $1..$argCount the code binds: none above what the code binds (PostgreSQL
// rejects those as "could not determine data type of parameter") and none
// skipped. It answers "" when they agree.
func arityMismatch(statement string, argCount int) string {
	want := make([]int, argCount)
	for i := range want {
		want[i] = i + 1
	}
	got := placeholders(statement)
	if fmt.Sprint(got) == fmt.Sprint(want) {
		return ""
	}
	return fmt.Sprintf("the statement uses placeholders %v, the code binds %d arguments ($1..$%d): %s",
		got, argCount, argCount, collapseSpace(statement))
}

// requireArity asserts the arity of statement number `index` (0-based, in
// execution order).
func (a *arityRecorder) requireArity(t *testing.T, index, argCount int) {
	t.Helper()
	require.Greater(t, len(a.statements), index, "statement %d was never executed", index)
	if msg := arityMismatch(a.statements[index], argCount); msg != "" {
		t.Fatal(msg)
	}
}

// newArityDB returns a mock database whose queries go through an arityRecorder.
func newArityDB(t *testing.T) (*sql.DB, sqlmock.Sqlmock, *arityRecorder) {
	t.Helper()
	recorder := &arityRecorder{}
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherFunc(recorder.match)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db, mock, recorder
}

func TestArityRecorder_PlaceholdersOf(t *testing.T) {
	require.Equal(t, []int{1, 2, 3}, placeholders(`SELECT $1, $2, $3 WHERE $3 = 0 OR x = $1`))
	require.Equal(t, []int{1, 2, 10, 11}, placeholders(`VALUES ($1, $2, $10, $11, $10)`))
	require.Empty(t, placeholders(`SELECT 1`))
}

// A statement that uses fewer placeholders than the code binds, or skips one,
// must be reported: this is the template-update defect (14 placeholders, 15
// bound arguments).
func TestArityMismatch(t *testing.T) {
	require.Empty(t, arityMismatch(`INSERT INTO t (a, b) SELECT $1, $2 WHERE $3 = 0 OR x = $3`, 3))
	require.NotEmpty(t, arityMismatch(`INSERT INTO t (a, b) SELECT $1, $2 WHERE $3 = 0`, 4),
		"four bound arguments against three placeholders must be reported")
	require.NotEmpty(t, arityMismatch(`SELECT $1, $3`, 2), "a skipped placeholder must be reported")
	require.NotEmpty(t, arityMismatch(`SELECT $1, $2, $3`, 2), "an unbound placeholder must be reported")
}
