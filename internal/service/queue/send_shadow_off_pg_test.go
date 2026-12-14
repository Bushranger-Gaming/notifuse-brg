package queue_test

// With the sending rule `decision_shadow` off the comparison does nothing at all, on the path the sending really takes: a flow's email step picks its sender
// through the automation executor (the pool pick), the rows it queues are fetched and sent by the real worker's rounds on a real PostgreSQL, and the daily delete
// of the old hours runs by itself after the rounds. Nothing here calls the comparison, waits for it or reaches into the worker: the test only looks, at the
// end, at how many copies of the live throttle's buckets were made (none), how often the pool asked whether it is on (every pick), and what the pool and the
// store were asked.

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
)

// deleteCounter is the comparison's store that counts the daily deletes that were done, and does them.
type deleteCounter struct {
	*repository.SendDecisionRepository
	asked   atomic.Int64
	deletes atomic.Int64
}

func (d *deleteCounter) DeleteBeforeIfIdle(ctx context.Context, workspaceID string, before time.Time) (bool, error) {
	d.asked.Add(1)
	done, err := d.SendDecisionRepository.DeleteBeforeIfIdle(ctx, workspaceID, before)
	if done {
		d.deletes.Add(1)
	}
	return done, err
}

// countingPools is what the pools are given, passing every call on to the worker's own and counting them.
type countingPools struct {
	inner   domain.SendDecisionPoolShadow
	enabled atomic.Int64
	asked   atomic.Int64
	failed  atomic.Int64
}

func (c *countingPools) Enabled(workspaceID string) bool {
	c.enabled.Add(1)
	return c.inner.Enabled(workspaceID)
}

func (c *countingPools) PoolSenderAsked(workspaceID string, ask domain.PoolSenderAsk) {
	c.asked.Add(1)
	c.inner.PoolSenderAsked(workspaceID, ask)
}

func (c *countingPools) PoolFailed(workspaceID string) {
	c.failed.Add(1)
	c.inner.PoolFailed(workspaceID)
}

// poolTemplate is a template the email step can compile: one text block in a column in a section in the body.
func poolTemplate() *domain.Template {
	text := "Hello"
	textBase := notifuse_mjml.NewBaseBlock("txt1", notifuse_mjml.MJMLComponentMjText)
	textBase.Content = &text
	columnBase := notifuse_mjml.NewBaseBlock("col1", notifuse_mjml.MJMLComponentMjColumn)
	columnBase.Children = []notifuse_mjml.EmailBlock{&notifuse_mjml.MJTextBlock{BaseBlock: textBase}}
	sectionBase := notifuse_mjml.NewBaseBlock("sec1", notifuse_mjml.MJMLComponentMjSection)
	sectionBase.Children = []notifuse_mjml.EmailBlock{&notifuse_mjml.MJColumnBlock{BaseBlock: columnBase}}
	bodyBase := notifuse_mjml.NewBaseBlock("body1", notifuse_mjml.MJMLComponentMjBody)
	bodyBase.Children = []notifuse_mjml.EmailBlock{&notifuse_mjml.MJSectionBlock{BaseBlock: sectionBase}}
	rootBase := notifuse_mjml.NewBaseBlock("root", notifuse_mjml.MJMLComponentMjml)
	rootBase.Children = []notifuse_mjml.EmailBlock{&notifuse_mjml.MJBodyBlock{BaseBlock: bodyBase}}
	return &domain.Template{ID: "tpl-pool", Name: "Pool", Version: 1, Channel: "email",
		Email: &domain.EmailTemplate{Subject: "Hello", SenderID: "s1", VisualEditorTree: &notifuse_mjml.MJMLBlock{BaseBlock: rootBase}}}
}

