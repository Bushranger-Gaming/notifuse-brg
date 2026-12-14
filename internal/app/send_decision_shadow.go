package app

import (
	"sync/atomic"

	"github.com/Notifuse/notifuse/internal/domain"
)

// lateSendDecisionShadow is what the pools of the flows and the broadcasts are given before the queue worker exists: the broadcast factory
// builds its sender when it is registered, and the worker is built later. It passes every call on to the comparison once that is set, and
// until then says it is off.
type lateSendDecisionShadow struct {
	target atomic.Pointer[domain.SendDecisionPoolShadow]
}

func (l *lateSendDecisionShadow) set(target domain.SendDecisionPoolShadow) { l.target.Store(&target) }

func (l *lateSendDecisionShadow) Enabled(workspaceID string) bool {
	if target := l.target.Load(); target != nil {
		return (*target).Enabled(workspaceID)
	}
	return false
}

func (l *lateSendDecisionShadow) PoolFailed(workspaceID string) {
	if target := l.target.Load(); target != nil {
		(*target).PoolFailed(workspaceID)
	}
}

func (l *lateSendDecisionShadow) PoolSenderAsked(workspaceID string, ask domain.PoolSenderAsk) {
	if target := l.target.Load(); target != nil {
		(*target).PoolSenderAsked(workspaceID, ask)
	}
}
