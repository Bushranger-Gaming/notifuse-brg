package service

// R14, G3: the first thing a server's pass does is to ask whether the server rests.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// G3: a read of the server's gate state that fails is a server that rests for this pass: nothing is asked, controls included. It is never "go on": a pass
// that can not tell whether its server rests must not ask a checker whose port 25 may be stalling.
func TestResting_AReadErrorOfTheGateIsARest(t *testing.T) {
	ctrl := gomock.NewController(t)
	repo := mocks.NewMockEmailValidationRepository(ctrl)
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().Warn(gomock.Any()).AnyTimes()
	log.EXPECT().Info(gomock.Any()).AnyTimes()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	w := &EmailValidationWorker{repo: repo, logger: log, now: func() time.Time { return now }}
	vc := &validationContext{settings: &domain.EmailValidationSettings{Enabled: true}, loc: time.UTC}

	repo.EXPECT().GateState(gomock.Any(), "ws1", "2026-12-14").Return(domain.EmailValidationGate{}, errors.New("connection reset by peer"))
	assert.True(t, w.resting(context.Background(), "ws1", vc, log), "the state could not be read: the server rests for this pass")
	assert.True(t, w.restBegun.Load(), "and nothing more is asked of it in it, whichever lane asks")

	// A state that can be read, and says the server does not rest, is a server that goes on.
	w.restBegun.Store(false)
	repo.EXPECT().GateState(gomock.Any(), "ws1", "2026-12-14").Return(domain.EmailValidationGate{}, nil)
	assert.False(t, w.resting(context.Background(), "ws1", vc, log))
	assert.False(t, w.restBegun.Load())
}
