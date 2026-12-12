package service

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// A processor that is not finished may say when it wants to run again, by setting
// task.NextRunAfter to a later moment than the one it was handed. Only a value the processor
// wrote counts: the stored one, a moment already past, never holds a task back.
func TestTaskService_ExecuteTask_ProcessorDefersItsNextRun(t *testing.T) {
	const workspaceID = "workspace1"
	const taskID = "task-defer"

	run := func(t *testing.T, stored *time.Time, processorSets *time.Time) time.Time {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		repo := mocks.NewMockTaskRepository(ctrl)
		settings := mocks.NewMockSettingRepository(ctrl)
		log := pkgmocks.NewMockLogger(ctrl)
		log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
		log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
		log.EXPECT().Debug(gomock.Any()).AnyTimes()
		log.EXPECT().Info(gomock.Any()).AnyTimes()
		log.EXPECT().Warn(gomock.Any()).AnyTimes()
		log.EXPECT().Error(gomock.Any()).AnyTimes()

		svc := NewTaskService(repo, settings, log, nil, "http://localhost:8080")
		svc.SetAutoExecuteImmediate(false)

		repo.EXPECT().WithTransaction(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, fn func(*sql.Tx) error) error { return fn(nil) }).AnyTimes()

		task := &domain.Task{ID: taskID, WorkspaceID: workspaceID, Type: "send_broadcast",
			Status: domain.TaskStatusPending, MaxRuntime: 60, NextRunAfter: stored, State: &domain.TaskState{}}
		repo.EXPECT().GetTx(gomock.Any(), gomock.Any(), workspaceID, taskID).Return(task, nil)
		repo.EXPECT().MarkAsRunningTx(gomock.Any(), gomock.Any(), workspaceID, taskID, gomock.Any()).Return(nil)

		processor := mocks.NewMockTaskProcessor(ctrl)
		for _, taskType := range getTaskTypes() {
			processor.EXPECT().CanProcess(taskType).Return(taskType == "send_broadcast").AnyTimes()
		}
		svc.RegisterProcessor(processor)
		processor.EXPECT().Process(gomock.Any(), task, gomock.Any()).
			DoAndReturn(func(_ context.Context, running *domain.Task, _ time.Time) (bool, error) {
				if processorSets != nil {
					next := *processorSets
					running.NextRunAfter = &next
				}
				return false, nil
			})

		var scheduled time.Time
		repo.EXPECT().MarkAsPending(gomock.Any(), workspaceID, taskID, gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, next time.Time, _ float64, _ *domain.TaskState) error {
				scheduled = next
				return nil
			})

		assert.NoError(t, svc.ExecuteTask(context.Background(), workspaceID, taskID, time.Now().Add(time.Minute)))
		return scheduled
	}

	t.Run("a later time set by the processor is honoured", func(t *testing.T) {
		later := time.Now().UTC().Add(14 * time.Second)
		scheduled := run(t, nil, &later)
		assert.True(t, scheduled.Equal(later), "scheduled %v, wanted %v", scheduled, later)
	})

	t.Run("a processor that sets nothing runs again at once, whatever was stored", func(t *testing.T) {
		stored := time.Now().UTC().Add(2 * time.Hour) // a stored value is not the processor's
		scheduled := run(t, &stored, nil)
		assert.WithinDuration(t, time.Now().UTC(), scheduled, 5*time.Second)
	})

	t.Run("a time in the past is not honoured", func(t *testing.T) {
		past := time.Now().UTC().Add(-time.Hour)
		scheduled := run(t, nil, &past)
		assert.WithinDuration(t, time.Now().UTC(), scheduled, 5*time.Second)
	})

	t.Run("a processor that leaves the handed value alone runs again at once", func(t *testing.T) {
		stored := time.Now().UTC().Add(time.Hour)
		scheduled := run(t, &stored, &stored)
		assert.WithinDuration(t, time.Now().UTC(), scheduled, 5*time.Second)
	})
}
