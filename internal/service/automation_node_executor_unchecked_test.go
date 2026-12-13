package service

import (
	"context"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// A flow's email is queued asking for the mark of the unchecked share, unless the flow's category is one the
// workspace leaves out of it (the category is read now, as the email is queued).
func TestEmailNodeExecutor_Execute_AsksForTheUncheckedMarkUnlessTheCategoryIsLeftOut(t *testing.T) {
	rules := func(skip []string) *domain.SendingRules {
		r := domain.DefaultSendingRules()
		r.UncheckedShareSkipCategories = skip
		return &r
	}
	for name, tc := range map[string]struct {
		category string
		skip     []string
		asked    bool
	}{
		"a flow of no category":                          {category: "", skip: []string{"Welcome"}, asked: true},
		"a flow of another category":                     {category: "Cold", skip: []string{"Welcome"}, asked: true},
		"the Welcome flow, in the capitals it was given": {category: "Welcome", skip: []string{"Welcome"}, asked: false},
		"the same, with other capitals and spaces":       {category: "  welcome ", skip: []string{"WELCOME"}, asked: false},
		"an empty list leaves nothing out":               {category: "Welcome", skip: []string{}, asked: true},
		"another category named":                         {category: "Onboarding", skip: []string{"onboarding"}, asked: false},
	} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			queueRepo := mocks.NewMockEmailQueueRepository(ctrl)
			templateRepo := mocks.NewMockTemplateRepository(ctrl)
			workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
			listRepo := mocks.NewMockListRepository(ctrl)
			contactListRepo := mocks.NewMockContactListRepository(ctrl)
			executor := NewEmailNodeExecutor(queueRepo, templateRepo, workspaceRepo, listRepo, contactListRepo, "https://api.example.com", setupMockLoggerForNodeExecutor(ctrl))

			workspace := createTestWorkspaceWithEmailProvider()
			workspace.Settings.SendingRules = rules(tc.skip)
			workspaceRepo.EXPECT().GetByID(gomock.Any(), "ws1").Return(workspace, nil)
			templateRepo.EXPECT().GetTemplateByID(gomock.Any(), "ws1", "tpl123", int64(0)).Return(createTestTemplate(), nil)
			listRepo.EXPECT().GetListByID(gomock.Any(), "ws1", "list1").Return(&domain.List{ID: "list1", Name: "Test List"}, nil)
			var queued []*domain.EmailQueueEntry
			queueRepo.EXPECT().Enqueue(gomock.Any(), "ws1", gomock.Any()).
				DoAndReturn(func(_ context.Context, _ string, entries []*domain.EmailQueueEntry) error {
					queued = entries
					return nil
				})

			_, err := executor.Execute(context.Background(), NodeExecutionParams{
				WorkspaceID: "ws1",
				Node: &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"),
					Config: map[string]interface{}{"template_id": "tpl123"}},
				Contact:     &domain.ContactAutomation{ID: "ca1", ContactEmail: "recipient@example.com"},
				ContactData: &domain.Contact{Email: "recipient@example.com"},
				Automation:  &domain.Automation{ID: "auto1", Name: "Flow", ListID: "list1", Category: tc.category},
			})

			require.NoError(t, err)
			require.Len(t, queued, 1)
			assert.Equal(t, tc.asked, queued[0].AskUncheckedFirst)
			assert.False(t, queued[0].UncheckedFirst, "the mark is the queue's to write")
		})
	}
}
