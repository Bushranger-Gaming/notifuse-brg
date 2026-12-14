package service

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// Several checker servers, the worker's part (see the rules at ForServer in internal/repository/email_validation_postgres.go, and
// internal/domain/email_validation_servers.go for the list). The owner, 13 Dec 2026: "lets make sure that the changes we need to make ensure we can
// add more validators in the future": everything here is for a list of any length; no number of servers, and no server's name, is in the code.
//
// A worker for server n is the same code as the worker for server 1 with two things bound to n: its repository (repo.ForServer(n)) and its settings
// (settings.ForServer(n)). What is not a server's (the rules stage, the reroute, the insert, finish and purge) runs once per pass in the worker
// that owns the pass, also when server 1 is switched off.

const (
	// emailValidationServerDownWait is how long a server waits before its next question after it was found down (R13): no connection, a timeout
	// of the server itself, 502, 503, 504, 530 or an Access 403 that the control inbox did not answer safe after. Its own lease is held.
	emailValidationServerDownWait = 60 * time.Second
	// emailValidationLevelLead is how many starts of a provider a server may be ahead of the one that has asked it least before it leaves the
	// provider aside for the turn (R12).
	emailValidationLevelLead = 3
	// emailValidationLevelWindow is how far back the starts of a provider are counted (R12), at most.
	emailValidationLevelWindow = time.Hour
	// emailValidationPeerIdle is how long a server may have started nothing, while it had work, and still be counted as asking (R12).
	emailValidationPeerIdle = 5 * time.Minute
)

// withAbleServers is this worker for the pass that tells which servers can ask: the same worker with a repository that leaves a person aside, for the
// proof another server is owed, only while that server is one of them (B10). It shares what the root owns.
func (w *EmailValidationWorker) withAbleServers(ids []int) *EmailValidationWorker {
	return &EmailValidationWorker{
		service: w.service, repo: w.repo.WithAbleServers(ids), checker: w.checker, importer: w.importer, logger: w.logger,
		now: w.now, interval: w.interval, probeTimeout: w.probeTimeout, server: w.server, root: w.rootOf(),
	}
}

// rootOf is the worker that owns the state the servers share.
func (w *EmailValidationWorker) rootOf() *EmailValidationWorker {
	if w.root != nil {
		return w.root
	}
	return w
}

// serverID is the checker server this worker works for: 1 for the worker as built, which works for the first server.
func (w *EmailValidationWorker) serverID() int {
	if w.server < 1 {
		return domain.EmailValidationFirstServerID
	}
	return w.server
}

// forServer is a worker for one server of the list: the same code with that server's repository (and the fact whether another server can
// ask, R6) and its own logger, which names the server (its id and name) when more than one is configured. No address, no token.
func (w *EmailValidationWorker) forServer(id int, peers bool, settings *domain.EmailValidationSettings) *EmailValidationWorker {
	root := w.rootOf()
	log := root.logger
	if label := settings.ServerLabel(id); label != "" {
		log = log.WithField("server", label)
	}
	return &EmailValidationWorker{
		service: root.service, repo: root.repo.ForServer(id).WithPeers(peers), checker: root.checker, importer: root.importer, logger: log,
		now: root.now, interval: root.interval, probeTimeout: root.probeTimeout, server: id, root: root,
	}
}