func TestShadowPG_WithTheRuleOffNothingIsCopiedOnTheRealPath(t *testing.T) {
	w := newWeeksWith(t, false, true)
	require.False(t, w.workspace.Settings.EffectiveSendingRules().DecisionShadowOn())
	require.GreaterOrEqual(t, len(w.workspace.Integrations), 3, "several lanes")
	w.workspace.Settings.SecretKey = "a-secret-key-for-the-tracking-of-this-test-0001"
	store := &deleteCounter{SendDecisionRepository: w.workspaceStore()}
	w.worker.SetSendDecisionStore(store)
	require.Zero(t, w.worker.ShadowCopyCount()) // sets the count of copies up, before any round

	// The flow's email step, as the automation executor runs it: a sender pool over every sender of the workspace, picked through the real executor.
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	templates := mocks.NewMockTemplateRepository(ctrl)
	templates.EXPECT().GetTemplateByID(gomock.Any(), gomock.Any(), "tpl-pool", int64(0)).Return(poolTemplate(), nil).AnyTimes()
	log := pkgmocks.NewMockLogger(ctrl)
	log.EXPECT().WithFields(gomock.Any()).Return(log).AnyTimes()
	log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
	for _, call := range []func() *gomock.Call{func() *gomock.Call { return log.EXPECT().Debug(gomock.Any()) }, func() *gomock.Call { return log.EXPECT().Info(gomock.Any()) },
		func() *gomock.Call { return log.EXPECT().Warn(gomock.Any()) }, func() *gomock.Call { return log.EXPECT().Error(gomock.Any()) }} {
		call().AnyTimes()
	}
	executor := service.NewEmailNodeExecutor(w.queue, templates, w.workspaceRepo, mocks.NewMockListRepository(ctrl), mocks.NewMockContactListRepository(ctrl), "https://api.example.com", log)
	executor.SetSenderDomainRepo(w.domains)
	pools := &countingPools{inner: w.worker.SendDecisionPools()}
	executor.SetSendDecisionShadow(pools)

	var ids []string
	for _, integration := range w.workspace.Integrations {
		for _, sender := range integration.EmailProvider.Senders {
			ids = append(ids, sender.ID)
		}
	}
	var senders []interface{}
	for i, id := range ids { // the weights add up to 100
		weight := 100 / len(ids)
		if i == len(ids)-1 {
			weight = 100 - weight*(len(ids)-1)
		}
		senders = append(senders, map[string]interface{}{"sender_id": id, "weight": weight})
	}
	config := map[string]interface{}{"template_id": "tpl-pool", "integration_id": w.workspace.Integrations[0].ID,
		"sender_pool": map[string]interface{}{"mode": "random", "senders": senders}}
	picked, queued := 0, map[string]bool{}
	pick := func(step int) {
		for i := 0; i < 3; i++ {
			address := fmt.Sprintf("pool%04d%d@example.net", step, i)
			result, err := executor.Execute(context.Background(), service.NodeExecutionParams{
				WorkspaceID: "ws-1",
				Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail, Config: config},
				Contact:     &domain.ContactAutomation{ID: "ca-" + address, ContactEmail: address},
				ContactData: &domain.Contact{Email: address},
				Automation:  &domain.Automation{ID: "auto-pool", Name: "Pool"},
			})
			require.NoError(t, err)
			require.NotNil(t, result)
			picked++
			queued[address] = true
		}
	}

	step := 0
	w.runWith(2, func() {
		if step%12 == 0 {
			pick(step) // the pool pick, once an hour, among the hour's other mail
		}
		step++
		w.worker.RunRound(w.workspace)
	})

	// The old hours are deleted by the worker itself after a round, once a day: wait for the outcome, not for the worker.
	require.Eventually(t, func() bool { return store.deletes.Load() >= 2 }, 20*time.Second, 20*time.Millisecond, "the daily delete ran for each of the two days")

	sentOfPool := 0
	for to := range w.sent {
		if queued[to] {
			sentOfPool++
		}
	}
	assert.Positive(t, picked)
	assert.Positive(t, sentOfPool, "what the real pick queued, the real rounds sent")
	assert.Positive(t, len(w.sent)-sentOfPool, "beside the hour's other mail")
	assert.Positive(t, pools.enabled.Load(), "the pick asked whether the comparison is on, at every pick")
	assert.Zero(t, pools.asked.Load(), "and, being told no, asked it nothing more")
	assert.Zero(t, pools.failed.Load())
	assert.Zero(t, w.worker.ShadowCopyCount(), "no copy of the live buckets with the rule off: not by a lane, not by a pool, not by the step, not by the delete")
	assert.Empty(t, w.worker.ShadowCounts("ws-1"), "and nothing counted")
	assert.False(t, w.worker.ShadowOn("ws-1"))
	assert.GreaterOrEqual(t, store.deletes.Load(), int64(2))
}
