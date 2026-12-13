# B1: one send decision (issue #112). Build A, 13 Dec 2026. Approved by the lead the same day.

Goal (Adrian, 13 Dec): one place decides whether an email may go, and every waiting email carries its reason and "until".
Read for it: Build B's nf-why-no-email-build.md and the agreed codes, Console's queue design (Figma 42-2202, C:\Claude\crm-console\
C-queue-*.png), nf-queue-groups.md, my list of checks (crm-review/build-a.md, part 6). Code read at c0ec134d plus the v59 branch.

## What is wrong today
The same question is answered in four places: the pool when an email is queued, the fetch in SQL, the last look in Go, and soon "why" in a
file of its own. SQL and Go have to say the same and once didn't (#83: by day nothing but Welcome would have left). The reason is found and
thrown away: a line in the log, or a text in last_error.

## The idea
1. **Waiting emails fall into few groups.** All emails with the same integration, sender domain, mail provider and campaign get the same
   answer. On live Kanga 15,166 emails are 14 groups. So decide per group, in Go, and let the fetch take only the groups that may go. The night
   pause's CASE, the excluded domains, groups and pairs disappear from the SQL. There is no second copy left that could disagree.
2. **One function**, internal/domain/send_decision.go, pure, no database:
   `DecideSend(facts, question) -> []Wait{Code, Until}`, empty = may go. One ordered list of checks; each check says what it needs to
   know. Facts = what one round has read (records, limits, pause settings, counters, breaker). Question = the group, or one email.
3. **The same function is asked three times:** for every group before the fetch, for the one email right before it leaves, and for each
   sender of a pool when a flow or broadcast picks one (then only the checks about the sender: switched off, held, day spent).
4. **The answer is kept on the email.**

## The checks, in order, with the codes already agreed with the Console
| # | Code | About | Until |
|---|---|---|---|
| 1 | not_due | the email | its time |
| 2 | held_by_hand, not_checked, microsoft_backlog (B7) | the email | a person or the checker lifts it |
| 3 | integration_off | integration | nobody knows |
| 4 | domain_held (detail: by a person, block list, 5% stop) | domain | 5% stop: the reset |
| 5 | marketing_paused | everything | nobody knows |
| 6 | night_pause | campaign, sender, workspace | end of the pause |
| 7 | warmup_not_judged | domain | a minute |
| 8 | domain_day_spent | domain | when the oldest send leaves the 24 hours |
| 9 | provider_share_full (v59), unchecked_share_full (next) | domain + class | same, or the next quarter hour |
| 10 | provider_errors | integration | end of the pause of a minute |
| 11 | provider_slowdown, provider_room_full, domain_room_full | integration, domain + provider | the next quarter hour |
| 12 | others_ahead | the email | an estimate, see below |
Not waits but ends, only at the last look, as today: journey ended, sender gone (or moved), address on the block list.
A fact that can't be read is an answer: code `unknown`, the email waits. That is #86's rule for everything. **This changes one thing on
purpose:** the pool sends as if nothing were held when its read fails; from now on that step waits and looks again.

## On the email (one migration, number after v59 and the unchecked share)
- `wait_reason`, `wait_until`, `wait_since`; `hold_reasons` (a list, because the checker and a person can both hold one email), `held_by`,
  `held_note`. No side table, so nf-queue-groups.md's email_queue_holds is not built.
- `dest_group`: the mail provider as a generated column, like sender_domain in v59.
- Index for the groups: (integration_id, sender_domain, dest_group, source_type, source_id) where the email waits.
**Who writes the reason.** Not the fetch: 15,000 rows a second would be too much. Once a minute a step compares each group's decision with
the one written last and updates only the groups that changed, 5,000 rows at a time, skipping locked rows. The last look writes its reason
at once. Reasons that flip every quarter hour (11) are written as one code, `waiting_turn`, with the room's detail in the live answer only.
So a row changes a few times a day: pause on, pause off, day spent, next day. A new email has a reason within a minute.
**others_ahead, until:** due emails ahead in the same domain divided by its room per hour. Shown as "about", never as a promise.

