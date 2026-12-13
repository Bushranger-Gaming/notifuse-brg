package service

import (
	"context"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The servers of the status (part 2 of several checker servers). The fields the status always had
// are what they were: overall numbers where they are numbers (the probes of today over all servers,
// the capacity and the pace of the switched-on ones together, the daily cap one number) and the
// first server's reading where they are one server's (the block lists, the reachability, the last
// test). What each server is and does is in `servers`, one entry per server, no secret and no
// endpoint path beyond the host in any of them.

// serverStatuses builds the status of every checker server: those in the settings (the first one
// included) and any other that left a row behind (taken out with people waiting: its entry says so).
// The split of the checks of today per provider and server is judged on STARTS, the answers beside
// them (a server that asks and gets silence is not one that asks less), with the final noes so that
// bounces can be split by server later.
func (s *EmailValidationService) serverStatuses(ctx context.Context, vc *validationContext, now time.Time) ([]domain.EmailValidationServerStatus, int, int) {
	settings := vc.settings
	day := vc.day(now)
	facts, err := s.repo.ServerFacts(ctx, vc.workspace.ID)
	if err != nil {
		s.logger.WithField("workspace_id", vc.workspace.ID).WithField("error", err.Error()).Warn("Email validation could not read the state of its servers")
		return nil, 0, 0
	}
	byID := map[int]domain.EmailValidationServerFact{}
	for _, f := range facts {
		byID[f.Server] = f
	}
	days, err := s.repo.ServerDayCounts(ctx, vc.workspace.ID, day)
	if err != nil {
		s.logger.WithField("workspace_id", vc.workspace.ID).WithField("error", err.Error()).Warn("Email validation could not read the day counts of its servers")
		days = map[int]map[string]domain.EmailValidationServerDayCount{}
	}
	waiting, err := s.repo.WaitingOnServers(ctx, vc.workspace.ID)
	if err != nil {
		s.logger.WithField("workspace_id", vc.workspace.ID).WithField("error", err.Error()).Warn("Email validation could not count the people who wait on a server")
		waiting = map[int]int{}
	}
	var starts map[int]map[string][]time.Time
	if settings.ServerCount() > 1 {
		starts, _ = s.repo.ProviderStarts(ctx, vc.workspace.ID, now.Add(-time.Hour))
	}

	// The entries: every server of the settings, and any row of a server that left the settings.
	entries := settings.AllServers()
	inSettings := map[int]bool{}
	for _, e := range entries {
		inSettings[e.ID] = true
	}
	for id := range byID {
		if !inSettings[id] {
			entries = append(entries, domain.EmailValidationServer{ID: id})
		}
	}
	out := make([]domain.EmailValidationServerStatus, 0, len(entries))
	probesToday, capacity, pace := 0, 0, 0
	for _, e := range entries {
		f := byID[e.ID]
		bound := settings.ForServer(e.ID) // nil for a server that left the settings
		entry := domain.EmailValidationServerStatus{
			ID: e.ID, Name: e.Name, On: e.On() && inSettings[e.ID],
			LastSuccessAt:   f.LastSuccessAt, LastError: f.LastError, LastErrorAt: f.LastErrorAt,
			ListedAt: f.IPListedAt, WaitingForSecondCheck: waiting[e.ID],
		}
		if bound != nil {
			entry.ChecksPerMinute = bound.MailLanePerMinuteOf()
			entry.ProbeIP = probeIPOf(bound)
		}
		if f.Day == day {
			entry.ChecksToday = f.ProbesToday
		}
		entry.CanAsk, entry.WhyNot = serverCanAsk(settings, e, f, inSettings[e.ID], now)
		// Today's numbers per provider, and the final noes over all of them.
		if perProvider := days[e.ID]; len(perProvider) > 0 {
			entry.Providers = map[string]domain.EmailValidationServerProviderDay{}
			for _, key := range providerKeys() {
				c := perProvider[key]
				entry.Providers[key] = domain.EmailValidationServerProviderDay{Starts: c.Starts, Answers: c.Answers, Noes: c.Noes}
				entry.NoesToday += c.Noes
			}
		}
		// Its stopped lanes with their until, and its controls, off its own row.
		if bound != nil {
			if gate, err := s.repo.ForServer(e.ID).GateState(ctx, vc.workspace.ID, day); err == nil {
				entry.MicrosoftLane = laneStopOf(gate, bound)
				entry.MicrosoftMailLane = mailLaneStopOf(gate, bound)
				controls := &domain.EmailValidationServerControls{}
				if gate.MailControl.State != "" || gate.MailControl.Since != nil || gate.MailControl.UnreliableAt != nil {
					controls.MailControl = &domain.EmailValidationServerControl{State: gate.MailControl.State, Since: gate.MailControl.Since, UnreliableAt: gate.MailControl.UnreliableAt}
				}
				if gate.HotmailControl.State != "" || gate.HotmailControl.Since != nil || gate.HotmailControl.UnreliableAt != nil {
					controls.HotmailControl = &domain.EmailValidationServerControl{State: gate.HotmailControl.State, Since: gate.HotmailControl.Since, UnreliableAt: gate.HotmailControl.UnreliableAt}
				}
				if controls.MailControl != nil || controls.HotmailControl != nil {
					entry.Controls = controls
				}
			}
		}
		// Who it waits for, per provider (R12 shown), and its own speed of the last hour.
		if settings.ServerCount() > 1 {
			own := 0
			for _, key := range providerKeys() {
				mine := len(starts[e.ID][key])
				own += mine
				var waitsFor []int
				for _, other := range entries {
					if other.ID == e.ID || !serverAsksProviderNow(settings, other, byID[other.ID], key, now) {
						continue
					}
					if mine-len(starts[other.ID][key]) >= emailValidationLevelLead {
						waitsFor = append(waitsFor, other.ID)
					}
				}
				if len(waitsFor) > 0 {
					p := entry.Providers[key]
					p.WaitsFor = waitsFor
					if entry.Providers == nil {
						entry.Providers = map[string]domain.EmailValidationServerProviderDay{}
					}
					entry.Providers[key] = p
				}
			}
			if own > 0 {
				entry.AvgSecondsPerCheckLastHour = int(time.Hour / time.Duration(own) / time.Second)
			}
		}
		// The overall numbers: the servers that are on add their pace and their count of the day.
		if e.On() && inSettings[e.ID] && bound != nil {
			pace += bound.MailLanePerMinuteOf()
			if f.Day == day {
				probesToday += f.ProbesToday
			}
		}
		out = append(out, entry)
	}
	if settings.DailyCap > 0 && settings.DailyCap < pace*24*60 {
		capacity = settings.DailyCap
	} else {
		capacity = pace * 24 * 60
	}
	return out, probesToday, capacity
}

// serverCanAsk says whether a server could ask now, and why not in words (no address, no token): it
// is in the settings, the validator and its own switch are on, no fault blocks it, its address has
// not been on the block list for more than an hour, and it has not had only failures for an hour
// (R10; the worker holds the same rule, with one more thing it keeps in its own memory).
func serverCanAsk(settings *domain.EmailValidationSettings, e domain.EmailValidationServer, f domain.EmailValidationServerFact, inSettings bool, now time.Time) (bool, string) {
	if !inSettings {
		return false, "taken out of the settings; the people who waited on it were given back"
	}
	if !settings.Enabled {
		return false, "the validator is switched off"
	}
	if !e.On() {
		return false, "switched off"
	}
	if f.Blocked {
		return false, "stopped by a fault: a successful Test connection clears it"
	}
	if f.IPListedAt != nil && now.Sub(*f.IPListedAt) > emailValidationStrandedAfter {
		return false, "its address has been on the block list for more than an hour"
	}
	failing := f.LastErrorAt != nil && (f.LastSuccessAt == nil || f.LastErrorAt.After(*f.LastSuccessAt))
	if failing {
		base := f.LastSuccessAt
		if base == nil {
			base = f.LastErrorAt
		}
		if now.Sub(*base) > emailValidationStrandedAfter {
			return false, "only failures for over an hour"
		}
	}
	return true, ""
}

// serverAsksProviderNow says, for the status, whether a server is asking a provider now: it can ask
// at all, its address is not listed, the provider's lane is not stopped, and it started something in
// the last five minutes (a server that started nothing for five minutes holds nobody back, R12).
func serverAsksProviderNow(settings *domain.EmailValidationSettings, e domain.EmailValidationServer, f domain.EmailValidationServerFact, key string, now time.Time) bool {
	if !settings.Enabled || !e.On() {
		return false
	}
	if f.IPListedAt != nil {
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
	return f.LastStartedAt != nil && now.Sub(*f.LastStartedAt) < emailValidationPeerIdle
}
