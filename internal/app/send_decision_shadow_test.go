package app

import (
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// The pools are built before the queue worker: until it is there they say the comparison is off, and afterwards they pass every call on.
func TestLateSendDecisionShadow(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	late := &lateSendDecisionShadow{}
	assert.False(t, late.Enabled("ws-1"))
	late.PoolSenderAsked("ws-1", domain.PoolSenderAsk{}) // nothing to pass it to, and nothing happens

	target := mocks.NewMockSendDecisionPoolShadow(ctrl)
	late.set(target)
	target.EXPECT().Enabled("ws-1").Return(true)
	ask := domain.PoolSenderAsk{Pool: domain.SendPoolFlow, SenderDomain: "a.example.com"}
	target.EXPECT().PoolSenderAsked("ws-1", ask)
	assert.True(t, late.Enabled("ws-1"))
	late.PoolSenderAsked("ws-1", ask)
}