## What the screens get
- Queue: one grouped read (domain, reason, count, oldest). "Held" = 2 and 4, "Waiting for its turn" = the rest, as in the design.
- Why no email: the same function for one person's emails, all reasons in order. **Build B's queue/why.go isn't needed**; their answer
  around it (blocked, journeys, last email, headline) stays and calls this. Please tell them before they build more of that file.
- Hold and release by group: one route each, on the new columns (B7). The emails at year 2099 (3,341) move into hold_reasons in the same
  release, by Ops, and the trigger goes (D3).

## How we know it sends the same emails
1. A table test: every combination of facts, the new function against the functions of today (NightPauseInForce, CheckSenderEligibility,
   the throttle's answers). They stay until the switch.
2. Two simulated weeks on a real PostgreSQL, old and new with the same mail, clock and settings: the same emails, the same minute.
   Settings: three warming domains, two others, pause at all levels, limits, a stop, a hold, a provider off, a read that fails.
3. **In shadow on the live system for at least a day:** the old way sends; the new one only answers, and the differences are counted by
   code. No address in a log. Zero unexplained differences, then the switch in the next release. This costs a release and is worth it.
4. 60,000 waiting emails of 10 kB: groups read plus fetch under 50 ms per round, the minute's step under 2 s, every row has a reason.
5. Every check taken out once; a test must fail on the real database.
6. The old code goes in the switch's change: excludedFilter, nightPauseExclusion, the pair filter, BlockedDomains/Pairs/RefusedBy,
   checkSenderDomainState, checkNightPause, poolSenderEligibility, the held list of the broadcast pool.

## In what pieces
| PR | What | Migration |
|---|---|---|
| B1a | the function, the facts of a round, table test and simulated weeks; nothing uses it | no |
| B1b | columns, the minute's step, shadow beside the old fetch | yes |
| B1c | the switch, the old code out, grouped read for the Queue | no |
| B7 | hold and release on the columns; Ops moves the 2099 rows | no |
B2 then moves the integration's 15-minute limits and slowdowns onto v59's counter (facts for 9 and 11 become one kind). B3 picks the sender
between the group's decision and the last look: the pool's senders are asked with the same function, so "which sender is free" is known.

## Days (estimates, not promises)
v59: 16-17 Dec. Unchecked share: 18 Dec. B1a: 18 Dec, beside it. B1b live: 20 Dec. B1c: 22 Dec, if the shadow is clean. B7: 23 Dec.
B2 and B3 after Christmas. So the Queue screen's numbers are right from B1b, and its Release button works from B7.
**R5 on 18 Dec holds for the reply address** (small, a builder of its own). **The split of the day does not:** it needs the "first email"
mark of the unchecked share, and a soft limit is a few lines in the new decision but a second fetch in the old one. I'd put it into B2.

## Decided by the lead, 13 Dec
Yes to all: a reason at most a minute old on the screen, exact at the last look; the pool waits when its read fails; at least a day in shadow
with zero unexplained differences before the switch; the split of the day moves into B2 (no big list starts the cold flow before it is live).
B1a starts beside v59, never ahead of it. This brief goes into docs/ with B1a. Build B does not build queue/why.go and calls DecideSend.
Old code: B1a and B1b remove nothing and say so, naming B1c; B1c removes what "How we know" point 6 lists; the trigger and the side
tables on the box go with B7 and issue #101.

## Measured (Ops, live Kanga, 13 Dec 01:38Z)
**14 groups** for 15,166 waiting emails, the biggest 3,635, none under 10. So deciding per group is cheap, campaign can stay in the group,
and the minute's step has 14 decisions to compare. Reading it took 4.8 s, because the sender and provider come out of the payload or are
worked out per row. With the two columns and the index that goes; the test of 60,000 rows has to show it. The numbers will grow with more
campaigns and lists: the tests use 14, 300 and 2,000 groups.
