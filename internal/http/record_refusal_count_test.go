package http

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// countingRefusals stands for the repository that counts a refused save.
type countingRefusals struct {
	mu      sync.Mutex
	counted []domain.SettingChangeRefusal
}

func (c *countingRefusals) CountRefusal(_ context.Context, refusal domain.SettingChangeRefusal) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counted = append(c.counted, refusal)
	return nil
}

// A save the record refused is counted once, where its error is turned into the answer, from what the error says of itself; the answer is the
// same whether it is counted or not, and what is no refusal of a save is not counted.
func TestWriteRecordRefusal_CountsARefusedSaveOnce(t *testing.T) {
	counter := &countingRefusals{}
	SetRecordRefusalCounter(counter)
	t.Cleanup(func() { SetRecordRefusalCounter(nil) })

	refusal := &pq.Error{
		Code: pq.ErrorCode(schema.SettingChangeFailureState), Message: "The change was not saved: Nothing was changed.", Table: "broadcasts",
		Detail: `{"sqlstate":"42P01","table":"broadcasts","workspace":"ws-1","who_kind":"key","who":"key-3","which":"b1"}`,
	}
	answer := func(err error) (bool, int, string) {
		w := httptest.NewRecorder()
		written := writeRecordRefusal(w, err)
		return written, w.Code, w.Body.String()
	}

	written, status, body := answer(fmt.Errorf("failed to pause: %w", refusal))
	assert.True(t, written)
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Contains(t, body, "Nothing was changed")
	require.Len(t, counter.counted, 1, "one refusal, one count")
	assert.Equal(t, domain.SettingChangeRefusal{Table: "broadcasts", WorkspaceID: "ws-1", SQLState: "42P01", WhoKind: "key", Who: "key-3", Which: "b1"}, counter.counted[0])

	// the same refusal met by the generic service-error answer is one count too
	w := httptest.NewRecorder()
	require.True(t, writeServiceError(w, refusal, "no"))
	assert.Len(t, counter.counted, 2)

	// what is no refusal of a save is not counted: the probe that says the record cannot write, an error of another kind, a refusal that says
	// nothing of itself
	for _, c := range []struct {
		name    string
		err     error
		written bool
	}{
		{"the probe of a deletion", domain.ErrRecordOfChangesCannotWrite, true},
		{"an error of another kind", &pq.Error{Code: "23505", Message: "duplicate"}, false},
		{"a plain error", errors.New("boom"), false},
		{"a refusal that says nothing", &pq.Error{Code: pq.ErrorCode(schema.SettingChangeFailureState), Message: "refused"}, true},
		{"a refusal that names no table", &pq.Error{Code: pq.ErrorCode(schema.SettingChangeFailureState), Detail: `{"workspace":"ws-1"}`}, true},
	} {
		before := len(counter.counted)
		written, _, _ := answer(c.err)
		assert.Equal(t, c.written, written, c.name)
		assert.Len(t, counter.counted, before, c.name)
	}

	// with nobody to count, the answer is the same
	SetRecordRefusalCounter(nil)
	written, status, _ = answer(refusal)
	assert.True(t, written)
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Len(t, counter.counted, 2)
}
