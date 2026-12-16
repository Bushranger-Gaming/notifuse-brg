package domain

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What a failed deletion says it removed is what it removed, and nothing else: each thing is said only when it happened, and a failure is named.
func TestWorkspaceDeletionIncompleteError_SaysOnlyWhatWasDone(t *testing.T) {
	cause := errors.New("the drop failed")
	for name, tc := range map[string]struct {
		err  WorkspaceDeletionIncompleteError
		want string
	}{
		"nothing but the tasks": {
			WorkspaceDeletionIncompleteError{TasksRemoved: true},
			"Its tasks were removed.",
		},
		"one integration": {
			WorkspaceDeletionIncompleteError{IntegrationsRemoved: 1, TasksRemoved: true},
			"1 integration was removed. Its tasks were removed.",
		},
		"several integrations": {
			WorkspaceDeletionIncompleteError{IntegrationsRemoved: 3, TasksRemoved: true},
			"3 integrations were removed. Its tasks were removed.",
		},
		"a provider teardown that failed": {
			WorkspaceDeletionIncompleteError{IntegrationsRemoved: 2, ProviderResourcesLeft: []string{"SES (ses1)"}, TasksRemoved: true},
			"2 integrations were removed. The resources at the provider of SES (ses1) could not be removed and are still there. Its tasks were removed.",
		},
		"one integration that stays": {
			WorkspaceDeletionIncompleteError{IntegrationsKept: []string{"Zap (z1)"}, TasksRemoved: true},
			"The integration Zap (z1) could not be removed and is still in the workspace. Its tasks were removed.",
		},
		"two integrations that stay": {
			WorkspaceDeletionIncompleteError{IntegrationsRemoved: 1, IntegrationsKept: []string{"Zap (z1)", "Zap (z2)"}, TasksRemoved: true},
			"1 integration was removed. The integrations Zap (z1), Zap (z2) could not be removed and are still in the workspace. Its tasks were removed.",
		},
		"tasks that stay": {
			WorkspaceDeletionIncompleteError{IntegrationsRemoved: 1},
			"1 integration was removed. Its tasks could not be removed.",
		},
		"a name that is not ours is neither cut nor changed": {
			WorkspaceDeletionIncompleteError{IntegrationsKept: []string{"émail pro (e1)"}, TasksRemoved: true},
			"The integration émail pro (e1) could not be removed and is still in the workspace. Its tasks were removed.",
		},
	} {
		tc.err.WorkspaceID, tc.err.Err = "ws", cause
		assert.Equal(t, tc.want, tc.err.WhatWasDone(), name)
		assert.Contains(t, tc.err.Error(), "the drop failed", name)
		assert.Contains(t, tc.err.Error(), tc.want, name)
		assert.ErrorIs(t, &tc.err, cause, name)
	}
}

func TestWorkspaceDeletionIncompleteError_NotFound(t *testing.T) {
	notFound := &WorkspaceDeletionIncompleteError{WorkspaceID: "ws", Err: &ErrWorkspaceNotFound{WorkspaceID: "ws"}}
	assert.True(t, notFound.NotFound())
	var inner *ErrWorkspaceNotFound
	require.ErrorAs(t, notFound, &inner)

	assert.False(t, (&WorkspaceDeletionIncompleteError{WorkspaceID: "ws", Err: errors.New("the drop failed")}).NotFound())
}

// H3. A workspace that was gone when it was dropped has no integration left in it, so what stayed is not said to be "still in the workspace".
func TestWorkspaceDeletionIncompleteError_AGoneWorkspaceHasNoIntegrationStillInIt(t *testing.T) {
	gone := &ErrWorkspaceNotFound{WorkspaceID: "ws"}
	one := WorkspaceDeletionIncompleteError{WorkspaceID: "ws", IntegrationsKept: []string{"Zap (z1)"}, TasksRemoved: true, Err: gone}
	assert.Equal(t, "The integration Zap (z1) could not be removed before the workspace was deleted. Its tasks were removed.", one.WhatWasDone())

	several := WorkspaceDeletionIncompleteError{WorkspaceID: "ws", IntegrationsRemoved: 1, IntegrationsKept: []string{"Zap (z1)", "Zap (z2)"}, TasksRemoved: true, Err: gone}
	assert.Equal(t, "1 integration was removed. The integrations Zap (z1), Zap (z2) could not be removed before the workspace was deleted. Its tasks were removed.", several.WhatWasDone())

	for _, e := range []WorkspaceDeletionIncompleteError{one, several} {
		assert.NotContains(t, e.WhatWasDone(), "still in the workspace")
		assert.NotContains(t, e.Error(), "still in the workspace")
	}

	// the same integrations, with a workspace that is still there, are still in it
	there := WorkspaceDeletionIncompleteError{WorkspaceID: "ws", IntegrationsKept: []string{"Zap (z1)"}, TasksRemoved: true, Err: errors.New("the drop failed")}
	assert.Contains(t, there.WhatWasDone(), "is still in the workspace")
}
