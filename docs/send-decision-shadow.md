# Build B1b: the send decision in shadow (issue #112)

Repo: the Notifuse fork, Go server, trunk brg-main. Your branch is made from it. Build exactly the brief under "THE BRIEF" below; the notes under "NOTES" say what the readers of B1a found and
must not happen here. B1a is on the trunk: docs/send-decision.md, internal/domain/send_decision.go, internal/service/queue/send_facts.go and their tests. Read those first, then
internal/service/queue/worker.go (processWorkspace, processLane, the last look: checkNotSuppressed, checkNotOptedOut, checkSenderDomainState, checkNightPause, checkUncheckedFirst, Handoff,
every releaseClaim) and internal/service/automation_node_executor.go (poolSenderEligibility) with the broadcast's pool.
First commit: the brief as docs/send-decision-shadow.md.

## Build
1. Facts without reads of its own. The worker's round hands its reads (roundReads) to the shadow. buildSendFacts and its copy of the throttle must take those reads, copy only the buckets of the
   asked workspace and its integrations, and start no day bucket, no snapshot and no log mark. decideRound stays for the tests of B1a; the shadow does not use it.
2. internal/service/queue/send_shadow.go: the comparison for moments 1 to 4 and the fifth number; counts in memory; one flush a minute, one statement; the groups read once a minute in a goroutine
   beside the round with a limit of 2 seconds; started and stopped like refreshUncheckedMarks (one at a time per workspace, the loop waits for it at the end). recover() around everything the send's path
   calls, counted as `shadow_failed`.
   - Moment 1 right before Handoff's provider call, with facts made once per lane per round and the email's own place already taken into account: the email that leaves holds a place in the buckets itself, so ask
     with the copy made before it took its place, or give its place back in the copy. Say in a comment which, and test it at a limit of 1.
   - Moment 2 at every place where a claim is given back: the reason in words becomes one of the codes, in one table.
   - Moment 3: the groups (integration, sender_domain, destination group, source type, source id, unchecked_first) of waiting emails; the old answer is what the fetch of this round left out and by which rule, built from the lane's
     own excluded groups, domains, pairs and night filter, not worked out again.
   - Moment 4 for the flow's pool and the broadcast's pool, through one small interface given to them; with the shadow off nothing is called.
   - Fifth number `one_clock`: per sender and hour, how many emails one clock would have allowed more or fewer. One clock = the limit counted from the last reset (22:00 UTC or what the rules say) instead of the last 24 hours, at the same pace.
     Counted only, never mixed with the differences.
3. Known differences by name exactly as in the brief, decided from facts, not guessed from a text. Everything else is `unexplained`.
4. Table send_decision_differences (workspace database): hour, moment, old_code, new_code, name, count, last_at, example_entry_id, example_facts JSONB; unique on (hour, moment, old_code, new_code, name); and
   send_decision_questions (hour, moment, asked, emails_sent). Migration with the next free number (look at internal/migrations, add to config VERSION, init.go for fresh workspaces, the tests that name the highest migration);
   the migration is your LAST commit, alone, so that its number can be changed at the merge. Rows older than 14 days are deleted by the flush, once an hour.
5. Sending rule `decision_shadow`: "off" (default) or "on", validated, in openapi yaml, in GET/UPDATE of the sending rules, read only there: a save of the rules or of the workspace never changes it (the stored word stays, as the pause of all marketing does), and only `POST /api/sendDecision.setShadow` does. Counts from the next round.
6. Route GET /api/sendDecision.differences (owner or API key with the right that reads sender domains): the last 14 days by hour, totals by name, the newest example of each unexplained kind, the hours with zero questions while emails were
   sent. openapi yaml. It reads two small tables; no work on the queue.
7. One structured log line, level error, `event` `send_decision_unexplained`, the first time an unexplained kind appears in an hour after an hour without it; and `event` `send_decision_silent` when the shadow is on, emails were sent in a
   full hour and no question was asked. Once each, not every minute; `..._back` when it is over.

## Tests
- The four honesty points of the brief, all on a real PostgreSQL: each check of DecideSend taken out once is found as unexplained (do it through a test hook that drops one code from the answer, not by editing the code); the 14 simulated days with the shadow on and off
  give the same emails in the same minutes and zero unexplained; the live state is the same field by field after every round; slow database, failing flush and a panic in the function: the emails still go.