// flight is the single flight of a workspace and a server inside the process: a pass of that server waits for the one before it.
func (w *EmailValidationWorker) flight(workspaceID string, server int) func() {
	root := w.rootOf()
	key := fmt.Sprintf("%s|%d", workspaceID, server)
	root.mu.Lock()
	m := root.flights[key]
	if m == nil {
		m = &sync.Mutex{}
		root.flights[key] = m
	}
	root.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// serverView is what a pass knows about every server of the list: which can ask, and the starts of the last hour.
type serverView struct {
	settings *domain.EmailValidationSettings
	now      time.Time
	facts    map[int]domain.EmailValidationServerFact
	// able are the servers that can ask: in the settings, switched on, not blocked by a fault, and not stranded (its address on the block list for
	// an hour, or only failures for an hour). A server that only rests (a stopped lane) can ask: its people wait for it as before.
	able   map[int]bool
	starts map[int]map[string][]time.Time
}

// serverViewOf reads what the pass needs to know about the servers: one query for their rows, and for the starts of the last hour when there is
// more than one server (R12). With one server configured it reads only the first query, and says so by a view whose only server is able.
func (w *EmailValidationWorker) serverViewOf(ctx context.Context, workspaceID string, settings *domain.EmailValidationSettings) (*serverView, error) {
	root := w.rootOf()
	now := root.now()
	facts, err := root.repo.ServerFacts(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	v := &serverView{settings: settings, now: now, facts: map[int]domain.EmailValidationServerFact{}, able: map[int]bool{}}
	for _, f := range facts {
		v.facts[f.Server] = f
	}
	for _, id := range settings.ServerIDs() {
		f := v.facts[id]
		v.able[id] = settings.Enabled && settings.ServerOn(id) && !f.Blocked && f.StrandedWhy(now) == ""
	}
	if settings.ServerCount() > 1 {
		if v.starts, err = root.repo.ProviderStarts(ctx, workspaceID, now.Add(-emailValidationLevelWindow)); err != nil {
			return nil, err
		}
	}
	return v, nil
}

// othersAble says another server than this one can ask right now: R6's "another server still able to ask". A server whose Microsoft lane rests
// does not count: it asks no second check of that lane until it goes on.
func (v *serverView) othersAble(self int) bool {
	for id, able := range v.able {
		if id != self && able && !v.facts[id].MailStopped {
			return true
		}
	}
	return false
}

// ableServers are the ids of the servers that can ask, in order.
func (v *serverView) ableServers() []int {
	var out []int
	for id, able := range v.able {
		if able {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// canAskProvider says server id can ask the provider (a pace key) now, for the split of R12: it can ask at all, its address is not listed, it is not
// waiting after it was found down (G4: its 60 seconds of R13 are in force, as the rest of R14 is one too, and its tries in them are no asking), the lane
// of the provider is not stopped, and, for a server other than the one asking, it started something in the last five minutes (a server that started
// nothing for five minutes while it had work is not asking, and holds nobody back).
func (v *serverView) canAskProvider(id int, key string, self int) bool {
	if !v.able[id] {
		return false
	}
	f := v.facts[id]
	if f.IPListedAt != nil {
		return false
	}
	if f.DownUntil != nil && v.now.Before(*f.DownUntil) {
		return false
	}
	switch key {
	case domain.EmailValidationPaceMicrosoftMail:
		if f.MailStopped {
			return false
		}
	case domain.EmailValidationGroupMicrosoft:
		if f.WebStopped {
			return false
		}
	}
	if id == self {
		return true
	}
	return f.LastStartedAt != nil && v.now.Sub(*f.LastStartedAt) < emailValidationPeerIdle
}

// providerKeys are the pace keys every provider is counted under.
func providerKeys() []string {
	return append(slices.Clone(domain.EmailValidationGroupsInOrder), domain.EmailValidationPaceMicrosoftMail)
}

// heldProviders are the providers server self leaves aside for this turn (R12: every provider is split equally over the servers that can ask it).
// Self is held on a provider while its starts of it are 3 or more ahead of those of a server that can ask it now, counted since both could ask it
// (askingSince, kept per workspace, server and provider: after a stop, a rest, a switch-off or a fault the count begins anew, so the one that went on
// is not held back to let the other catch up), at most over the last hour. With three servers, 3 ahead of the one that has asked it least: thirds.
// When no other server can ask the provider there is no such limit, and self keeps its own pace: pace starts are counted per server, so it never takes
// over the share of one that is not asking. It takes the next provider instead and idles only when there is none.
func (w *EmailValidationWorker) heldProviders(workspaceID string, v *serverView, self int) map[string]bool {
	if v == nil || v.settings.ServerCount() < 2 {
		return nil
	}
	root := w.rootOf()
	held := map[string]bool{}
	root.mu.Lock()
	defer root.mu.Unlock()
	for _, id := range v.settings.ServerIDs() {
		for _, key := range providerKeys() {
			k := fmt.Sprintf("%s|%d|%s", workspaceID, id, key)
			if v.canAskProvider(id, key, self) {
				if _, ok := root.askingSince[k]; !ok {
					root.askingSince[k] = v.now
				}
			} else {
				delete(root.askingSince, k)
			}
		}
	}
	since := func(id int, key string) time.Time {
		return root.askingSince[fmt.Sprintf("%s|%d|%s", workspaceID, id, key)]
	}
	countSince := func(id int, key string, at time.Time) int {
		n := 0
		for _, t := range v.starts[id][key] {
			if !t.Before(at) { // a start in the very pass that began the count is the count's first
				n++
			}
		}
		return n
	}
	for _, key := range providerKeys() {
		if !v.canAskProvider(self, key, self) {
			continue
		}
		for _, other := range v.settings.ServerIDs() {
			if other == self || !v.canAskProvider(other, key, self) {
				continue
			}
			from := v.now.Add(-emailValidationLevelWindow)
			for _, t := range []time.Time{since(self, key), since(other, key)} {
				if t.After(from) {
					from = t
				}
			}
			if countSince(self, key, from)-countSince(other, key, from) >= emailValidationLevelLead {
				held[key] = true
			}
		}
	}
	return held
}

// releaseStranded gives back the people of every server that can not ask (R10), when another server can: a server that is not in the settings
// any more, is switched off or is blocked by a fault, whose address has been on the block list for more than an hour, or that has had only
// failures for an hour. What a pause does today for that server (what it learned is forgotten, the people who wait on an answer of it are ordinary
// again, second waits are second checks again with their note), plus its confirmed ones (first: ordinary waiting again; second: a second check again with
// its note, due now). One cheap query in every pass, that finds nothing when there is nothing. Its notes stay and its lease simply ends. A server that
// rests is one too (R14: a rest is what StrandedWhy says first), so its people are given back at once, by the pass of the server that goes on. A pass reads
// which servers can ask when it begins, so a server that begins its rest during ANOTHER server's pass is handed over at the next pass (about two seconds
// later), not in the one that was already running. With no other server able to ask this does nothing at all: the way it always was.
func (w *EmailValidationWorker) releaseStranded(ctx context.Context, workspaceID string, v *serverView, logged logger.Logger) {
	root := w.rootOf()
	able := v.ableServers()
	if len(able) == 0 {
		return
	}
	if len(v.facts) < 2 && v.settings.ServerCount() < 2 {
		return // no other server ever had a row: nobody can be waiting on one
	}
	gone, err := root.repo.ServersLeftWithPeople(ctx, workspaceID, able)
	if err != nil {
		logged.WithField("error", err.Error()).Warn("Email validation could not look for people who wait on a server that cannot ask")
		return
	}
	for _, id := range gone {
		released, err := root.repo.ForServer(id).ReleaseServer(ctx, workspaceID, root.now())
		if err != nil {
			logged.WithField("error", err.Error()).Warn("Email validation could not give back the people of a server that cannot ask")
			continue
		}
		label := fmt.Sprintf("server %d", id)
		if e, ok := v.settings.ServerEntry(id); ok {
			label = e.Label()
		}
		logged.WithField("server", label).WithField("released", released).Warn("Email validation gave back the people who waited on an answer of a server that cannot ask: they are asked again by the others")
	}
}

// probeServers is the probe part of a pass: every switched-on server once, side by side, returning when all are done. With one server configured it
// is the first server's lanes, the way it always was.
func (w *EmailValidationWorker) probeServers(ctx context.Context, workspaceID string, vc *validationContext, logged logger.Logger, works func(server int) bool) {
	settings := vc.settings
	if settings.ServerCount() == 1 {
		if works(domain.EmailValidationFirstServerID) && settings.ServerOn(domain.EmailValidationFirstServerID) {
			asking := w
			if v, err := w.serverViewOf(ctx, workspaceID, settings); err == nil {
				w.releaseStranded(ctx, workspaceID, v, logged)
				// B10: a person owed a proof by a server that is not in the settings any more is nobody's hold: told which servers can ask, the claim
				// leaves a person aside only while the server it is owed to is one of them.
				asking = w.withAbleServers(v.ableServers())
			}
			asking.probeLanes(ctx, workspaceID, vc, logged)
		} else if v, err := w.serverViewOf(ctx, workspaceID, settings); err == nil {
			w.releaseStranded(ctx, workspaceID, v, logged)
		}
		return
	}
	var wg sync.WaitGroup
	for _, id := range settings.ServerIDs() {
		if !works(id) {
			continue
		}
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			w.probeOneServer(ctx, workspaceID, vc, id, logged)
		}(id)
	}
	wg.Wait()
}

// probeOneServer is one pass of one server's lanes, in a worker bound to that server, under the single flight of the workspace and the server.
func (w *EmailValidationWorker) probeOneServer(ctx context.Context, workspaceID string, vc *validationContext, id int, logged logger.Logger) {
	root := w.rootOf()
	settings := vc.settings
	if !settings.ServerOn(id) {
		// Switched off, or taken out: nothing of it is asked. The people who wait on it are given back by the servers that can ask.
		if v, err := root.serverViewOf(ctx, workspaceID, settings); err == nil {
			root.releaseStranded(ctx, workspaceID, v, logged)
		}
		return
	}
	unlock := root.flight(workspaceID, id)
	defer unlock()
	if ctx.Err() != nil {
		return
	}
	v, err := root.serverViewOf(ctx, workspaceID, settings)
	if err != nil {
		logged.WithField("error", err.Error()).Error("Email validation could not read the state of its servers")
		return
	}
	bound := root.forServer(id, v.othersAble(id), settings)
	// B10: the people owed a proof by a server that can not ask any more are left to nobody: told which servers can ask, the claim leaves a person aside
	// only while the server it is owed to is one of them.
	bound.repo = bound.repo.WithAbleServers(v.ableServers())
	bound.able = v.ableServers()
	boundSettings := settings.ForServer(id)
	bvc := &validationContext{workspace: vc.workspace, settings: boundSettings, loc: vc.loc, held: root.heldProviders(workspaceID, v, id)}
	boundLog := logged
	if label := settings.ServerLabel(id); label != "" {
		boundLog = logged.WithField("server", label)
	}
	if id != domain.EmailValidationFirstServerID {
		if err := bound.repo.EnsureServer(ctx, workspaceID); err != nil {
			boundLog.WithField("error", err.Error()).Error("Email validation could not make the state of its server")
			return
		}
	}
	root.releaseStranded(ctx, workspaceID, v, boundLog)
	bound.probeLanes(ctx, workspaceID, bvc, boundLog)
}

// serverLoop is one loop of one server that is not the first: it runs a pass every interval on the workspace as the list last saw it, until its
// context ends (the server was switched off or taken out, or the worker's context ended).
func (w *EmailValidationWorker) serverLoop(ctx context.Context, workspaceID string, id int) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			workspace := w.latestWorkspace(workspaceID)
			if workspace == nil {
				return
			}
			vc := newValidationContext(workspace)
			if !vc.settings.Ready() || ctx.Err() != nil {
				continue
			}
			w.probeOneServer(ctx, workspaceID, vc, id, w.logger.WithField("workspace_id", workspaceID))
		}
	}
}

// latestWorkspace is the workspace as the list last saw it.
func (w *EmailValidationWorker) latestWorkspace(id string) *domain.Workspace {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.latest[id]
}

type loopKey struct {
	workspace string
	server    int
}

// reconcileLoops starts the loops of the servers (other than the first, which the worker's own loop works) that are switched on in the settings of
// the workspaces of the list, and ends those of servers that are switched off or taken out, or of workspaces that left the list. It follows the
// settings within the time the list of workspaces is kept (workspaceListTTL), with no restart.
func (w *EmailValidationWorker) reconcileLoops(ctx context.Context, wg *sync.WaitGroup, loops map[loopKey]context.CancelFunc, workspaces []*domain.Workspace) {
	w.mu.Lock()
	w.latest = map[string]*domain.Workspace{}
	for _, workspace := range workspaces {
		w.latest[workspace.ID] = workspace
	}
	w.mu.Unlock()
	want := map[loopKey]bool{}
	for _, workspace := range workspaces {
		settings := newValidationContext(workspace).settings
		if !settings.Ready() {
			continue
		}
		for _, id := range settings.ServerIDs() {
			if id != domain.EmailValidationFirstServerID && settings.ServerOn(id) {
				want[loopKey{workspace.ID, id}] = true
			}
		}
	}
	for key, stop := range loops {
		if !want[key] {
			stop()
			delete(loops, key)
		}
	}
	for key := range want {
		if _, running := loops[key]; running {
			continue
		}
		loopCtx, stop := context.WithCancel(ctx)
		loops[key] = stop
		wg.Add(1)
		go func(key loopKey) {
			defer wg.Done()
			w.serverLoop(loopCtx, key.workspace, key.server)
		}(key)
	}
}

// holdDown is what a server does when it is found down (R13): its next question waits 60 seconds, its own lease held. An additional server
// always does, and so does the first when more than one server is configured; with one server nothing is held (and nothing else is written), the
// way it always was. text is what failed (never an address or a token); it is recorded as the server's last error, which is what shows a server
// that has had only failures for an hour (R10).
func (w *EmailValidationWorker) holdDown(ctx context.Context, workspaceID string, vc *validationContext, text string) {
	if w.serverID() == domain.EmailValidationFirstServerID && vc.settings.ServerCount() < 2 {
		return
	}
	if text != "" {
		if err := w.repo.RecordProbeResult(ctx, workspaceID, w.now(), text); err != nil {
			w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record a probe failure")
		}
		w.service.noteReachability(workspaceID, vc.settings, false, text)
	}
	if err := w.repo.HoldServer(ctx, workspaceID, w.now().Add(emailValidationServerDownWait)); err != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not hold its lease after its server was found down")
	}
}

// othersAbleNow says, from the servers' rows alone, that a server other than self can ask right now (R6): in the settings, switched on, not blocked by
// a fault, its address not on the block list for more than an hour, no failures only for an hour, and its Microsoft lane not resting. It reads the same
// rule as the worker's view and the status (EmailValidationServerFact.StrandedWhy), from the same columns.
func (s *EmailValidationService) othersAbleNow(ctx context.Context, workspaceID string, settings *domain.EmailValidationSettings, self int) bool {
	if settings == nil || settings.ServerCount() < 2 {
		return false
	}
	facts, err := s.repo.ServerFacts(ctx, workspaceID)
	if err != nil {
		return false // the safe reading: nobody else is counted on, and the second checks are moved as they always were
	}
	now := s.now()
	for _, f := range facts {
		if f.Server == self || !settings.Enabled || !settings.ServerOn(f.Server) || f.Blocked || f.MailStopped {
			continue
		}
		if f.StrandedWhy(now) != "" {
			continue
		}
		return true
	}
	return false
}
