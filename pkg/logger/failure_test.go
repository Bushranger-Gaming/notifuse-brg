package logger_test

import (
	"context"
	"testing"
	"time"

	"github.com/golang/mock/gomock"

	"github.com/Notifuse/notifuse/pkg/logger"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

func TestFailure(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	late, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()

	t.Run("a request its caller cancelled is no error", func(t *testing.T) {
		log := pkgmocks.NewMockLogger(gomock.NewController(t))
		log.EXPECT().WithField("cancelled", true).Return(log)
		log.EXPECT().Info("Failed to read the job")
		logger.Failure(cancelled, log, "Failed to read the job")
	})
	for name, ctx := range map[string]context.Context{
		"a deadline that ran out is an error":           late,
		"a fault of a request still wanted is an error": context.Background(),
	} {
		t.Run(name, func(t *testing.T) {
			log := pkgmocks.NewMockLogger(gomock.NewController(t))
			log.EXPECT().Error("Failed to read the job")
			logger.Failure(ctx, log, "Failed to read the job")
		})
	}
}