- Moment 1 at a limit of 1, at the last place of the day, of the window and of both shares.
- example_facts holds no "@", no name and no address, for every kind of difference (assert on the stored JSON).
- The cost on the real worker at 15,000 and 60,000 waiting emails of 10 kB: round time with the shadow off and on, five rounds each, in the report; a test that fails over 5% (the gate is 2%, judged from the report).
- The switch: off asks nothing (a mock store with no expectations), on, off again in the middle.
- The route: rights, empty, with rows. The migration twice, and on a database with rows.

## Rules
- The repo's style; small files; comments say why. CHANGELOG under a new section for the next version after the top one: one entry, with Ops lines (what the migration does, that nothing starts until the rule is on, how to turn it on and off, what to look at).
- Commits small, plain English, no "Co-Authored-By", no mention of an AI or tool. Never push. No real people's data; addresses end in example.com / .net / .test.
- `export NOTIFUSE_TEST_PG_DSN="postgres://$PGUSER:$PGPASSWORD@$PGHOST:5432/postgres?sslmode=disable"`; a skipped database test counts as not run. Integration tests: `-tags integration,licdev`.
- Before the report: gofmt, go vet with the tags, the packages internal/domain, internal/service/queue (10 minutes), internal/service, internal/service/broadcast, internal/repository, internal/migrations, internal/http, config.
- If the brief and the code disagree, don't invent: write it under "Open" and build the rest.
- Report, at most 35 lines: files, each test with its numbers, the cost table, every difference the 14 days showed by name and count, Open, not done.

# NOTES
# Notes for B1b (columns, the minute's step, the shadow), from the readings of B1a, 13 Dec 2026

The shadow runs beside the live sending. It must change nothing there.
1. It makes no reads of its own. Give it the reads the worker's round made (roundReads) instead of calling decideRound's reads: senderDomainRecords,
   nightPauseRound and senderDomainCaps replace the worker's snapshots and log marks, senderDomainCaps and readyUncheckedDomains start day buckets of the
   live throttle. Two of them at once can put an older reading over a newer one.
2. The copy of the throttle: one copy per minute's step, only the workspace's own buckets (today every copy holds all workspaces, twice).
3. Decide per group, not per email (14 groups on live Kanga). The walk of the queue (others ahead) is quadratic when much is refused: count, don't collect.
   Prove it with 60,000 waiting emails: groups read plus decision under 50 ms, the minute's step under 2 s.
4. Compare in one moment: records, limits and buckets of the same round. Two reads that disagree (records say limit 0, the limits' last reading 100) must count
   as a difference, not be hidden.
5. The last look stays the one that decides. What only it knows: the person's check and deliveries right now (unchecked share), the unsubscribe, the block list, the
   pause that begins while an email waits for its place, the one probe after an open circuit. The shadow counts these apart, with their own names.
6. The 14-day test accepts "others ahead" for an email that did go, and explains a round in which the circuit opened. In the shadow both get counted by name; zero
   unexplained means zero besides these named ones.
7. Both sides use the round's window (2 seconds ahead) for "has a place". CheckSenderEligibility doesn't: 15,207 disagreements at the edge in 14 days, 1,809 emails sent
   back at the last look in 4 days. The switch (B1c) ends that; say the number before and after.
8. Two clocks for one limit (Ops 13 Dec 13:02Z, the lead): the day's limit counts the last 24 hours; the limit itself changes at 22:00Z; the pace is the limit shared over the open quarter
   hours (68 with the night pause), the same all day. After a slower day before, the limit is reached in the afternoon and comes free in the night pause. Nothing is lost, but nobody can see why.
   At least: domain_day_spent says "the day's limit is reached; N places come free in the next hour" (the oldest sends' times are in the bucket). Better: one clock; propose it with numbers.
   Our own test emails count in that limit.

# THE BRIEF
# B1b: the new decision runs beside the live sending and only compares (issue #112). Build A, 13 Dec 2026. For the lead's yes.

## In short
The old way sends, as today. The new function answers the same questions at the same moments, and every disagreement is counted. It can't send, hold or delay an
email. One small new table, the queue's table isn't touched, one switch turns it off at once. At least one full day on live, night pause and judging included; B1c only
after zero unexplained differences.

**One change to the approved plan, please decide (1):** the plan writes every waiting email's reason onto the email (three columns, an index, a step every minute). I measured what it costs
to work the reasons out when somebody looks: **about 20 ms for 15,000 waiting emails, 76 ms for 60,000**, plus 0.1 ms for the limits and 4 millionths of a second per group.
So the columns aren't needed. The Queue page and "why no email" ask the function directly, and the answer is exact instead of up to a minute old.
No table rewrite, no writing to 15,000 emails at every pause, no work for the trigger brg_bird_hold. What goes missing: "waiting since" for the reason itself; the page shows
since when the email waits. The list of holds on an email (B7) still needs its column, and comes with B7.

## What is compared
Three moments, all with the facts the worker's own round has just read. The comparison reads nothing of its own except the groups (3).
| | When | Old answer | New answer |
|---|---|---|---|
| 1 | an email leaves (right before the provider call) | it goes | DecideSend for this email: must be "may go" |
| 2 | an email is taken from the queue and put back | the reason it was put back with | the same reason must be in the new answer |
| 3 | once a minute, every group of waiting emails | left out of the fetch or not, and by which rule | the group's reasons |
| 4 | a flow or broadcast picks a sender | free or not, for each sender asked | DecideSend for the sender |

**Known differences, counted under their own names** (they are expected, and B1c ends or keeps them knowingly):
- `two_seconds`: the last look and the limit two seconds apart (#157);
- `pool_read_failed`: the pool goes on when its read fails (#158);
- `pool_count_older`: a flow's pool keeps its count of the day for half a minute, so near the limit it is a few emails behind;
- `not_read`: a limit of 0 that is really a failed read (#159);
- `last_look_only`: unsubscribed, on the block list, a check or delivery that came in since, the one test email after a pause for provider errors: only the last look knows these, and it stays;
- `not_compared`: no difference, but groups of waiting emails the minute could not compare, by why (no sender domain, no fresh round of their integration, behind others);
- `began_meanwhile`: a pause or a new day that began between the round's reads and the send.
Everything else is **unexplained** and is an error in the new function until shown otherwise. "Others are ahead" is not compared: it is an estimate for a screen, not a rule.

## Where the differences are stored
- Table `send_decision_differences`: hour, moment (1 to 4), old answer, new answer, name of the known difference or "unexplained", how many, when last, the id of one
  example email, and the facts of that example as JSON (limits, counts, states; no address, no name). One row per kind and hour, so a fault gives 24 rows a day, not 15,000.
- Beside it how many questions were asked in that hour. Zero differences with zero questions is not a pass.
- Read by one route for owners and API keys: the hours, the totals by name, and the last example of each unexplained kind. Ops and crm_verify read that; an unexplained difference is one
  alert, on change, once.
- B1c removes the table, the route and the comparison. Rows older than 14 days go by themselves.

## What it costs the worker (measured on micasa, 13 Dec)
| | 15,000 waiting | 60,000 waiting | How often |
|---|---|---|---|
| reading the groups | 20 ms | 76 ms | once a minute, beside the round, 2 s limit; a failure skips that minute and is counted |
| copy of the limits (8,280 entries) and the facts | 0.1 ms | 0.1 ms | once per round, once per minute |
| one decision | 0.004 ms | 0.004 ms | per email sent or put back, per group |
Writing: the counts are kept in memory and written once a minute, one statement. The comparison runs in its own goroutine; only the questions of moments 1 and 2 are asked in the send's
path (a pure calculation), and a panic there is caught, counted and changes nothing for the email. The build has to show these numbers again on the real worker, with the share
of a round's time, at 15,000 and 60,000. Over 2% of a round: not merged.

## The switch
Sending rule `decision_shadow`: `on` or `off`, default **off**. Ops turns it on through the API after the release and off at any time; it counts from the next round, no restart. Off means
no question is asked and nothing is written.

## How we know the comparison itself is honest
1. A wrong function must be found: in the tests every check is taken out of DecideSend once, and the comparison on a real database must report it, under "unexplained".
2. The 14 simulated days of B1a run with the shadow on: same emails, same minutes as with it off, zero unexplained.
3. With the shadow on, the live throttle, the breaker, the snapshots and the log marks are the same as with it off (compared field by field after every round).
4. A database that answers slowly, a failing write of the counts and a panic in the function: the emails still go.

## Order and size
1. B1b: this. One small table (migration; the number is taken at the merge). Release by itself or with other small things; nothing changes until Ops turns it on.
2. One to three days on live. I look every morning and send you the totals by name.
3. B1c: the switch to the new function, the old checks out, the Queue page's grouped read and "why no email" on it. That brief comes with the numbers of step 2.
Built by a subagent on micasa, read by me and Codex.

## Decided by the lead, 13 Dec
1. No reason columns; reasons are worked out when somebody looks. Condition for that route (it comes with B1c, not here): a page can't make the server do it every second, so a cache of a
   few seconds or a limit per caller, named in the PR.
2. Two full days on live: two nights, two judgings, one of them with a sender reaching its limit in the afternoon.
3. What one clock for the daily limit would change is counted as a fifth, separate number.
Conditions on this build: the switch stays off through the release and Ops turns it on by the lead's word, not before a quiet hour after it. The example row holds no address and no
name; a test asserts that its JSON holds no "@". The alert is on change, once, and also when the shadow is on and an hour has zero questions while emails were sent. Over 2% of a round's
time at 15,000 or 60,000: not merged.

# WHAT OPS READS, AND WHEN THE COMPARISON STOPS (added with the repairs of issue #172)

## Reading a day
`GET /api/sendDecision.differences` gives the totals by name, the newest example of each kind of unexplained difference and the silent hours. A clean day is **zero `unexplained` and a
`not_compared` that is near zero too**: a group the minute could not compare says nothing, and a day with most of its groups not compared proves little. `not_compared` has its reason in the
row's old code:
- `no_fresh_round_of_its_integration`: the integration had no round in the last three minutes (a sender that sends one email a minute has rounds with nothing due; the answer of its last round
  that fetched stands for it). Expected for slow senders; many of them in a busy integration is not.
- `behind_others`: the rows of the group wait behind others; the fetch neither left them out nor reached them.
- `no_sender_domain`: a row with no From address, which only the lane's own check settles.
- `sender_domain_not_in_the_copy`: an email or a group whose sender domain is none of the lane's senders, was not left out by the lane's rules and was not among the first rows of its fetch: the lane's
  copy of the buckets does not hold that domain's day, and the comparison does not guess from a day with nothing in it. It stays `not_compared`: it is not a difference, and it is not a pass either.
- `count_too_old` (a pool's row, with the reason in the example's details, `reason` and `count_age_seconds`): the flow's pool counted a sender domain's day more than a minute before the comparison, which is
  more than a copy of the buckets can place (it keeps the sends that left the day for a minute before it), so the day is not compared and no name that rests on the count's age (`two_seconds`,
  `pool_count_older`) is given. It happens when the clock moves a long way during the pool's grouped read.

The names a difference can have, and what each needs to be given, are in the changelog; `unexplained` is an error in the new function until shown otherwise. `round_read_failed` and `pool_read_failed`
are the flow's pool going on while a read failed: the pool's own (`pool_read_failed`, only what that read would have told), or the round's (`round_read_failed`, only for the pool's question, only
when every reason of the answer is an `unknown` of a read that the round's own facts show failed). Anything else beside them stays `unexplained`.

## When it does not run
The comparison copies the buckets of the live throttle, and what a copy costs is in proportion to the places a sender domain's day holds. It does not run for a workspace while one of its sender
domains has a daily limit over 2,000, or holds more than 2,000 places in its day bucket within the last 24 hours (a domain with no limit has no number to look at; places that have gone out of the day and that no
read has trimmed yet are not counted). It is looked at once a round, from the limits the round has read and the buckets in memory. When the round cannot read the limits there is nothing to judge by: the
gate keeps the state it had, so a workspace that was stopped stays stopped (no resume without a successful read), one that was running goes on, and nothing is said in the log for a round that only failed a read.
A read that failed is never a successful one even when the worker stands the last good read in for it (it does for ten minutes, so the round can go on): the limits it answers are of the past, and the gate resumes only on a read
that succeeded. A stale read that still shows a limit over 2,000 does stop the comparison, which is the safe way to be wrong.
Ops then sees:
- one log line, level warn, `event` `send_decision_not_run`, with the workspace, the reason (`daily_limit` or `places_in_day`) and the sender domain, when it stops, and none while it stays
  stopped; and `send_decision_not_run_back` (info) when it runs again;
- one counted row for each round it did not run, name `not_run_too_many`, moment 0, new code the reason: it is no difference and no failure of the comparison;
- no question asked, written or copied for that workspace in those rounds, so the hours of it have no questions in the table, and the emails that leave while it does not run are not counted
  as sent: the alert for a silent hour (`send_decision_silent`) and the route's `silent_hours` do not ring for them.
A stop also forgets the groups the lanes of the rounds before it left, and halts every round made up to it, the one they came from and the ones before it: a step or a pool's question that held a round before the
stop takes no copy after it, even when a newer round was published meanwhile, because the copy asks again, once the live throttle's mutex is held, whether its round is halted and leaves at once when it is. When the comparison
runs again its minute's step waits for lanes of the new rounds (the groups it finds with none are `not_compared`).

## The daily delete of the old hours
Rows older than 14 days are deleted by the flush once an hour for a workspace whose rule is on, and by a daily delete for every workspace, rule on or off: once in 24 hours for each workspace, after a round of it has ended, in a
goroutine of its own. It must never delay the live sending, so it uses only a pool of the workspace's database that is already open and has at least two connections idle (it never takes the last idle one), and opens none:
when there is no such pool it does nothing and asks again after the next round. Two seconds at most cover all of it, and the stop of the worker waits for it that long and no longer. The worker forgets a workspace's mark of
its last delete when no round has asked about the workspace for 48 hours.

Accepted: the count of idle connections is a snapshot and can be stale by the time the delete asks for one, so a delete that loses that race waits for a connection for at most its own two seconds. The cost is one DELETE of
at most two seconds, once a day for each workspace. Also accepted: the forgetting of the marks scans a map of one entry per workspace once an hour; and when the stop's wait for a delete times out, the delete is left to finish
within its own two-second context, not cancelled by the stop.

## Reading the names of the pool's differences
- `pool_read_failed`: the flow's pool went on while a read of its own failed, and the function can only say what that read would have told.
- `round_read_failed`: the pool read for itself and went on while the worker's round could not read what it reads. Given only when every reason of the answer is an `unknown` that says which reads it could not make,
  and each of them is a read that the round's own facts show failed. One `unknown` that says nothing of what it could not read, or one that names a read that did not fail, makes the answer `unexplained`.
- `integration_not_in_round`: the pool asked about an integration that the round's snapshot of the workspace does not have (it was added after the round read the workspace), and the whole answer is that one `unknown`.
  No read failed. With any other reason beside it, or with a failed read beside it, the answer is `unexplained`.

## The silent hour
`send_decision_silent` is said for an hour in which emails left and no question was asked about one of them. An hour is looked at from the second write after its end, once nothing is in flight: the questions of the
emails that left in its last moments are still being recorded when the first write after its end takes what is in memory, so the first write would find emails sent and no question. The alert is one write later than the hour's end
for that reason; the totals it looks at are added only for what was written.

Accepted: after a long outage of the writes the alert can mark an hour without a completion signal from every producer of its questions (the emails still in flight, the minute's step), so at worst an alert comes a minute late
or is missed for an hour that ended during the outage. The comparison's table is the record; the alert is a help.

## A little late, at the edge of a round
With the comparison OFF no copy of the buckets is made at all, and the pool makes nothing for it either (it keeps no map of the moments its counts were read at, and fills none under the lock of its count cache): a test drives a real pool pick through the automation executor and real rounds on a real PostgreSQL, with the rule off, and counts the copies: 0. The 14
simulated days with the comparison off send exactly what the trunk's own code sends (the same digest of every address, minute and sender domain, and the same count of each sender domain on each day): the test pins the trunk's
digests and fails when the off world differs.

With it ON a lane takes its copy of the buckets after its fetch and before its first reservation. The lane's deadline (two seconds from the end of its fetch, for its places and for its rate limiter's tokens) is fixed
before the copy, so the copy takes its time out of that deadline: one pass (the copy, the facts made from it, and the rules the throttle refuses by) is time the lane does not have for its emails, and its rows reach their
reservation that much later. Measured over the 14 simulated days (3 integrations, 7 sender domains): the longest pass of a lane took 2.0 ms and the longest time one copy held the live throttle's mutex 0.5 ms, which is
0.1% of the two seconds. A pass that took all of the deadline would let the lane dispatch nothing that round, and all of its rows would go in the next. The due time of a place or a token is absolute, so a row is not refused
because of the copy; what moves is the order in which lanes reach a limit they share. The email that can lose by it is a row that competes with a row of another lane of the same workspace for the LAST place of a
shared bucket, when the other lane reaches that place in the milliseconds the copy took: the row that loses is left in the queue as it is (not claimed, no attempt counted) and waits until that bucket frees a place:
for a sender domain's quarter of an hour, until the window moves; for its day, until the oldest of the day's sends leaves the 24 hours. The place is used by the other email, so the volume of the day is the same: it is
which email takes the place that changes. With the comparison off none of this exists.

## Where the stop of the worker is guarded
The stop waits for the step of the minute that is running, and then writes what the comparison holds in memory (and what the step put back when its own write was cut). A test guards that join
(`TestShadow_TheStopWritesWhatTheRunningStepPutBack`): without it the stop would write before the step has put its counts back. The join was there before the last round of repairs; the test guards it and is not a repair.

