# Changelog

All notable changes to this project will be documented in this file.

## [next] - unreleased

No migration, and a broadcast variation without a sender pool sends exactly as before. Merge after the release that carries the flow step's pool wait (the entry below); that entry's closing sentence, "Broadcasts are not changed", is true of that release only.

- **Change**: A broadcast variation with a sender pool never falls back to another sender: when nobody of its pool can send marketing email (every sender removed from its integration, or owned only by an integration too transactional for marketing), the broadcast pauses instead of building its rows with the template's sender or, a template having none, the default sender of the integration, which could be a sender outside the pool. Before, that fallback was how a pooled broadcast could end up sending from a sender its variation had not chosen. It goes through the pause that exists for a variation whose sender was deleted (`ErrBroadcastShouldPause`): the batch in hand queues nothing (rows are queued after the whole batch is built, so no recipient is sent and then sent again), the broadcast is `paused` with a `pause_reason` that starts "Sender pool has no sender that can send marketing email", the event reason is `sender_pool_none_can_send`, and the rows already queued are paused with it, as for every pause of a broadcast (an attempt: a failure to pause them is logged and the rows still wait their turn). It is not resumed by itself: resume it from the console once a sender of the pool can send, and the batch is built again from the same recipient and goes out through the pool. A pool is looked at when a recipient is drawn for its variation, so a dead pool of a variation the batch does not draw (the loser of an A/B test, once a winner is chosen) stops nothing. The test send of such a variation (`broadcasts.sendToIndividual`) is refused with a 400 saying so, and a sender of the pool that turns out blocked between the pick and the row pauses the broadcast too. Unchanged: a pool whose every sender is held by its sender domain or on a switched-off integration still queues its rows, which wait in the queue; one live sender sends everything; a variation without a pool.

## [next] - unreleased

No migration, and a step without a sender pool sends exactly as before.

- **Change**: A flow's email step with a sender pool never falls back to another sender: when nobody of its pool can send marketing email (every sender removed from its integration, or its route blocked, including a pool narrowed by mailbox provider to nobody whose whole pool cannot send either), the step waits instead of sending with the template's sender or, a template having none, the default sender of the integration, which is the workspace's default marketing integration. Before, that fallback was the one way a pooled step could send from a sender outside its pool. The journey is held on the step and looked at again every hour (`heldStepRecheckInterval`), never failed, with the new `skip_reason` `sender_pool_none_can_send`; a re-check that finds the same reason is not written to the history again. It is warned once for each automation and step ("No sender of the sender pool can send marketing email; the step waits ..."), and an info line says so once when a sender of the pool can send again; a pool with group-limited entries (`only_groups` / `except_groups`) keeps its wait for each recipient group, so the Microsoft part of a pool can wait while the Gmail part sends, both lines then naming the `destination_group`. The same holds for a pool sender whose route turns blocked between the pick and the send. The waits for a held domain, a spent day cap and a switched-off integration are unchanged. **Broadcasts are not changed**: a broadcast variation whose pool has nobody left still sends with its template's sender.

## [64.0] - unreleased

**Database Schema Changes** (automatic migration, v64): for the email checker with several checker servers, in one migration. On `email_validation_state` the check `CHECK (id = 1)` becomes `CHECK (id >= 1)` (found by its definition, not by a guessed name; row 1 is not written, the row of every other server is made by the code when that server first needs it), and it gets `asked_host TEXT` (the address a server's row last asked through), `failing_since TIMESTAMPTZ` (when a server's failures began), `mail_proof_catchall INTEGER NOT NULL DEFAULT 0` with `mail_proof_catchall_at TIMESTAMPTZ` (how many answers "risky, catch-all" in a row the mailbox that proves the mail-server lane gave, and when the last came), `stalls_at TIMESTAMPTZ[]`, `resting_until TIMESTAMPTZ` and `rest_bad_tries INTEGER NOT NULL DEFAULT 0` (the last stalls of the server's port 25, until when it rests, and how many tries after a rest were not good in a row), `rest_row_id BIGINT` with `rest_row_tries INTEGER` (the person whose check began the rest and his tries then, charged that check when the first question after the rest is good), `down_until TIMESTAMPTZ` (the end of the 60 seconds a server waits after it was found down) and `mail_refusal_people INTEGER` (how many different people a stop for refusals in a row came from). On `email_validation_pace_starts`, `email_validation_lane_checks` and `email_validation_rows` there is `server INTEGER NOT NULL DEFAULT 1`; `email_validation_rows` also gets `first_server INTEGER` (the server whose refusal became the note `ms_invalid_once`), `asked JSONB NOT NULL DEFAULT '{}'` (how often the person was asked, per server) and `owed_server INTEGER` with `owed_at TIMESTAMPTZ` (the server whose control inbox is owed as the proof of a person's timeout, and since when) and `stalled_at TIMESTAMPTZ` (when the person's check stalled: his row goes to the back of its line until he is decided). A new table `email_validation_server_days` holds the starts, answers and final noes per server, day and provider group, and one partial index, `idx_email_validation_rows_mail_markers`, serves the question "does anybody wait on a server that can not ask" that every pass asks (found with EXPLAIN on 100,000 rows: 9 ms against 0.02 ms). On PostgreSQL 11 and later a column with a constant default is kept in the catalog and no row is rewritten (the tables keep their relfilenode, tested), every statement is idempotent, and `SET LOCAL lock_timeout = '20s'` comes first and `TO DEFAULT` last, as in v62: a table held by another connection for 20 seconds fails the migration with a sentence that says what to do, and nothing has changed. Creating the index takes the rows' write lock for the milliseconds it takes to build.

**The way back, to 63.x** is one command, `internal/migrations/email_validation_servers_way_back.sql`, run with psql against the stopped app; the head of the file says exactly how (`psql -v ON_ERROR_STOP=1 -f` for the CHECK, the same with `-v give_back=1` for GIVE BACK), what each prints when it is fine, and that it names counts only. The CHECK lists what still belongs to a server other than 1 (also the probes another server made on the day of server 1's row that server 1's count does not hold yet) and fails naming the missing step; GIVE BACK gives it back (the first waits ordinary, the second waits second checks again with their note, the notes server 1's, the job counters moved with them, the other servers' pace starts and lane checks deleted, and the probes they made today added to server 1's count so that the daily cap does not open again); after it the CHECK passes. The version before reads only row 1 of `email_validation_state` but has no server in its filters, so the starts and checks of every server count against server 1's windows and a refusal of server 2 would be confirmed by an answer of server 1 (the file prevents that), and it reads the last answers of every server as its own for the trust brake (a short window of answers per provider group), which cannot be undone and is named so that nobody wonders. THE TRAP: a version before this one, saving the checker's settings, drops the server list (it does not know `other_servers`, `server_name`, `server_off` and `last_server_id`): add server 2 again afterwards, with its secret. The one safe order: switch every server but server 1 off in the settings, wait for the log line "gave back the people who waited on an answer of a server that cannot ask", stop the app, run GIVE BACK, and go back once the CHECK passes. The version before refuses a system database stamped 64, so the rollback sets it back first, with the server stopped (`UPDATE settings SET value='63' WHERE key='db_version'` in the system database; Ops' rollback script does it). GIVE BACK is the only way to turn the CHECK green: switching server 2 off does not.

- **Feature**: The email checker asks through a LIST of checker servers, of any length: adding one is the owner's save of the settings and nothing else (no migration, no release, no restart; it asks within the 10 seconds the worker keeps the list of workspaces). One upload is checked by all of them at once, each with its own pace, control inbox, stops and rests, block-list look and last success and error, and the others go on when one stops or is switched off. The settings answer `servers` (every server, the first included: `id`, `name`, `endpoint_url`, `access_client_id`, `probe_ip`, `enabled`, `checks_per_minute`; never a secret), and the four keys they are stored with (`server_name`, `server_off`, `other_servers`, `last_server_id`) are never answered and are ignored in a save.
- **Feature**: A save changes `servers` entry by entry: an entry with an `id` changes that server (a field it leaves out keeps its stored value, the secret too), an entry without one is added with the next id (an id is never used again), `remove_servers: [id]` takes one out, and a save that names no `servers` changes none (one that names no server 1 passes without any field of today at the top). It is refused with a sentence for an `id` that is not in the list, a host already in the list, no `probe_ip` (IPv4) on a server but the first, taking out server 1 (it can be switched off and given another address), a save that would leave no server on, and an empty `probe_ip` sent for server 1 while the list has more than one server. A changed scheme or host needs the secret again in the same save, and one server's token is never sent to another.
- **Change**: The numbers a minute are per checker server. With one server in the list every number means what it did (server 1's may be 1 to 16); with more than one no server's `checks_per_minute` may be above 4, server 1's included, so whoever adds the second server lowers server 1's number in the same save ("With more than one server each may do at most 4 checks a minute"). A provider's pace and the Microsoft mail server's checks a minute are each server's own, and the status's `pace_per_minute` is their sum.
- **Change**: The daily cap (`daily_cap`) left out of a save, or sent as `null`, now keeps the stored cap, and `0` sent is "none", as the switches are told apart; on a create, left out is none. Until now a save that left it out removed the cap.
- **Change**: In the mail-server lane of Microsoft a plain "safe" at outlook.com and the other Microsoft names (not the three hotmail names) proves nothing: 9 of 27 invented outlook.com addresses were taken for a moment on 13 December, and a real mailbox there answers with the special answer. It is read as "this mail server accepts every address" (passed as risky, reason `accepts_all`), confirms nobody who waits, does not start the count of refusals over, and is no answer of a proving mailbox that can be read; it is not counted in the 50 a day, which is for the reading at hotmail.com. The special answer, the hotmail names and the browser lane are as they were.
- **Change**: A proving mailbox that comes back "risky, catch-all" (or, as above, a plain "safe" at a name other than the three) is neither a good answer nor a refusal, so the proof stays owed: it is asked again at the lane's next turn, at most three times in all and a minute apart, before the next person is asked, and no silent check is counted for it. Until now the proof was done for the round and the very next "invalid" stopped the lane for 12 hours although nothing refused us; after the third such answer the round goes on as before, and while a first refusal is pending (a refused proof waiting for the next one's answer) it is as it was. While it waits its minute the mail lane is not ready, as while it rests, so the other classes go on, and at the end of an import it is asked before a new person, whatever the number of refusals.
- **Feature**: A checker server whose port 25 stalls rests 5 minutes and is tried again by itself, with the same meaning as the router in front of the checkers: a stall is a port-25 check of the server (people, controls and proofs, not the browser lane) that took more than 12 seconds or got no answer at all, and two of them within 10 minutes rest it. Nothing is asked of it while it rests, controls included (with one server too: nobody is asked and the people who wait for a confirmation keep waiting); it counts as a server that can not ask (the others go on, what waits on an answer of it is given back at once), a stall never costs a person a try (the next entry), and what a stalled check answered "invalid" is no refusal. After the rest one question is asked, the control inbox: safe within 12 seconds and the server goes on at once, anything else rests it 5 minutes more without end (one log line after the third bad try); a job says `port_25_stalls` only when no server can go on and one of them rests.
- **Change**: A stall never costs a person a try, the first one included. A check that stalled and decided nothing (no answer at all, or an "invalid", a refusal in disguise or an unknown that came back after more than 12 seconds) leaves its row as it was and puts it at the back of its line, so the people behind it are decided, and it keeps its place in the day's count; a slow answer that decides (safe, risky) decides. The person whose check began a rest is charged that check as one try when the first question after the rest is good (a rest that needed more than one question was a fault of port 25 and charges nobody), so an address whose check always stalls ends as "no answer" after his tries, never as invalid from a slow answer; a pass that can not read whether its server rests asks nothing, and a dial that timed out is a checker that can not be reached, no stall.
- **Change**: An update of the settings that does not name `endpoint_url` (left out, or `null`) leaves every server as stored: server 1's address, access id, secret and `probe_ip` stay, whatever else it names (only `daily_cap`, a provider's pace, `enabled`...). Until now it was refused with "endpoint URL is required"; an `endpoint_url` sent as "" is still refused, and a create still needs one.
- **Change**: A save that sends `encrypted_access_client_secret` (any server, server 1 too, at the top or in an entry of `servers`) is read so: the stored one counts as left out, so the rule of the changed address applies, and any other value is refused in words. It is never stored from outside; until now it was kept as the secret even when the address changed.
- **Change**: A secret sent as an empty string while one is stored (`access_client_secret` of server 1's field at the top, of its entry, or of any entry of `servers`) is left out, like one that is not sent: the stored secret stays. Clearing the access id is what takes a server off Cloudflare Access, with its secret.
- **Fix**: A create that names `servers` gives them ids above the highest the state table ever held, as an update does, so deleting the integration and making it again never gives id 2 to a new server while the old server 2's row (its stalls, its rest, its counts) is still there.
- **Fix**: The final "no" that housekeeping decides on a refusal of Microsoft's mail server that a good answer confirmed is counted in the day (`noes_today`) of the server that refused, as every other final no is.
- **Feature**: Test connection and a start by hand name the server (`server_id` on `emailValidation.testConnection`, `server` on `emailValidation.restartMicrosoftLane`; 1, the default, is the first), and a test of a server that is not saved yet (`new_server: true`, with the typed `endpoint_url`, access id and secret and no `server_id`) is one check through the typed address and token only: it sends no stored token and records nothing on any server's row, and when the typed address is the address of a saved server nothing is asked (`error_code` `server_saved`: test that server where it is saved). The test of a saved server goes through that server in its own slot of the pace, and its result is that server's own. Who may is who may today (owners only).
- **Feature**: The status answers `servers`, one entry per checker server (the first, and one for a server that left the settings with its row still there): `id`, `name`, `on`, `can_ask` with `why_not` in words, `checks_today`, `checks_per_minute`, `noes_today`, `last_success_at`, `last_error(_at)`, its stopped lanes with their until, `controls`, `listed_at` (since when the block lists have named its address), `probe_ip`, `avg_seconds_per_check_last_hour`, `waiting_for_second_check` (the people who wait for a second check by exactly that server: they are given back when it is switched off or taken out) and `providers` (starts, answers and noes of today per provider). A server can not ask when it is switched off, taken out, blocked by a fault, listed on a block list for more than an hour or has had only failures for an hour (counted from the first failure, kept on the server's row, so a restart does not begin the hour again; a safe answer of its control inbox ends it), or rests because its port 25 stalled (`resting_until`, `bad_tries`). The old fields are what they were: overall numbers where they are numbers, the first server's reading where they are one server's.
- **Feature**: Every provider is split equally over the servers that can ask it, judged on starts of today with the answers beside them: a server leaves a provider aside for the turn while its starts of it are 3 or more ahead of the server that has asked it least, and a server that is only slow holds the pair at twice its own rate (each entry shows whom it `waits_for`, the ids of the other servers). A server that is down (its 60 seconds after it was found down) is out of the split as one at rest is, and the one that goes on keeps its own pace. When no other server can ask the provider there is no such limit and the server keeps its own pace.
- **Feature**: A job says "waiting because ..." or "stopped" only when no server can go on, its ETA rate is the rates of the servers that can ask added up, and its next start is the earliest of theirs (it was the latest: one busy server pushed it behind the others); the daily cap stays one number over all servers.
- **Feature**: A refusal outlives the worker: the streak of refusals in a row, the stop it reaches and the row's own decision are written in one transaction, so a worker killed between the checker's answer and the commit loses both and the person is asked again, using no try, instead of a count running ahead of its row and making a stop out of nobody. How often a person was asked, per server, is on the row (`asked`, e.g. `{"1":2,"2":1}`) and in the rows API; a server that is down never uses up a person's try, and a stop for refusals says how many different people they came from.
- **Change**: The answer of a check that was asked at a server's old address counts for nothing on its row once another process has seen the new address and forgotten what the old one taught: a refusal writes no wait, no count and no confirmation, a person who comes back "invalid" is rejected by nobody and put on no block list, and the person stays as they were (no try used, no doubt added, no wait set). A good answer or a control of the old address confirms and proves nothing, and a proof that was refused there takes back nothing and stops nothing at the new one.
- **Change**: A failure or a timeout whose proof (the control inbox) could not be asked is marked on the person with the server it is owed by and since when; only that server reads it as its own, and only with a control inbox that answered safe after the mark. No other server takes the person for ten minutes, or at once when that server can not ask any more (switched off, taken out, blocked, at rest or stranded), and the next timeout of that person at that server after a safe control is the person's try.
- **Internal**: One worker code for every server (`repo.ForServer(n)`, `settings.ForServer(n)`) with one loop for every switched-on server, ended with the context and following the settings; the rules of several servers, with the order of locks (the addresses, the state rows, the jobs by id, the jobs' counters, then the day counts: every path that decides a person takes the addresses first, so two uploads of one address, one ending "invalid" and the other "full mailbox", can not wait for each other), are one comment at `ForServer` in the repository. A transaction that moves the counters of more than one job locks those jobs first, in the order of their id, so two releases or a decision and a stop of different servers can not wait for each other.
- **Change**: With one server configured everything is as before, with nine exceptions: another address is another sender (when the scheme, host or port of a server changes, what its row learned is forgotten before its next question, once), a refusal and its count are one transaction now (a kill between them loses both instead of keeping a stop without its row), a plain "safe" at outlook.com is read as accepts_all, a proving mailbox that comes back "risky, catch-all" leaves the proof owed (asked again up to three times, a minute apart), the starts are paced as the gate counts them, a `daily_cap` left out of a save keeps the stored one, a port 25 that stalls twice within 10 minutes rests the server 5 minutes (and a stall never costs a person a try), an update that does not name `endpoint_url` passes, and an `encrypted_access_client_secret` that a save sends is the stored one or refused.

**How a third checker server is added, the day it exists**: put the box where it belongs, give it its Cloudflare Access service token, and open the checker's settings once; `servers` gains an entry (name, endpoint, its token's id and secret, its IPv4 address for the block lists, its pace of 4 at most) and the save is all: no migration, no release, no restart, and it starts asking within 10 seconds. Taking it out later is `remove_servers` with its id. Nobody else has anything to do, and no developer is needed.

## [63.5] - unreleased

No migration: the pool is JSON in the step's config, and a pool without the new field sends exactly as before.

- **Feature**: A sticky sender pool on a flow's email step takes `when_full`: `"move"` (the default) or `"wait"`. The field is optional: a missing key, a `null` and an empty string are all the same as no field, which is `"move"`, valid with any mode (a step's config keeps what was saved and is validated on every run, so a stored empty value never fails a journey). A value that says something must be `"move"` or `"wait"`, and only a `sticky` pool may say it; any other mode, or any other word, is refused when the step is saved. Today a person whose own sender's domain is held or at its day cap is placed among the other senders for that send, so a sticky pool loses its stickiness exactly on busy days. With `"wait"` the person stays with their own sender: when it is out ONLY because its domain is held or its day cap is spent, the step holds the journey and looks again every hour (the same hold as a pool whose every sender is held), and the person's email goes out through their own sender once it can: never lost, never moved. The step's output says why: `skip_reason` is `sticky_sender_full` (day cap) or `sticky_sender_held` (the domain is held), so the checker that counts held journeys counts these too. A re-check is written to the journey's history only when the reason it finds differs from the one stored, so a day-capped sender that becomes held changes the stored output and the count with it, for this wait and for the other holds of an email step. One warning is logged for each automation, step and sender domain when the waiting starts and one info line when the people of that sender no longer wait, never one for each contact. The end is also said when the sender leaves (removed, its integration switched off, not able to send marketing email) and the people move; a pick that could not read the domain's records or the day's sends says nothing and keeps the wait said. These start and end lines are best-effort logs, not a counter: a waiting owner that is taken out of the pool's list entirely gets no end line, two senders on one domain share one start line and one end line, and the memory of which domain a wait was said for is bounded (4,096 entries) and starts afresh past it. The count Ops reads is the held reason on the journey (`sticky_sender_full` or `sticky_sender_held`). A sender that is out for any other reason (removed from its integration, its integration switched off, not able to send marketing email) still places the person among the others, and so does the retry after a sender-side rejection, whose point is another sender. A broadcast variation carrying `"wait"` is refused with a 400: only a flow's email step can wait (`"move"` is accepted there). **What it costs**: people on a full sender slip to the next free hour or day, so if the weights of the pool do not match the day limits of its senders, one sender starves while another queues; weights in proportion to the limits keep the throughput the same. The console's type for the pool has the field; there is no new screen.

## [63.4] - unreleased

No migration, and nothing changes in what is sent, held or delayed, or when, with ONE deliberate exception to what the server did before (the time zones, below). These are repairs to the comparison of the send decision (the send decision entry below, issue #172): a name is only worth having if it cannot swallow a difference nobody has explained. With the sending rule `decision_shadow` off, no copy of the throttle's buckets is made at all: a test drives a real pool pick through the automation executor and real rounds on a real PostgreSQL with the rule off, and counts the copies (0); and the 14 simulated days with the rule off send exactly what the trunk's own code sends (the same digest of every address, minute and sender domain, and the same count for each sender domain on each day).

- **Change (the one deliberate change to live behaviour)**: The time zones the domain package loads (the night pause's, the broadcast schedules', the deliverability page's) are kept in memory for at most ten minutes, by name, and then loaded again. Before this change every question read the zone's file at once (`time.LoadLocation`), so a new tzdata on the server took effect at the next question; now it takes effect within ten minutes. A zone that loaded and then fails to load again keeps its last good value, says so once (`time_zone_reload_failed`, warn; nothing more until it loads again, then `time_zone_reload_back`, info) and is tried again every minute; a name that never loaded is an error every time, as before, and is never kept. The table holds at most 2,048 names exactly, however many goroutines miss at once. Only one reload of a name runs at a time (the other questions keep the entry while it does), a load publishes only if it started after the load that published the entry, so an older load that finishes late puts nothing over a newer one and its failure moves no fresh entry into the retry. The two log lines are not written on the caller's path: they go into a buffer of 16 that one goroutine writes from, a line that does not fit is dropped, and the number dropped is in the next line (`dropped_lines`). The standalone generator of the zone list builds again with its own `time.LoadLocation` (`go run generate_timezones.go` makes the committed file).
- **Change**: The comparison's known names are given only with their proof, and an answer that says `unknown` says which read it could not make. `two_seconds` needs a limit that is reached and whose oldest counting send leaves it inside the round's two seconds; a place that another lane has planned a second ahead proves nothing, and is `unexplained`. For the flow's pool, `two_seconds` and `pool_count_older` also need the same daily limit on both sides: the pool tells the limit it judged the day against, and another limit is `unexplained`. `pool_count_older` has a direction and a bound, counted from the moment the pool says it read its count (it keeps a count for half a minute): a count that is lower than the limit's own lacks at most the places in the copy dated after that moment, and one that is higher still holds at most the sends whose 24 hours ended between that moment and the copy; two counts on the two sides of the limit with a difference outside that bound are `unexplained`. `not_read`, `began_meanwhile` and `pool_read_failed` are given only when nothing else is in the answer (`pool_read_failed` for the sender whose day the pool asked: a sender with no record keeps its known day when the count fails for the others). The integration's own group limits are no count of sends, so a failed read never explains one of them missing.
- **Change**: New name `round_read_failed`, for the flow's pool only: the pool read for itself and went on while the worker's own round could not read what it reads, so the function can only say `unknown`. It is proven reason by reason: EVERY reason of the answer must be an `unknown` that names the reads it could not make, and each read named must be one the round's own facts show failed; one reason that says nothing of where it comes from makes the whole answer `unexplained`. `pool_read_failed` is tried first. New name `integration_not_in_round`: the pool asks about an integration the round's snapshot of the workspace does not have (added after the round read it), and the whole answer is that one `unknown`; no read failed. With any other reason beside it the answer is `unexplained`.
- **Change**: A count of the flow's pool that was read more than a minute before the comparison (the clock moved a long way during its grouped read) is not compared: the copy of the buckets keeps the sends that left the day only for a minute before it, so the count can no longer be placed against it, and a day-spent difference of such a count is `not_compared` (the reason `count_too_old` and the count's age in seconds are in the example's details) and never `two_seconds`, `pool_count_older` or `unexplained`. With the comparison off the pool makes no map of the moments its counts were read at and fills none.
- **Change**: The switch of the comparison belongs to `POST /api/sendDecision.setShadow` alone. A save of the workspace (`Update` of the repository, which every route that writes the workspace's settings goes through) keeps the stored `decision_shadow` as it keeps the pause of all marketing: whatever the document says, the stored word stays, and a workspace that never had one keeps having none. A save of the sending rules (`workspaces.updateSendingRules`) that carries the other valid word changes nothing of it, with no error; its answer and its audit text take both switches from the stored row after the save, and when that row cannot be read back the answer is still a 200: `read_back` is `false`, `message` says the rules are saved and to reload, and `sending_rules` has no `marketing_pause` and no `decision_shadow` (never the old switches as if they were stored). The console shows the message in place of "Sending rules saved". A word that is neither `on` nor `off` is refused, as before. The field is read only in the OpenAPI document.
- **Change**: A copy of the throttle's buckets, made for the comparison under the live throttle's own mutex, holds what its facts will ask about and no more: a lane's copy holds its own integration's buckets and the sender domains it can ask about (its senders', the ones its fetch left out, the ones its first rows leave from), and no copy holds the class buckets of a sender domain that has no share by destination, which nobody asks. An email, or a group of waiting emails, from a sender domain the lane's copy does not hold is not asked about, and is counted as `not_compared` with the reason `sender_domain_not_in_the_copy`: a clean day needs `not_compared` near zero as well as zero `unexplained`. The day of a sender domain is counted by a search, not by walking its places.
- **Change**: The comparison looks after its own cost: it does not run for a workspace while one of its sender domains has a daily limit over 2,000, or holds more than 2,000 places in its day bucket within the last 24 hours (a domain with no limit has no number to look at). It is looked at once a round, from what the round has read; when the limits cannot be read the gate keeps the state it had (no resume without a successful read, no log line for a failed read); the last good read that stands in for a failed one is not a successful read, so a stopped workspace stays stopped through it. Ops sees one log line when it stops (`send_decision_not_run`, warn) and one when it runs again (`send_decision_not_run_back`), and one counted row for each round it did not run, `not_run_too_many`; the emails that leave while it does not run are not counted as sent, so `send_decision_silent` does not ring for those hours. A stop forgets the lanes of the rounds before it and halts every round made up to it, whether or not it is still the workspace's current round, so that a step or a pool's question that captured a round takes no copy after the stop (the copy asks again once the live throttle's mutex is held, and leaves at once when its round is halted), and a comparison that runs again waits for lanes of its own.
  Measured on a real PostgreSQL with 15,000 waiting emails of 10 kB, 3 integrations and a day's sends in the buckets of every sender domain (the comparison forced to run: the figures are what it would cost), the comparison's own time inside a round (about 80 ms) is, over two runs, 1.2 to 1.3% with 3 sender domains of 2,000 sends each, 1.9 to 2.5% with 3 of 10,000, 1.6 to 1.7% with 10 of 2,000 and 3.4 to 3.7% with 10 of 10,000; the longest time one copy held the live mutex is 0.23 to 0.25, 0.77 to 1.36, 0.45 to 0.52 and 1.4 to 1.9 ms. The gate of 2% of a round is met at the first and third, on its edge at the second and over it at the last, where the comparison does not run (the limit above); the one cost test still measures it. At 15,000 and 60,000 waiting emails the comparison is 0.6% and 0.5% of a round. A lane takes its copy before it reserves its first row, so with the comparison on it reaches its first reservation up to one pass later: the longest pass of a lane over the 14 simulated days was 2.0 ms, and the longest hold of the live mutex 0.5 ms. The one email that can lose by it is a row that loses the LAST place of a bucket that two lanes share to the other lane in those milliseconds: it waits until that bucket frees a place (`docs/send-decision-shadow.md`). With the comparison off nothing of this exists.
- **Change**: The old hours of the comparison (older than 14 days) are deleted for every workspace, with the rule on or off: once in 24 hours for each workspace, after a round of it has ended, in a goroutine of its own, and never so as to delay the sending: it uses only a pool of the workspace's database that is already open and has at least two connections idle, so it never takes the last idle one (the connection manager's new `GetOpenWorkspaceConnection` opens none), and when there is none it does nothing and asks again after the next round. The count of idle connections is a snapshot and can be stale, so a delete that loses that race waits for a connection for at most its own two seconds: one DELETE of at most two seconds, once a day for each workspace. Two seconds at most cover all of it, and the stop of the worker waits for it that long and no longer; the worker forgets a workspace's mark of its last delete when no round has asked about the workspace for 48 hours. Nothing is opened at the start of the server for every workspace. A failure is logged (`send_decision_purge_failed`) and nothing more. Counts the comparison had to drop (above the limit of kinds it keeps in memory, and when counts that could not be written are put back) are counted, and written as one `shadow_failed` row named `counts_dropped`. What the comparison holds in memory is written once when the server stops, after the sends in flight and the step that was running, two seconds at most; counts taken out of memory for a write that fails, the stop's own cancelling included, are put back, and the alert's totals are added only for what was written. The alert for a silent hour looks at an hour from the second write after its end, when nothing is in flight. The minute's step has one limit of five seconds for all of its database work, the groups' read two of them (it could hold a connection for about 12 seconds on a slow database). The comment of the migration says what the changelog entry of the comparison says: the version before does not start on a database stamped 63 until the stamp is lowered.

  **Ops, for this release**: no migration. **What to look at** besides the list of the comparison's own entry: `shadow_failed` rows named `counts_dropped` (the comparison dropped counts); `not_compared` rows with `sender_domain_not_in_the_copy` (or, for a pool, `count_too_old` in the details); `not_run_too_many` rows and the `send_decision_not_run` line (a sender domain's day is over 2,000: the comparison is not running for that workspace, so a quiet table there proves nothing); the new names `round_read_failed` and `integration_not_in_round`; `time_zone_reload_failed` (a time zone could not be loaded again: the last good one stays in use); and a known name with something else in the answer is `unexplained`. On the 14 simulated days of the tests (three integrations, seven sender domains) the hour in which the sender domains' table cannot be read gives 154 answers of the flow's and the broadcast's pools that are all `unknown`, and they are named `round_read_failed` (154, zero `unexplained`).

## [63.3] - unreleased

- **Fix**: The import page matches the columns of a new file in the same step it draws them. Before, it drew the file once with every column on "Not imported" and "Fix the file above to start." under Start, and matched them right after: a flash of a warning on a good file.

## [63.2] - unreleased

- **Change**: Lifting a person's block (`emailSuppressions.lift`) also puts back the lists the hard bounce had closed. Until now they stayed on "bounced", so the person still got no mail. Each list goes back to what it was before the bounce, read from the person's history; one whose history does not say stays as it is and is named in the answer. An unsubscribe and a complaint are never undone: a list also stays bounced, and is named, when a message of the address (on any list) was marked unsubscribed at or after the bounce or an unsubscribe event was reported for it at or after the bounce, an opt-out an older version never kept on the row. The lists are put back before the lift writes the contact's timeline, the order every other writer of a list takes its locks in, so a lift and a status change of the same person at once no longer deadlock. A block set by hand (a source that starts with `manual`, in any case; 1,322 addresses today) is lifted only when the request names its source in the new optional field `source`, else the answer is 409 with the stored source and nothing is changed; a `source` that is not the block's own is a 409 for any other block too. The contact's lift dialog shows "Blocked by hand" with that source and sends it. The three places that read what a list was before its bounce (the lift, the re-enable and the table that offers it) now share one reading.
- **Fix**: An unsubscribe on a list marked bounced was not recorded. The link, the one-click header, the preferences page and a provider's unsubscribe event answered "recorded" and wrote nothing, so the history still said "bounced, was active" and lifting the block later (or re-enabling the list) made the person active again. A bounced list now takes the opt-out and becomes `unsubscribed`; the address stays blocked, a complained list is still never changed, and a removed list stays removed.

## [63.1] - unreleased

- **Console**: A sender's form has the field "Replies go to" (`reply_to`), under Settings, Integrations: the address the replies to its flow and broadcast emails go to instead of the template's. It is checked in the form, shown under the sender in the table, and sent only for a sender whose address the person changed, so a save never puts back one that another owner changed in the meantime; emptied, it is cleared.

## [63.0] - unreleased

**Database Schema Changes** (automatic migration): two small tables in each workspace database, `send_decision_differences` and `send_decision_questions`. No row is written and the queue's table is not touched. The way back: a v62 build refuses a database at 63, so `UPDATE settings SET value='62' WHERE key='db_version'` in the system database comes first, with the server stopped; v62 ignores the two tables.

- **Feature**: The new send decision runs beside the live sending and only compares (issue #112, `docs/send-decision-shadow.md`). With the sending rule `decision_shadow` on, the queue worker asks `domain.DecideSend` the questions the old checks answer, at four moments: an email leaves (it goes, so the function must say "may go"), a claim is given back (the reason in words must be in the function's answer), once a minute every group of waiting emails (what the fetch left out, and by which rule, against the group's reasons), and a flow or a broadcast picks a sender (free or not). Every disagreement is counted by hour in memory and written once a minute, in one statement, under a name: `two_seconds`, `pool_read_failed`, `pool_count_older`, `not_read`, `last_look_only`, `began_meanwhile` (known and expected, each only with its proof in the facts) or `unexplained` (an error in the new function until shown otherwise); a minute the comparison itself fails in is `shadow_failed`, and a group of waiting emails it could not compare is `not_compared`, with the reason. The comparison cannot send, hold or delay an email: it makes no read of its own except the groups of the waiting emails (a goroutine beside the round, two seconds at most, a failure skips the minute), a panic in it is caught and counted, and the emails go. Fifth, separate number: per sender and hour, how many emails one clock for the daily limit (counted from the last reset of the sending day instead of the last 24 hours, at the same pace) would have allowed more or fewer. `GET /api/sendDecision.differences?workspace_id=...` (owners, and API keys that read the workspace) answers the last 14 days by hour, the totals by name, the newest example of each kind of unexplained difference and the hours in which emails left and none of them was asked about; it reads the two tables and does no work on the queue. An example holds the queue id of one email and the facts of its question (limits, counts, states), never an address or a name. Rows older than 14 days are deleted by the flush, once an hour. Measured on a real PostgreSQL with 15,000 and 60,000 waiting emails of 10 kB, the comparison takes 0.5 to 0.7 ms inside a round, under 1% of it (the gate is 2%), and the groups' read takes 5 to 20 ms. The old checks stay; B1c removes them with the comparison and the two tables.

  **Ops, for this release**: there is a migration: two `CREATE TABLE IF NOT EXISTS`, a millisecond for each workspace. **Nothing starts until the rule is on, and it is off by default.** Turn it on by the lead's word, not before a quiet hour after the release: `POST /api/sendDecision.setShadow` with `{"workspace_id": "...", "decision_shadow": "on"}`. An API key with write access to broadcasts may (the right that ends a destination slowdown); a body with any other field is refused, so the other sending rules stay with the owners. Every use is in the audit log and the server's log (`event` `send_decision_shadow_set`, with the user's id, before and after). It counts from the next round, with no restart. `"off"` turns it off at once and drops what had not been written; a save of the sending rules that leaves `decision_shadow` out keeps what is stored. **What to look at**: `GET /api/sendDecision.differences` every morning (`totals_by_name`, `unexplained_examples`, `silent_hours`); the log lines with `event` `send_decision_unexplained` (error, once when a kind of unexplained difference appears after an hour without it; `send_decision_unexplained_back` when it is over) and `send_decision_silent` (error, the rule is on, emails left in a full hour and none of them was asked about; `send_decision_silent_back`); `send_decision_flush_failed` and `send_decision_shadow_failed` (warn). Zero differences with zero questions is not a pass, and `not_compared` says what was left out. At least two full days on live (two nights, two judgings, a sender that reaches its limit in the afternoon) with zero unexplained before B1c. **The number to say before and after the switch (B1c)**: the old last look and the limit disagree at the edge of the two-second window (`two_seconds`), which this comparison counts.

## [62.4] - unreleased

- **Console**: The email checker's settings have a field for each provider's own checks a minute (`email_validation_settings.groups.<group>.pace_per_minute`, 1 to 60, 2 where none is stored), under "Checks a minute in all"; until now only the API could set it. The rows are the provider groups the server reports, so a new one gets its field by itself; Microsoft keeps its own pace under Providers, Yahoo is not checked. A number above the checks a minute in all is allowed and says how many can start. Only a number the person changed is sent, and a refusal of the server stands under its field.

## [62.3] - unreleased

- **Change**: The number of mailbox checks a minute can go above 4. `email_validation_settings.mail_lane_per_minute` and `microsoft_mail_server.checks_per_minute` now take 1 to 16 (the defaults stay 4 and 2; nothing changes while they are unset). 4 for each checker server, so 4 times the number of servers behind the checker's address: each checker server's own gate still holds 4 a minute. The mail server's way never runs above `mail_lane_per_minute`; the day's capacity, the estimates and `seconds_per_probe` follow the number. A number above 16 is refused, naming the field. The console takes the same 1 to 16. The version before reads a stored number above 4 as 4 and can save its settings with it there.
- **Change**: Our own control questions to the checker carry the header `X-Check-Kind`: `known-good` for the control inbox, Test connection's address and the mailbox that passed before, `made-up` for the invented addresses at outlook.com and hotmail.com. It is never sent for a person's check. A router in front of several checkers asks every one of them for a control and gives the worst answer back.
- **Known until each checker server has its own state**: the block-list look (the probe IP listed) watches one address only, and the router must answer 429 with `Retry-After` (never 502) when a checker is down.

## [62.2] - unreleased

- **Feature**: A save of the email checker's settings that leaves a switch out keeps the stored value, as it keeps the numbers: `microsoft_mail_server`'s `hotmail`, `others`, `special_answer_exists` and `special_answer_text` (left out keeps the stored text; `""` stays the standard text), and the settings' own `enabled` on an update (on a create, or where nothing is stored, left out is off, as before). `null` counts as left out and `false` is a value that switches off, so a settings page that was open while somebody switched hotmail.com on elsewhere no longer switches it off again by saving only a number. `others` without `special_answer_exists` is judged on the values after the keeping: a save that sends only `special_answer_exists: false` while `others` is stored on is refused with "Reading Microsoft's special answer has to be on for this", and one that names `others` while the stored `special_answer_exists` is on (and the body leaves it out) goes through. Such a refusal judged after the keeping reaches the person as a 400 with its sentence (before, it was a 500 "Failed to update integration"); a `first_rest_hours` above the stored `longest_rest_hours` is refused the same way. No migration.
- **Fix**: Saving the email checker's form no longer puts back a switch that another owner changed in the meantime. On an existing checker the form now sends a field only when the person changed it: `enabled`; in `microsoft_mail_server`, `hotmail`; `others` together with `special_answer_exists` (the one "other Microsoft addresses" switch stands for both); `special_answer_text` (an emptied text goes as an empty string); `checks_per_minute`; and each of the seven numbers and the choice under "When Microsoft stops answering", as before. A form opened and saved sends none of them, a switch turned off is sent as `false`, and a new checker still sends `enabled` and a switch that is on. A text stored outside 10 to 200 characters now stops a save only when the text itself changed or the special switch is switched on. The server keeps the stored value of a field a save leaves out.

## [62.1] - unreleased

- **Feature**: A sender can have a reply address of its own (`reply_to` of an entry of `email_provider.senders`). It wins over the template's for the emails of flows and broadcasts, also for those already waiting; transactional emails keep theirs, and so does a flow that stops when the contact replies. A save that leaves it out keeps the stored one, `""` clears it. Nothing changes until somebody sets it.
- **Fix**: The plain-text part of an SMTP email opens with a name or a sentence, never with a long tracked address. A linked picture at the top (the logo) gives its alt text alone, one further down its alt text and the address, and one without an alt text nothing: the same place is nearly always linked in words as well. Where pictures are the only links of an email, they keep their addresses. A link whose words end a sentence is followed by its address without a colon.
- **Console**: The email checker's settings show its numbers. The table of integrations shows "Checks / min" instead of "Pace / min". "Pace per minute" is gone (the server limits nothing by it, and the stored number is sent back as it is); in its place "Checks a minute in all", 1 to 4, which the line under Advanced of the Microsoft mail server part repeats. Under that Advanced, "When Microsoft stops answering" holds the first and longest rest, the second try, how long after a "no such mailbox" a person is asked again, the number of refusals in a row, the checks between two tests with an invented address, and what happens to people refused twice. A wrong number says its range under its field and stops Save. Only a number that changed is sent, so an older server is not touched. New optional fields: `mail_lane_per_minute` and, in `microsoft_mail_server`, `first_rest_hours`, `longest_rest_hours`, `second_try_hours`, `ask_again_hours`, `refusals_in_a_row`, `control_every`, `unconfirmed`. Under the switches, two more notices of the validator's status, only while Microsoft is on Check: "Microsoft's special reply doesn't count for now" (`special_answer.state` `unconfirmed`, while the other-Microsoft switch is stored on) and "A yes from hotmail.com is not certain for now" (`hotmail_answer`, while the hotmail switch is stored on). The live feed and the rows of a check say "Asked again about …" for a row waiting to be asked again (`asked_again_at`).
- **Fix**: A save under Settings, Integrations that went through no longer says "Failed to save integration" when only the reading of the workspace afterwards fails: the form closes as after a success and a warning says to reload the page, so a new integration is not created twice by a second Save. The same for delete and for setting a default.

## [62.0] - unreleased

**Database Schema Changes** (automatic migration): seven columns on `email_validation_state`, for the limits of the mail-server way of Microsoft's checks: `mail_hotmail_control_failed`, `mail_accepts_all_day`, `mail_accepts_all_passed`, `mail_proof_refused`, `mail_proof_refused_at`, `mail_proof_pending`, `mail_rejected_before` (how many people housekeeping had rejected as invalid in the 12 hours before the last proven spell of refusals; 0 after a stop of another kind). Each has a default or is empty; no row is written. The migration begins with `SET LOCAL lock_timeout = '20s'` (every worker locks that one-row table: after 20 seconds it fails and says so, and nothing is changed) and ends with `SET LOCAL lock_timeout TO DEFAULT`. The way back: a v61 build refuses a database at 62, so `UPDATE settings SET value='61' WHERE key='db_version'` in the system database comes first, with the server stopped; v61 names every column it writes and reads, and ignores the seven.

- **Feature**: The numbers of the mailbox checks are settings, each with today's value as its default and nothing else changed while they are unset: `email_validation_settings.mail_lane_per_minute` (1 to 4, default 4: the starts a minute of the port-25 slot, all providers and the control inbox together; never more than the box holds; the day follows it — the dashboard's `daily_capacity` and the status's `pace_per_minute` are 1,440 minutes of it, bounded by `daily_cap`, and with nothing set every number stays what it was, 4 a minute and 5,760 a day; the older `pace_per_minute` means nothing any more: still loaded, validated and saved as sent, it limits and sizes nothing; `mail_lane_per_minute` does both) and, in `microsoft_mail_server`, `first_rest_hours` (1 to 48, 12) and `longest_rest_hours` (to 168, 48) for the mail-server lane's rests, `second_try_hours` (1 to 48, 12), `ask_again_hours` (12 to 48, 12: how long after a confirmed first refusal a person is asked once more; never less than 12, because 12 hours is our own guess of how long Microsoft refuses a sender and a shorter wait could fit both questions inside one spell; a number stored below 12 reads as 12 and a save that names one is refused naming the field and the range; a change acts on the next confirmation, the people who already wait keep their time), `refusals_in_a_row` (3 to 20, 6: the log and the stop reason say the real number), `control_every` (10 to 200, 50) and `unconfirmed` (`leave_out`, or `add_unchecked` to add a person Microsoft's mail server refused twice without a check). A number out of range is refused naming its field when a save sends it; one stored anyway (a row edited by hand) reads as its default, and a save of something else that does not name it does not fail on it. A save that sends 0 for one of these numbers, or leaves it out (`mail_lane_per_minute` and every number of `microsoft_mail_server`, `checks_per_minute` too), keeps the stored number, and where none is stored it is the default; nothing says any more that 0 or missing is the default, which is only what a number that was never stored reads as. While a mail-server person is due the port-25 slot is now shared by the number of people who wait (a class with no start for 5 minutes first, else the most people per start of the last 10 minutes) instead of in strict turns; the ceilings, and the order while no mail-server person is due, are unchanged. The job's estimate also gives each way Microsoft is asked in its own pace and end (`eta.microsoft_lanes`). No migration.
- **Feature**: Limits on the mail-server way of Microsoft's checks (nothing changes while the way is off). (1) A stop that proves a spell of refusals (six, or the number `refusals_in_a_row` says, in a row; a refusal text; the mailbox that passed before refused as proof) takes back the first confirmations made during it: every second check whose time has not come yet (confirmed less than `ask_again_hours` ago, `reason_code` `ms_invalid_once`) loses its note, stays a second check behind the rest like the others with its tries, and a refusal it gets then is the first again, so after the rest one more refusal rejects nobody and two do. The first refusal of a proving mailbox does the same at the moment it is refused, not only when the next one is answered or the lane stops for refusals, so a lane that then stops for silence, is paused or is started by hand, which forget that pending refusal, has lost nothing; and a first confirmation that is no note yet (`ms_invalid_confirmed`: a good answer marked the waiting people and housekeeping has not made the note, because the job is paused or the worker is held) is taken back too and is an ordinary waiting person again, while a second confirmation (`ms_invalid_confirmed_again`) that housekeeping has not decided yet (the import is paused, the worker is held) is a second check again with the first refusal remembered (state `retry`, `ms_invalid_once`, the tries kept, the job's counters moved in the same statement), due behind the rest at a stop or two hours after the moment without one: its first refusal is from before the spell, but the second one and the good answer that confirmed it are from the spell, so nobody is rejected on them without another question (a good answer passes the person, "invalid" confirmed rejects them). The refused proving mailbox does this once, when its first refusal is pending; the stop or the good answer after it does not do it again. Silence, the control at hotmail.com, the day's limit, a pause and a start by hand leave a second confirmation as it is. The stop, or the good answer of the next proving mailbox, also counts the people housekeeping had rejected as invalid in the 12 hours before (every one of them on a second confirmation) and says so in its log line ("N people were rejected on a second confirmation in the 12 hours before; look at them", only when N is more than 0, no address) and in the status (`microsoft_mail_lane.rejected_before`, omitted at 0; a stop of another kind makes it 0, the next proven spell writes it anew). A start by hand moves every second check to between two hours and `second_try_hours` from now, but never earlier than its own time one that has a note (`ms_invalid_once`), whose time `ask_again_hours` made: only the lower bound applies to it. A note that was due already is from before the spell and stays, and so does every note through a stop by silence, by the made-up control at hotmail.com, a pause, a start by hand and the end of a rest. This changes what [61.0] says of the first refusal that stays true whatever happens. (2) The made-up control at hotmail.com that stays silent or unknown ends as the one that is taken does: the first time its silence stops the lane the lane is marked as rested for it, and after that rest as many silent answers as stopped it, or three accepted ones in a row, begin the reading "Microsoft accepts every address at hotmail.com" (a safe at hotmail.com, hotmail.fr and hotmail.nl is passed as risky, `accepts_all`) instead of a second stop; the code is the one of the control at outlook.com, the words stay apart. (3) That reading passes at most 50 people a day (`EmailValidationAcceptsAllPerDay`: what one control vouches for, and with every sixth mailbox dead at most about 8 bounces a day); a safe beyond it is not decided, keeps its try and place, and the lane rests as the first time (the same reason, the usual 12, 24, 48 hours, but the rest ends not before the next 00:00 UTC, when the count starts anew: a rest that would end the same day is made longer up to then, so the lane does not stop twice for one day's limit, and the log says the real end), after which it goes on with what is left of the new day. The count is on the gate's row, so a restart changes nothing; every time the reading begins or begins again one warning says how many were passed that day, and `hotmail_answer.text` says the number. Special answers read as an unknown pass nobody and need no limit. (5) A proving mailbox that died is not a Microsoft that refuses us: when the mailbox that passed before is refused as proof the next newest one that passed (another address) is asked before the lane stops; the first refused one is remembered on the gate's row until a proof is good or the lane stops, and is not asked again as proof for 30 days if another exists. A second refusal, or no second mailbox: the stop, as before. A pending proof always ends: while the first refusal is pending an answer of the second that can't be read (the special answer's shape for a mailbox at hotmail.com, or a safe at hotmail.com while its control is not good) counts as one silent check, so the lane stops for silence and rests after the usual number instead of taking every turn for ever (with nothing pending such an answer still counts nowhere). When the second is safe the lane goes on, but nobody who waits is confirmed by that answer (the first refusal may be the first sign of a spell): they are released as at a stop (a first refusal is an ordinary waiting row, a second one a second check that keeps its note) and the notes younger than `ask_again_hours` are taken back as in (1); the next proof is a normal one. (6) A row with `ms_invalid_once` says in its `reason` that Microsoft said the mailbox does not exist and that it is asked once more before anybody is left out, and the rows the API lists carry `asked_again_at` (its retry time) for rows in state `retry`. The log says, once each, when the mail-server lane begins a rest and when it goes on by itself after it, each with the reason and no address. The migration adds the columns for (2), (3) and (5).

## [61.2] - unreleased

- **Fix**: A warm-up that somebody holds (`warmup_hold`) no longer promises growth. `senderDomains.list` answers today's limit as `tomorrows_cap_if_clean` while it is held, and the new `tomorrows_cap_without_hold` says what a clean day would have brought; the sender's page says both. When the limits change is as before.
- **Feature**: An SMTP integration says which mail service delivers its mail (None, UniOne, Maileroo or Postal) and, for UniOne and Maileroo, whether the service's own tracking of links and opens is off, under Settings, Integrations. Changing the mail service of an integration that is switched on asks first and says what changes; a refused save now shows the server's own sentence instead of "Failed to save integration".
- **Internal**: `domain.DecideSend`, one function that says why a waiting email may not go (every reason in order, with the time it ends), and the facts of a round it reads (`queue/send_facts.go`). Nothing uses it yet: the worker, the fetch, the pool and the broadcast send exactly as before, and the old checks stay until B1c removes them. The plan is in `docs/send-decision.md`.

## [61.1] - unreleased

- **Change**: Every email sent through an SMTP integration now has a plain-text part beside the HTML (a `multipart/alternative`: the text first, the HTML last; with attachments and inline images the structure nests as before). Spam filters can count an HTML-only message against its sender. This is hygiene, not a cure for cold mail that Gmail puts into spam. It matters for Maileroo and plain SMTP servers; UniOne makes a text part of its own. **This changes every SMTP email on its own, flows, broadcasts, transactional and test sends alike; nothing has to be set.** The text is made from the final HTML that is sent, after Liquid and link tracking, so both parts say the same: visible text only (no head, style, script, comments, hidden preview text or tracking pixel), a line break for paragraphs, headings, table cells and `<br>` and never more than one empty line in a row, list items with "- ", and links as `text: https://...` with the same address as the HTML (only the address when the text is the address or empty; `mailto:` and `tel:` as the bare address; anchors and empty links as the text). The unsubscribe link is a normal link, so it reads "Unsubscribe: https://...". A message with nothing readable in it, or HTML that cannot be read, is sent as HTML alone, as before; the text never fails a send (30 kB of template take under 1 ms). Other providers (SES, Mailgun, ...) are not changed.
- **Change**: The Message-ID of every SMTP email now ends in the sender's domain, `<id@example.com>` with the message's own id, where go-mail wrote a random name at the container's hostname. **This changes every SMTP email on its own.** Characters a Message-ID may not hold become ".", and a From address it cannot use leaves go-mail's own Message-ID in place, so no send fails for it. UniOne puts its own Message-ID over ours, and Maileroo says it does too. A resend of a message keeps its Message-ID; nothing new is stored and `message_history.smtp_message_id` stays as it is.
- **Feature**: An email integration can name UniOne or Maileroo as its mail platform (`platform`: `unione`, `maileroo`, beside `postal`), and then every email tells that platform what it needs in the platform's own header. **UniOne** always gets our message id, `X-UNIONE: {"global_metadata":{"notifuse_message_id":"..."}}`, and gives it back in its events, so a delivery, a bounce or an unsubscribe can be matched to the exact email. It ignored the `X-Metadata` header, which stays as it is for others. **Its own tracking can be switched off**: `provider_tracking` is `""` (the default: the account's own setting stands) or `"off"`, which adds `"track_links":0,"track_read":0` to the same UniOne header, or sends `X-Maileroo-Track: no`. UniOne and Maileroo otherwise may wrap every link again and add their own pixel. A save that leaves either field out keeps the stored value and `""` clears it; `"off"` needs an SMTP integration whose platform is `unione` or `maileroo`, and anything else is refused with a 400 that says so. The sending rule `bounce_stop_skip_platforms` still takes `postal` only, so the mail of the other two can't be left out of the 5% stop. **Nothing of this starts until somebody sets the platform.**

  **Ops, for this release**: no migration. From the release on every SMTP email has the text part and the new Message-ID. The UniOne header starts per integration, when an owner sets its mail service (Settings, Integrations). Set one UniOne integration first and send one test email to an inbox of our own: the id must come back in `unione_events.metadata` (the webhook brings it; UniOne's documentation promises it nowhere for the 10-minute export), and nothing else about the email may have changed. Then the next integration. **Nobody sets `provider_tracking` to `off` for a UniOne integration before UniOne's support has allowed it for the account**; what UniOne does with it otherwise is not documented. The way back for one integration is to clear its mail service (and `provider_tracking` with it in the same save, where it is `off`); it counts at once, also for emails already waiting.

## [61.0] - unreleased

**Database Schema Changes** (automatic migration): `web_stop_reason` and the mail server's `mail_*` columns on `email_validation_state` (the stop's columns a second time: `mail_stopped`, `mail_stopped_at`, `mail_stopped_silent`, `mail_stopped_of`, `mail_stopped_window`, `mail_a_silent`, `mail_a_of`, `mail_b_silent`, `mail_b_of`, `mail_restarted_at`, `mail_restarted_by`, `mail_restart_reason`, `mail_since_check_id`, `mail_rest_until`, `mail_rest_hours`, `mail_second_asked`, `mail_second_answered`, `mail_stop_reason`; the made-up control `mail_control_at`, `mail_control_state`, `mail_control_since`, `mail_control_check_id`, `mail_control_wanted`; and `mail_invalid_streak`, `mail_confirm_asked_at`; the made-up control of the "safe" answers at hotmail.com, hotmail.fr and hotmail.nl `mail_hotmail_control_at`, `mail_hotmail_control_state`, `mail_hotmail_control_check_id`, `mail_hotmail_control_wanted`, `mail_hotmail_control_accepted`, `mail_hotmail_control_rested`, `mail_hotmail_control_unreliable_at`, `mail_hotmail_control_unreliable_check_id`, `mail_control_rested`, `mail_control_failed`, `mail_control_unreliable_at`, `mail_control_unreliable_check_id`). Each has a default or is empty; no row is written. The way back: a v60 build refuses a database at 61, so `UPDATE settings SET value='60' WHERE key='db_version'` in the system database comes first, with the server stopped; v60 ignores the columns.

- **Feature**: Microsoft can be asked by its own mail server instead of the browser (first part; both ways are off, so nothing changes until an owner switches them on). `email_validation_settings.microsoft_mail_server` (`hotmail`, `others`, `special_answer_exists`, `special_answer_text`, `checks_per_minute` 1 to 4, default 2; `others` needs `special_answer_exists`; out of range is refused naming the field, and a value stored anyway reads as its default). A person of a domain asked this way is in the new lane `ms_mail` (provider group stays `microsoft`); the request is plain SMTP, it takes the port-25 slot (4 a minute, one at a time) under its own pace key, so hotmail.com by mail server and outlook.com by browser run side by side, each at its own speed, and a change of the setting moves the people who wait with their tries and their place. While a mail-server person is due, Gmail, the mail server, Apple and every other group together take the slot in turn, the one that started longest ago first; while none is due the port-25 order is exactly as before. The lane has its own stop and rests (more than 5 of the last 30 without an answer, 12, 24, 48 hours, second checks after 12 hours and behind first ones) counted apart in the gate's row (`mail_*` columns beside the `web_*` ones, added by v60); Gmail and everybody else go on while it rests. Microsoft's mail server answers a refusal of OUR server with "invalid" and no text, exactly as it answers a dead mailbox, so an "invalid" rejects nobody until a later good answer of the lane (safe, or the special answer read as "exists"; a risky never confirms anybody, never starts the count of refusals over and is no refusal either) confirms it, and nobody is rejected on one refusal: the first confirmation makes the person a second check 12 hours later (state `retry`, tries kept, reason code `ms_invalid_once`; 12 hours is our choice: nobody has seen how long a spell of refusals lasts, our lanes rest 12 hours for the same reason, and a person who waits half a day costs nothing while a real person rejected does), and only when that check says "invalid" again and a later good answer confirms that too (`ms_invalid_waiting_again`, `ms_invalid_confirmed_again`) is the person rejected, through the whole trust guard; any other answer at the second check decides the person on that answer, and a first refusal that was confirmed stays true whatever happens afterwards: a stop, a pause, a start by hand and the end of a rest do not forget it (a second refusal that still waits for its confirmation becomes a second check again with the first refusal remembered; only a move to another lane, where the browser decides alone, drops it). A role name that Microsoft refused comes back from Reacher as "risky" with `is_deliverable` false (it looks at the role before it looks at delivery): in this lane such a risky with neither catch-all nor full inbox waits exactly like an "invalid" (other lanes keep it as a risky, reason `role`); before the sixth in a row a mailbox that passed before is asked: when it answers, the ones that wait are confirmed and the lane goes on; when it is refused too (also when it is asked at the end of an import), or there is none and the sixth comes, none of them counts and the lane rests ("6 refusals in a row: Microsoft may be refusing us"), and after the rest each is a second check; at the end of an import one mailbox that passed before is asked again; with no confirmation the people are ordinary again after 24 hours with one try used, and the second time end as `in_doubt`, never as invalid and never added without a check. The mailbox that is asked again is always somebody who is still a contact and not on the block list. A temporary error whose text holds 5.7., blocked, S3140, S3150, RP-00 or rate limit is not about the mailbox: no reject, no try used, the lane rests at once. The special answer (4.5.3 and "belong to multiple regions") is read as "exists" (reason code `ms_region`) for the domains of `others` only while a made-up address at outlook.com was asked, did not get it, and was asked less than 50 checks of the lane and less than 12 hours ago (and again after a rest, a pause, a switch off or a start by hand); if the control gets it, that answer is read as unknown for everybody until `special_answer_exists` is switched off and on again, and the status says so (`special_answer`, `microsoft_mail_lane`). A control is good only on an "invalid" from a mailbox that was really asked; a "safe" and a "risky" prove nothing (a single "safe" happens for a mailbox nobody has: 1 of 79 measured; a Microsoft that keeps accepting is the state that begins after a rest, below); one that gets no answer, a safe or a risky counts as one silent check, and after a timeout or a 5xx the control inbox is asked first, so that a checker that is down never rests the lane. A stop, a pause, a method that is off, a mail-server way that is not in use or a start by hand makes everybody who waits for a confirmation of a first refusal an ordinary waiting person again. Reacher asks a random address itself and says "risky, catch-all" when the server takes it, but its rules skip that for hotmail.com, hotmail.fr and hotmail.nl, so when Microsoft accepts everything for a while every dead mailbox there comes back "safe": a "safe" of one of the three is believed (the person passes, the waiting refusals are confirmed, the count of refusals starts over, the mailbox that passed before counts) only while a second control is good and fresh, a made-up address at hotmail.com (the same maker of names, paced like any check, no row, in no figure, with a state of its own beside the special answer's: fresh for 50 checks of the lane and 12 hours, stale after a stop, a rest, a pause and a start by hand). While it is not, the person is not decided and loses no try, the row keeps its place and the control is asked at the next slot; "invalid" from a mailbox that was really asked is good, "safe" or "risky" means another made-up address at the next slot, and three in a row that are not refused stop the lane (single accepted ones happen: 1 of 5 asked live on 13 December, 1 of 34 before) ("Microsoft accepts every address at hotmail.com, so its answers say nothing"; it rests as after any stop and nobody was decided on it); no answer or an unknown is one silent check in the window of its domain and a refusal text rests the lane; a control that is bad again after that rest without a good one between (three taken at hotmail.com, as many silent or "risky" answers at outlook.com as stopped the lane) does not stop the lane a second time but has its answers read for what they are worth, a "safe" at the three domains as at a server that accepts every address (risky, `accepts_all`, confirming nobody) and the special answer as an unknown, for 50 checks or 12 hours (`special_answer.state` `unconfirmed`, `hotmail_answer`), until a good control, a pause or a start by hand. A refusal needs no control, and people at outlook.com never ask for it. An owner can start the mail-server lane by hand: `POST /api/emailValidation.restartMicrosoftLane` takes an optional `lane` (`web` or `ms_mail`, anything else is refused); without it every stopped Microsoft lane is started, and "not stopped" is answered only when none is; who, when and why are kept per lane. `emailValidation.job` and `.jobs` carry `microsoft_by_lane` (`{"web": n, "ms_mail": m}`, the undecided Microsoft people per lane); with two lanes the group's finish is the later of the two, and there is none while a lane with people of the job is stopped. Limits, rests and the other numbers as settings, and the console, come in the second part.

- **Feature**: The email checker's settings page has the switches for it, under Microsoft: "Check hotmail.com addresses at their mail server" and "Check all other Microsoft addresses at their mail server", and under Advanced the checks a minute and the words of Microsoft's special reply. It says when the special reply is no longer trusted, and when the checks at the mail server stopped and go on.
- **Console**: The card "By mail provider" on the page of an import shows Microsoft's two ways as two rows when the server gives the numbers of each way (`microsoft_lanes`), "Microsoft, at its mail server" and "Microsoft, through its web page", each with its people, pace, end and own stop. With one way in use, or a server that gives only the people of each way, it is one row, "Microsoft", and never with a pace that is true for one way only. The notices about stopped Microsoft checks say which way stopped, how many people wait for it and when it goes on; the validator's status tab shows both stops. A server that does not tell the ways changes nothing.

## [60.0] - unreleased

- **Feature**: Of a sender domain's day, at most 5% may be first emails to people without a good mailbox check; a full share waits, everything else goes on. A first email is one to an address nothing of ours was ever delivered to (an email through an integration that reports no results, such as Postal, counts as delivered when it is more than 3 days old and neither failed nor bounced); no good check means the contact's `email_check_status` is not `valid`, or is `valid` with a reason that says the server accepts every address, and an address with no contact has none. The limit holds every sender domain, warming or not, and is counted once across its integrations: floor(5% of the domain's day), at least 1 (the day of a domain with no daily limit is what it sent in the last 24 hours), and, for a domain in warm-up, ceil(5% of its 15-minute window). It comes on top of the limit per mail provider: an email draws from both. The share is per domain: `senderDomains.update` takes `unchecked_share_pct` (0 to 100; left out, nothing changes; `null`, the default 5), and `senderDomains.list` answers `unchecked_share` (`share_pct`, `source`, `day_limit`, `sent_24h`, `waiting`). Flows of a category the workspace leaves out are never counted: the sending rule `unchecked_share_skip_categories` is a list of category names, compared without capitals and spaces around them, `["Welcome"]` until changed, and an empty list stays empty; the flow's category is read when its email is queued. The queue marks such an email when it is queued (`email_queue.unchecked_first`, written for a whole batch in one query), turns the mark off every 5 minutes when a good check or a delivery has come in (beside the sending, 1,000 marked emails at a time, 0.6 s for 12,000), and looks once more right before the provider call: if the mark no longer holds, the email goes without using the share. What was sent of it is kept in `message_history` (`channel_options.unchecked_first`), so a restart does not give the share a second day. Looking for the next emails leaves a full share's marked emails out as a pair with their domain, and takes 17 to 22 ms with 60,000 emails waiting, 40,000 of them marked.

  **Ops, for this release**: there is a migration: two columns (`email_queue.unchecked_first`, `sender_domains.unchecked_share_pct`), and the emails already waiting get their mark in it, in one statement. Adding the columns takes a millisecond and does not rewrite the table; the marking takes 0.08 s for 15,000 waiting emails of 10 kB and 0.3 s for 60,000, with the queue's table locked meanwhile. A trigger on `email_queue` runs for every row the marking touches: with the live hold trigger `brg_bird_hold` it takes about 3 s for 15,000. That trigger also fires when the mark is turned off later; held emails stay held. **Watch for**: the error line in the log with `event` `unchecked_refresh_failed`. It means "newly checked people are not being freed from the 5% limit". crm_verify gets a check for it; until then Ops looks for the line in its regular look. **Two things must be true before this release goes live**: the results of the mailbox checks are on the contacts (brg-crm's `contacts --apply`, run on 13 Dec at 05:45 UTC), and "Check a list" stores its results there too (the fix of 13 Dec, in the same or an earlier release). Count both right before: a checked person whose contact still says "not checked" is held as unchecked.

  **What to expect**: the share is hard. A sender with 625 a day sends at most 31 first emails to unchecked people, 39 at 781 and 48 at 976; the rest of its day goes to checked people, and when no checked people wait, the rest of the day stays empty. An unchecked person leaves the share within five minutes of a good result. A sender with no daily limit that has sent nothing in the last 24 hours sends one such email that day: new people for a sender like that (Judge today) go through the checked upload first, or the sender gets a share of its own. The emails of Welcome flows never count; the setting is the sending rule `unchecked_share_skip_categories`.

  **The way back to v59**: stop the server, `UPDATE settings SET value='59' WHERE key='db_version'` in the system database, start v59. Both columns may stay; v59 names every column it writes and reads, and ignores them. The share no longer holds anything then.

## [59.0] - unreleased

**Database Schema Changes** (automatic migration): four columns on `email_validation_state` (`web_rest_until`, `web_rest_hours`, `web_second_asked`, `web_second_answered`) and one on `email_validation_lane_checks` (`second`). No row is written. The way back: a v58 build refuses a database at 59, so `UPDATE settings SET value='58' WHERE key='db_version'` in the system database comes first, with the server stopped; v58 ignores the five columns.

- **Feature**: When too many mailbox checks at Microsoft get no answer the checks still stop themselves, and now they go on by themselves too: after 12 hours, or after 24 and then 48 when they stop again before 30 checks were made. 30 checks without a stop, or an owner who starts them by hand, bring the first rest back to 12 hours. A lane that is stopped when this version starts rests 12 hours from its stop. Microsoft paused in the settings stays paused until an owner ends it, and the stopped lane does not go on while it is paused: it stays stopped with its time and goes on in the pass after the pause ends and the rest is over. `emailValidation.status` and `.job` say when the checks go on (`microsoft_lane.resumes_at`, `rest_hours`), and so do the import page and the validation status tab.
- **Feature**: A person at Microsoft whose mailbox gave no answer is asked the second time after 12 hours instead of the integration's 30 minutes. When the lane goes on after a rest (whoever stopped it, also an earlier version, and also when the server was down or a pause outlasted the rest) or an owner starts it, every second check that would come earlier than 2 hours after that moment is moved to it; and a second check is asked only when at least 5 first checks of the lane got an answer in the last 2 hours, or no first check is due, so that second chances are not spent on a silent Microsoft. Second checks count for the stop like first ones: when Microsoft stays silent, six silent second checks (more than `web_stop_max` of the last 30) stop the lane and make it rest, and the people not asked yet keep their second check, moved behind the rest; after the rest the second checks go again if no first check is due, and stop the lane again if Microsoft is still silent (12, 24, 48 hours). Second checks do not count as the proof of 5 first checks; `microsoft_lane.second_tries` still counts how many were asked and answered. An import with such a person stays open that much longer.
- **Fix**: The results of "Check a list" are on the people it checked. They stood only in the check's own report, so a contact whose mailbox had been checked still read "not checked". The newer result stays, as with every other check; nobody is added, blocked or taken off a list by it.

## [58.0] - unreleased

- **Feature**: The warm-up plan and the limit per mail provider work together. The plan alone decides how much a sender in warm-up sends, per day and per 15 minutes; of that, a mail provider (Gmail, Microsoft, Yahoo, iCloud, others) gets at most its share. The share comes from the limits already set on the integration (Microsoft 2 of 6 is a third) and grows with the plan, so no number per 15 minutes has to be changed by hand. The largest provider of an integration, Gmail as a rule, has no ceiling, so a queue of nothing but Gmail's people goes out at the full pace; the others keep theirs, and when only Microsoft's people wait they get their share and no more. A share set by hand on a sender is always a ceiling. A sender can have shares of its own (`provider_shares` in `senderDomains.update`, percent per provider, `null` to go back). When a provider's share is used up, its emails wait and the others go on. `senderDomains.list` shows each share, the day's number and what was sent (`provider_limits`). Senders that are not in warm-up behave as before.
- **Change**: The queue keeps each waiting email's sender domain in a column of its own (`email_queue.sender_domain`, filled by the database). Looking for the next emails no longer reads every waiting email: with 60,000 waiting it takes 22 ms where it took 1.3 s.

  **Ops, for this release**: there is a migration. It rewrites the queue's table: about 2.5 s for 15,000 emails, 10 s for 60,000. Nothing can be queued meanwhile; the server runs it at its start, before it sends or takes requests, and a script that writes to the queue in those seconds waits and then goes on. Rehearse it on a copy. After the release, take the slowdowns with factor 1 off all three integrations (`integrations.clearDestinationSlowdown`), or the old numbers per 15 minutes keep holding.

  **The way back to v57**: stop the server, `UPDATE settings SET value='57' WHERE key='db_version'` in the system database, start v57. Both new columns may stay. The limits per provider no longer hold a sender in warm-up then: set the slowdowns with factor 1 again.

## [57.0] - unreleased

- **Console**: When half or more of an upload is already in the CRM, the import page asks "Update them or skip them?" with the numbers in the question and nothing chosen. Under "Skip them" it says how many people are then left to import, and Start waits for the answer. Every new file starts without an answer, and a screen reader is told when the question appears.
- **Console**: The page of an import has a card "By mail provider": for each provider how many people still wait, how fast it is asked and when it should end, with one sentence about the provider that ends last. A paused provider or stopped Microsoft checks stand on top, and when the stopped checks go on by themselves it says when. The card is for a running import only. Under it, a quiet line says how many more people need no mailbox check because the checks of their provider are off. While the validator can ask nothing, no pace is shown.
- **Console**: A broadcast is made on one page: name, list, email, Save. The A/B test, category and tags, tracking, data feeds, night pause and unsubscribed people sit in one section, "More options", which says in one line what is set while it is closed. A save that cannot be made goes to the first wrong field.
- **Feature**: The question before a broadcast is sent says how many people get it, from which sender and on which day the last email is likely to leave, and the button repeats the number ("Send to 4,210 people"). The day is an estimate from what each sender may send in a day and says so; a sender that is stopped is named. A broadcast that reaches nobody cannot be sent. New, read only: `broadcasts.recipients` counts the people of a broadcast as the send would, and `senderDomains.list` answers `pace_per_day`, the number of `binding_limit_text`.
- **Console**: The night pause can be set in four places: for the workspace on Sending rules (with a list of everything that does something else), for a sender in its drawer, for a flow from the list of flows (also while it runs), and for a broadcast in its form. Each place says what is in force and where it comes from, and what saving a change does. A server without the night pause shows none of it.
- **Console**: "Pause all marketing" stands first on Settings, Sending rules. It asks before it stops every flow and broadcast, takes an optional reason, and acts at once. While it is on, every page shows a red line with who paused it, when and why; a page that was open already shows it within a minute. Owners resume from that line or from Sending rules, after reading how many emails wait.
- **Feature**: One switch pauses all marketing of the workspace (`marketingPause.set`, owners only): no email of a flow or a broadcast leaves, Welcome flows included, whatever the night pause of any level says. Sign-up codes and other transactional mail go on. The emails stay in the queue and the flows keep their people; after the resume the usual limits pace them, so nothing goes out in a burst. Who pressed it, when and why is kept with the sending rules (`marketing_pause`), which a save of the rules page never changes, and `marketingPause.get` answers it to every member, with the number of emails waiting when asked (`count=1`). Flows, broadcasts and senders show it as `night_pause_in_force` with the source `all` and no end. `broadcasts.sendToIndividual` goes straight through the provider, past the queue, so while the switch is on it answers 409 with "All marketing is paused. Resume it to send this broadcast." and sends nothing. No migration.
- **Change**: Less to know, less to type in the console. Logs name the flow, broadcast and template of an email instead of showing ids, and filter by those names (`messages.list` takes `automation_id`). Deliverability counts the days of the workspace's time zone, not of UTC (`deliverability.dailyStats` and `topBounceReasons` take an optional `timezone`, an IANA name; without it the days stay UTC). Where a sending service reports nothing back, the statistics say "Not reported" instead of a dash or a zero. A new list can be made inside the import. Nobody types an id for a new list or template any more: it is made from the name, and a taken one is counted on. Pages that are of no use in a deployment are not listed: the audit log and its settings without a licence that covers it, the licence without one, the file manager until a storage is set up; `/analytics` and `/debug-segment` lead to the Dashboard. Every other address still opens its page.
- **Change**: A bounce now has one short answer next to its class: dead, full, spam, ours, later or unknown (`domain.BounceAnswer`, `BounceAnswerOf`, and `Answer` on `BounceVerdict`). The class table is the one place that says it; a recipient_side text is told dead from full by a short list of words of its own, and an unknown text that carries `err_will_retry`, a 421 or a 4.7.x code answers later. Nothing behaves differently: the class, the suppression, the retry, the hold and the count are the same as before. No migration.
- **Feature**: People an upload adds without a mailbox check (Yahoo, a provider whose checks are off, a Microsoft mailbox that gave no answer twice) join its lists mixed in with the checked ones, in the file's order: never a larger share of them than of the people who need a check and are decided. A provider whose checks stand still holds nobody back, the rest join when nobody is left to check, and a file nobody can check joins at once. Until then they are "ready, joins with the others" on the import's page (`ready_unchecked` in `emailValidation.job`). A paused import adds none of them, and a cancelled one drops them. No migration: an import that is running when this version starts follows the rule from then on.
- **Change**: A domain that is stopped, or has spent its day, no longer sends because a read failed. When the sender domains' records or their daily limits cannot be read, the last good read stands in for ten minutes as before; after that the workspace's flows and broadcasts wait until it can be read again (they used to go out with no stop and no limit). While the sends a domain already made today cannot be read after a start, that domain waits. Transactional mail goes on. Logged once an hour as an error.
- **Feature**: Marketing mail (flows and broadcasts) stops at night. Three levels carry a pause — the campaign (a flow or a broadcast), the sender domain, the workspace — and the most specific wins; a level without a setting of its own follows the level above. The workspace's own setting is the sending rule `night_pause` (`mode` `hours` or `never`, `from` and `to` as HH:MM, `time_zone` a known IANA zone; default `hours` `01:00`-`08:00` `Australia/Brisbane`; `from` equal to `to` is refused, `from` later than `to` runs over midnight, and a sender's or a campaign's own hours are read in the workspace rule's zone). A level's own setting is a row of the new `night_pauses` table (`kind` `sender`/`automation`/`broadcast`, `ref` the campaign's id or the normalised domain, `mode` `hours` with `from_time` and `to_time` or `never` with both NULL); a flow of the category Welcome starts as `never` (the migration writes the rows of the flows that exist, and a flow's creation writes its own in the same transaction; changing the category later changes nothing). The pause is checked when an email is about to leave, not when it is queued, so a change counts at once for the waiting emails; a paused email uses no attempt and no place in any limit (the claim and the throttle place go back), keeps its place in the queue and never holds back the emails behind it that may go (the fetch leaves the paused rows out in SQL). The window is `[from, to)`: paused at `from:00` exactly, open at `to:00` exactly. A held row goes back due at once when the next fetch can hold it by itself (its From is in the payload, or its campaign is paused by its own rule); only a row the fetch cannot see — no From address — waits, and never until the end of the pause: at most five minutes, so an owner's change counts for those too within minutes. Transactional mail, the SMTP bridge, system mail and the console's test sends are never paused. The sending day stays single and global (the reset, the judge, the limits); a campaign that sends at night counts in the same day and limits, and the daily cap stays the sliding 24 hours it always was, so a full evening blocks no more of the next morning than today does. A warming domain sends nothing after the reset until its day has been judged — only that domain is held, a judging that fails holds nothing else — and the engine runs its pass at the moment of the reset itself, not up to five minutes later; a round that began before the reset, or a records read stood in from before it, does not let yesterday's judgement cover rows handed over after it. A warming domain's window is `ceil(cap / open windows)`: the 15-minute windows of the day outside the pause in force for that domain (its own setting, else the workspace's) — 68 for 01:00-08:00, so 500 a day is 8 a window, not 5.

  **Ops, together with this change**: raise the hand-set per-15-minute limit of the integrations from 5 to 8, not before: the pause closes 28 of the day's 96 windows, and 5 in each of the 68 that remain is 340 a day. A domain whose warm-up is on needs nothing: it spreads its own day over the open windows. An integration with 1 email a minute sends 1,020 a day at most with the pause, 1,440 without; `binding_limit_text` on the Sender domains page counts the open hours.

  **The way back to v56**: a v56 build refuses a database at 57, so `UPDATE settings SET value='56' WHERE key='db_version'` in the system database comes first, with the server stopped. v56 reads neither `night_pauses` nor the `night_pause` rule: the pause is then gone at once. The table and its rows stay and count again when v57 comes back; a save of the sending rules under v56 drops the workspace's own `night_pause`, which is then the default again. Put the hand-set limit back from 8 to 5 together with it.

- **API**: `nightPause.set` writes one level's setting (`mode` `follow` deletes the row; hours and never as above; permission as the neighbours: automations write for a flow, broadcasts write for a broadcast, what `senderDomains.update` needs for a sender; an unknown or deleted flow or broadcast, or an unknown domain, is a 404) and answers `{night_pause, night_pause_in_force}`. `nightPause.list` answers the workspace rule with its in-force value and every level with a setting of its own that still sends (type, id, name, night_pause); a broadcast is listed while it still sends — not finished (processed, cancelled or failed), or finished with rows still waiting in the queue (pending, processing, or failed with a retry to come) — and a broadcast whose test is done or whose winner is chosen still sends, so it is listed. Everywhere `night_pause` is answered (`nightPause.set`, `nightPause.list`, `senderDomains.list`, `automations.get`/`list`, `broadcasts.get`/`list`) it is one shape: `{mode, from, to}`, `follow` when the level has no setting of its own. `broadcasts.create` and `broadcasts.update` also take `night_pause` (the same checks, written in the same transaction as the broadcast: left out keeps the stored setting, `follow` removes it, and a failed write of either leaves neither) — a new broadcast has no id for `nightPause.set` yet — while `automations.create` and `automations.update` ignore a `night_pause` field in their bodies: a flow's setting is written only by `nightPause.set` (and by the Welcome default at creation). A flow's and a broadcast's `night_pause_in_force` (`mode`, `from`, `to`, `source`, `paused_now`, `resumes_at`) carries the campaign-or-workspace levels, because the sender a flow or a broadcast sends from is not one domain (one entry per sender domain would need a query per row). Mailbox checks and imports go on at night.
- **Security**: `email.testProvider` fills a stored password, token or API key in only when the test goes to the server it is stored for (SMTP: the same host, port and kind of login, with no less TLS; SparkPost and SendGrid-style APIs: the same address). It used to fill it in whatever server the request named, so anybody allowed to run a test could have the password of an integration sent to a server of their own. To test another server, type the password again.
- **Feature**: The checked import does not ask a mailbox again that was asked less than 30 days ago. A person already in the CRM whose contact carries such a result (works, does not exist, full, or a server that accepts every address) passes or is rejected with it, and keeps it with its own date. A check without an answer, what the rules of an import said, and an address blocked or unblocked since do not count. The job says how many (`checked_recently`); a check of a list still asks everybody.
- **Feature**: `POST /api/contacts.setEmailChecks` stores the results of a mailbox check that ran outside this server (the day-1 checks) on the contacts they are about, up to 500 a call, for a workspace owner or an API key. Only the four `email_check_*` fields change: neither trigger of the contacts table looks at them, so no timeline entry, flow, segment run or webhook comes from it. Of two results the newer one stays; what the rules of an import said gives way whatever its date; a result written by a suppression stays. The results that come with an import follow the same rule now: a newer mailbox check replaces an older one, and an address mail was delivered to replaces a check that got no answer.
- **Console**: A contact's page says what is known about the address in one line with its date, on the workspace's clock: "Checked 12 Dec 2026: mailbox works". An address nobody could ask about says so ("Not checked yet", "Microsoft gave no answer", "Yahoo can't be checked").
- **Fix**: A refusal of our own sending domain by mail.com, GMX or web.de no longer blocks the person. Their answer says "mailbox unavailable ... Reject due to policy restrictions" and was read as a dead mailbox; the case code in its link says what it is. `c=r1102` (our domain was on a Spamhaus blocklist) now counts like any other blocklisting of the sender: no block, one try from another sender. Every other code, and the same words without one, are read as before. People blocked by it earlier stay blocked until somebody lifts them.
- **Fix**: Nobody gets a marketing email after unsubscribing or complaining, also when the email was already waiting: the worker reads the person's status on the list once more right before sending, for flows and broadcasts. Such an email is not sent and the message history says "skipped". If the status can't be read, the email waits. Emails meant for unsubscribed people too (notices, a flow's email that isn't marketing) still go.

## [56.0] - 2026-12-12

- **Feature**: The warm-up of a sending domain and the 5% stop move into the engine (they lived in a controller on the CRM box that rewrote each integration's throttle once a day). `sender_domains` gains `warmup_enabled` (off for every row that exists, so no cap changes on the day the migration runs), `warmup_start_cap` (500), `warmup_steps` (the growth scale: 25% for days 2-5, 15% for 6-10, 10% for 11-14, 3% forever after), `warmup_bad_day_cut_pct` (25), `warmup_min_use_pct` (50), `warmup_cap` (the exact limit in force, NULL the start limit), `feedback_source` (`delivery_events`, also when empty, or `message_history`), `bounce_stop_enabled` (true, false or null: null, the default, follows the workspace; the migration gives no domain a value), `bounce_stop_reason`, `bounce_stop_changed_by` and `bounce_stop_changed_at`, `bounce_stop_threshold_pct` (5), and the engine's own `bounce_stop_today_rate` and `bounce_stop_at`; v52's `warmup_day` (from 1), `warmup_status`, `warmup_gates_enabled`, `warmup_hold`, `warmup_start_date` and `last_reason` are reused, and a log of what happened to a domain on each day (`sender_domain_log`, one row per domain, day and kind: judgement, stop, resume) is created. **The warm-up owns the limit while it is on**: the scale has no end and no maximum — a clean, used day grows the exact limit by the next day's step (500, 625, 781, 977, 1221, 1404, 1614, 1857, 2135, 2455, 2701, 2971, 3268, 3595, then 3% a day forever: 3703 on day 15), a bad day cuts it by `warmup_bad_day_cut_pct` never below the start limit, and the limit is kept exactly (`warmup_cap`) because it depends on what happened, rounded to the nearest whole email only where it is used or shown. That number is the domain's day bucket of the queue's destination throttle and the cap of `CheckSenderEligibility` (the pool pick and the worker's last-moment ask), counted once across every integration the domain sends from: there is no second limiter. A warming domain is paced by a window of its own, `ceil(cap / 96)` sends in any 15 minutes, shared by every integration it sends from; the integration's hand-set per-window total and per-destination limits no longer hold it below its limit, while the provider's rate limit per minute and a destination slowdown still bind it. **Once a sending day** (an insert on `(domain, day, judgement)` claims it, so several workers decide a day once) a warming domain is judged on the day before: a clean day (under 10% deferred, 2% bounced, 0.1% complained, no block-code message) that sent at least `warmup_min_use_pct` of its limit grows one day, a clean day that sent less holds the limit and the day number where they are ("28 of 500 sent; the limit grows once half of it is used"; a day on which the sender was really held by its limit counts as used, whatever it sent, if at least 20 were sent: the daily cap is v52's sliding 24 hours, so a late-evening burst can leave the next day little room, and that is not "barely used" — read from `message_history` for the judged day), a moderate miss holds, a bad day (over 25% deferrals / 5% bounces / 0.3% complaints, 5% or more block-code messages, or a day the 5% stop fired on, however the final rate was diluted) moves the day on and cuts the limit — two bad days in a row cut twice, however little was sent; fewer than 20 sends holds (a cut needs a day that can be judged), and a day on which the end of fewer than half of its emails is known (an event, or a bounce) is never clean either, but can still be cut; a day that cannot be read (a source that fails, not one delivery event on a day with sends, a count above the sends) holds, never clean. With the gates off the domain grows whatever the day looked like, except that a stop day is still a bad day and the use rule still applies. Every rate counts messages, not events (a message deferred eight times is one), sent and bounced and complained messages come from `message_history` by the day the message was SENT, and deferrals and block codes come from the workspace's own delivery events (`inbound_webhook_events`: the providers' webhooks and `messages.ingestDeliveryEvents`), by the message they are about, so one reading serves every provider and a late event is its send day's; a message with no From address is no domain's. **The 5% stop**: checked every five minutes, a domain whose hard-bounced messages of today (counted on their send day, so a late bounce is yesterday's) are its threshold or more (5% or more by default) of what it sent, with at least 100 sent (`SenderBounceStopMinSent`, the live rule's `MIN_SENT`; the daily judgement's own minimum stays 20), goes to `held_gate` with the reason in plain words (`5.3% of today's emails bounced`); when the sending day turns every domain whose stop of the day before is still in `held_gate` is `active` again (`held_blocklist` if its listing stands) and can stop again, and the day that ended is judged and the new limit set first, in one transaction per domain, so a release never goes out on the old limit and a judging that fails leaves the domain stopped until the next pass does it all; the stop never touches a `held_manual` or `held_blocklist`, never changes the warm-up day, and cannot be ended early — not by releasing it, and not by switching the stop off or raising its threshold, which count from the next day. `senderDomains.update` takes the settings (start cap at least 1, 1 to 10 steps with whole-number days from 2 strictly rising and exactly the last null, growth 0 to 100, cut 0 to 90, min use 0 to 100, threshold 1 to 50, one of the two sources); switching the warm-up on starts at day 1 and the start limit unless the request gives both `warmup_day` and `warmup_cap`, which is how the live values are taken over at the switch. `senderDomains.list` adds `state_resumes_at` (RFC 3339, UTC: the next reset for a hold the 5% stop made, null for every other hold, for a `held_gate` an API key wrote by other means, and for a stop whose reset has passed while its judging has failed so far), `todays_cap`, `tomorrows_cap_if_clean`, `tomorrows_cap_if_bad`, `next_growth_pct`, `hard_bounce_rate_today`, `binding_limit` (a code) with `binding_limit_text` ("About 480 a day today, held by the domain's limit"), and `history`, the last 14 days with what was sent, the share that hard bounced, the limit that was in force and what happened. Each change the engine makes is one structured log line, with the domain and never an address (`event` `sender_domain_warmup`, `change` one of `grew`, `held`, `stepped_back`, `stopped_for_today`, `sending_again`), only when something changed. **`messages.ingestDeliveryEvents` takes a fifth type, `deferred`**: the server's "not now", stored with its answer for the warm-up and changing nothing else (not the contact, its lists or the message, no timeline entry, outgoing webhook or flow). **The sending day**: the 5% stop, the bounce count behind it (an email counts for the day it was SENT in, so one sent at 23:59:59Z that bounces at 00:00:05Z is the old day's and cannot stop the new one), the warm-up day, the judgement, the half-used rule, the history and the API's "today" run from one reset to the next. The reset is one new setting of the workspace's sending rules, `sending_day_reset_utc` ("HH:MM", default `22:00`, 08:00 in Brisbane, always UTC, never the workspace's time zone; validated and answered by `workspaces.getSendingRules` and `workspaces.updateSendingRules`). A change counts from the next reset of the one in force (the server records it as `sending_day_reset_change`): no day is judged twice, none is skipped, a running stop is not released early, and a second change waits until the first has taken over. The daily cap itself stays v52's sliding 24 hours. The migration adds the columns and the log with `IF NOT EXISTS`; fresh workspaces get them from `internal/database/init.go`. **Round 4.** The stop needs 100 emails sent that day (`SenderBounceStopMinSent`; the daily judgement's own minimum stays 20), and a day it fired on is a bad day also when that day's feedback cannot be read or its counts fail the check. The wake-up at the reset is a release: before a stopped domain is let go, the queued emails of the players the workspace's `cancel_on_release` rule excludes are cancelled, once per pass and workspace, in the transaction of the release and before it (both release paths); when that fails the domain stays stopped, and the log row and the one log line carry the numbers, never an address. `senderDomains.list` days carry `outcome` (`grew`, `held`, `stepped_back`, empty for today and for days without warm-up) and `stopped`; the domain carries `sent_today` and `hard_bounced_today` beside `hard_bounce_rate_today`, from the same reading. Every domain carries `feedback`, what the delivery events say of its messages of the last three days, and `feedback_missing` when it sent and nothing arrived; `scripts/warmup_preflight.py` checks both before a release. `DailyCaps` answers the effective cap itself, in SQL, so a warming domain never runs on `daily_cap` when the queue worker's separate read of the records fails. The answer of `senderDomains.update` to switching the warm-up on says from which day and limit it starts (`warmup_starts`), and a `warmup_hold` left from before is cleared. **Where the stop applies is a choice per workspace**: the sending rule `bounce_stop_scope`, `all` (the default: every sender domain that is not set to false, also one without a record, whose record is made when its stop first fires with no daily limit of its own) or `listed` (only domains whose own `bounce_stop_enabled` is true); a domain set to false is never stopped, and `senderDomains.list` answers `bounce_stop_enabled` and `bounce_stop_applies`. Switching the stop off for a domain it applied to needs `bounce_stop_reason` (10 to 500 characters), kept on the record with who and when. **What the stop counts.** The stop is on for every sending domain, and it counts per email, because one domain can send through several providers at once: every writer of an email's history row now records the integration the email left through (`channel_options.integration_id`, the one of this attempt; no migration). It counts only messages somebody reports on. An integration counts when at least one message it sent in the last three days was reported delivered, or when at least 5 of them, and at least 5% of them, bounced (a sender whose messages all bounce is not silent; a few refusals while we sent are no report). An integration that reports nothing, such as Postal until its results arrive, is left out instead of making the rate look better than it is, and joins by itself with its first result; one whose results stop for three days is no longer counted. `senderDomains.list` says what the stop sees: `bounce_stop_today` (`sent`, `hard_bounced`, `rate_pct`, `left_out`, and `no_results`, the names of the silent integrations), `hard_bounce_rate_today` is the stop's own rate, and `bounce_stop_blind` is true for a domain that only silent integrations send for. An email integration can name its mail platform (`platform`, one known word, `postal`; a save that leaves it out keeps it, `""` clears it), and the sending rule `bounce_stop_skip_platforms` (empty by default) leaves a platform's mail out of the stop, unless the domain's own `bounce_stop_enabled` is true. The daily limits and the warm-up's judgement keep counting all mail. **A save of the sending rules keeps the rules it does not name** (`workspaces.updateSendingRules`): the console's page knows only some of them, and its save put the others, the day's reset and the scope of the stop among them, back to their defaults.

## [55.0] - 2026-12-12

- **Feature**: An **email validation integration** (Settings, Integrations, "Email validation (Reacher)"): the mailbox probe that checks cold addresses. It holds the probe's endpoint URL, the Cloudflare Access service token (the id in plain, the secret encrypted like every integration secret and never returned: the console only gets a hint of its last characters), whether it is on, the pace per minute (4), the daily cap, the delay before the one retry of an unknown (30 minutes), and two options of the rules stage (typo suggestions, disposable check). One per workspace, owners only. Every probe call sends `CF-Access-Client-Id` and `CF-Access-Client-Secret` from it; nothing about the probe is read from the environment. `POST /api/emailValidation.testConnection` (owner) checks one fixed address through the endpoint and token typed in the form, or the stored ones, and answers the verdict or the failure (a 401, a 403 or a redirect to the Access login reads "Access token rejected"). `pkg/reacher` is its client: `POST /v0/check_email`, `GET /version`, the verdict mapped to safe, risky, invalid or unknown with the probe's sub-reasons kept (catch-all, full inbox, disabled, no mail server, role, disposable); a transport error, a 5xx or a refused token is never a verdict about the address.
- **Feature**: The **verified (cold) upload**. `contacts.import` takes `email_check: "verified"` (the console's import drawer will too): the rows are staged in a job, not inserted, and the call returns at once with the job. One background worker (the only place that checks and the only place that enforces the pace) takes each staged address through the rules (AfterShip's syntax, disposable and typo checks, our DNS rules, the workspace's suppressions), skips the probe for an address an earlier email was delivered to, and otherwise asks the probe: safe and risky are inserted through the normal import path (`email_check_source` is `smtp_probe`, status valid or risky with the caveat), invalid is rejected with its reason, an unknown is asked once more after the retry delay and then rejected as unknown. One probe at a time, at most the integration's pace per minute and daily cap, shared by every job and by "check a list", first in first out, the day restarting at the workspace's own midnight. With the integration off, missing or unreachable the rows stay staged and nothing is inserted unchecked. Addresses already held by an earlier upload are skipped (and the same file, by the hash of its normalised addresses, is recognised under any name) unless `import_all_anyway`; `dry_run` answers the new / already-in-a-job split before anything starts. Jobs are listed, polled (counters kept on the job row, so a poll never counts rows), paused, resumed and cancelled (cancel keeps what was inserted); a report CSV (email, outcome, reason, checked_at, then reason code, result, suggestion and stage) is downloadable per job, the last 50 validations of a running job are served as a live feed, and the last 30 days are rolled up (passed safe, risky or skipped, rejected by reason). `POST /api/emailValidation.check` runs the same pipeline on a pasted or uploaded list and inserts nothing. `GET /api/emailValidation.status` is the validator's status block (on, reachable through the integration, the probe's IP on the Spamhaus and Barracuda lists with a canary per list, the day's probes against the capacity, the last error, the last test). Migration v55 adds `email_validation_jobs`, `email_validation_rows`, `email_validation_state` and `email_validation_daily` (new tables only).
- **Feature**: The verified upload is paced and judged **per provider group** (gmail, apple, microsoft for consumer Hotmail and Outlook, yahoo, and everyone else, told apart by the domain name and by the MX host the rules stage already looked up). Each group is asked at its own pace (two a minute by default, Yahoo off), everything over port 25 shares one lane that runs one probe at a time and at most four starts in any minute, and Microsoft's consumer browser checks have their own lane, marked `X-Probe-Lane: web`; the starts are kept in the database, so the windows survive a restart, and a group at its limit is skipped for the next address of another group. Every request names both mail-server methods explicitly, and an answer found by a method that was not chosen stops the worker until a person's Test connection succeeds. What an answer means is a setting of the integration per group: the method (off, smtp or browser; Microsoft and Yahoo ship off), whether a safe answer proves the mailbox (Gmail, Apple and Microsoft yes; a server that accepts every address is recorded as risky, reason `accepts_all`), and what a real unknown leads to after its one retry. A provider whose method is off is never a reason to reject: its addresses are inserted as **not checked** (`email_check_status` unchecked, reason `not_checked`, its own count `not_checked` in the job, the status, the 30-day totals and the report's "added, not checked"). An "invalid" is acted on only while the trust guard holds (the block list says the probe's address is clean, the known-good inbox answered safe in the last 15 minutes, and fewer than 5 of the group's last 50 answers were invalid or under 40% of them); otherwise the row waits. A 429 is waited out and the same address asked again, never a verdict. No migration beyond v55 (it has not shipped).
- **Fix**: Round 5 of the verified upload, from the import screens. (1) One failed status check no longer marks the validator unreachable for fifteen minutes: a failure counts only until something answers after it, so a successful Test connection (which now also records its success) and any successful probe of the worker clear `validator_unreachable` and the status block's cached failure at once. Only the label ever waited on the cache; the worker never read it and asks again on its next pass at the pace the integration sets. (2) Rows waiting for their retry are in the live feed, in state `retry`, stamped with the time of their first try (`checked_at`), newest activity first; the feed index carries the tie-break so the 50 newest are read off its head without a sort. (3) The job answer's `validator` carries `daily_cap` beside `probes_today`, null when the integration has none. (4) `emailValidation.jobReport` takes `only=rejected`: the same columns, the rejected rows alone. (5) **Counts**: people already in the CRM and people on the suppression list are each counted apart from rejected. Both end `skipped` (reason codes `already_contact` and `suppressed`; outcome words `already in CRM` and `suppressed` in the report and the rows), counted in `already_in_crm` and `suppressed`; `rejected` and the reject reasons never hold them, in the job, the totals (`suppressed` is its own total) and the roll-up. A suppressed address found by the rules stage or at the insert ends the same way as one found at staging. For every job, at every stage: `total = inserted + rejected + already_in_crm + suppressed + cancelled + staged + unknown_retrying + approved` (`approved`, new in the counts, is decided and waiting to be inserted; `not_checked` is part of `inserted`). A suppressed row still holds its address in the file, so the same file sent twice leaves no second job. No migration beyond v55 (it has not shipped): `n_suppressed`, the feed index and the address-hold index are part of it.
- **Fix**: Round 6 of the verified upload, from the laptop review. (1) **One address without an answer no longer stops everyone behind it.** Three cases are kept apart. No answer about this address (its own check timed out, 524 or 504, the probe could not reach the mail server, its browser crashed) while the checker is proven good (the control inbox answered safe within its 15 fresh minutes, or does now) is the row's try: the first time it goes to `retry` after the integration's wait, the second time its group's unknown policy ends it with reason code `no_answer` (rejected, or added as not checked). A checker that is down or refuses us (not reachable, a 5xx other than 524 and 504, access refused, or a control inbox that does not answer safe) uses no row's try and ends no row: the row keeps its place and the lane waits. An "invalid" in doubt (the block list can't tell, the group's brake) keeps the row's state and tries and gives it a time it is not asked before, 15 minutes doubling to at most 6 hours (`retry_at` on a waiting row; a new `doubts` count): never a reject on a doubted answer, and the rows behind it go on. The claim, `HasProbeWork`, the ETA and `waiting_reason` (`waiting_for_retry`) honour those times, and a job with rows waiting on a time is not finished. A mailbox the checker found no mail server for (`Skipped`) is no answer about the address either: one retry, then the policy. (2) The web lane can ask the control inbox: it takes the slot of the inbox's own lane, so a Microsoft "invalid" no longer waits for a port-25 lane with work; "could not ask now" (no slot) is told apart from "asked and it did not answer safe", and only the second is recorded (`canary_ok` false) or counted; a safe answer within its 15 minutes is not asked again, the streak path included; a control check owed after a missing slot goes first at the lane's next slot. (3) A safe control answer resets the streak of checks without an answer. (4) A 429 sleeps nowhere: the lane's lease is held until now + Retry-After (30 seconds when it names none), the day's count is given back, the row keeps its place and the pass ends, so no second check starts in the lane before the wait is over and the same address is the next asked. (5) While zen.spamhaus.org lists the probe's IP, or the last control check failed less than five minutes ago, no new address is asked; `validator.hold` (`probe_ip_listed`, `control_inbox_failed`, with `hold_until`) and `waiting_reason` say why. (6) One contact the database refuses (a value longer than its column, which `contact.Validate()` lets through) no longer holds a batch of 500: on a refusal that is about a row's own values (data exceptions, null, check and unique violations) the batch is written again row by row under savepoints, the refused row ends `rejected` with reason code `insert_failed` (the code of the refusal, no value of the contact), the rest go in; a lost connection, a missing list or any other fault, and a batch in which every row is refused, still leave the whole batch approved. (7) **The Microsoft lane stops like the box script's** (brg-crm #94): more than a window's limit of its last 30 checks without an answer (two windows, see the second part of round 6; unanswered is a page the checker doesn't know, a timeout, no_connect; counted across passes, jobs and restarts from the stored checks; a 429 and a checker that is down do not count) stops it, and it stays stopped, also after a restart of the server, until a workspace owner starts it again with `POST /api/emailValidation.restartMicrosoftLane` (a `reason` of at least 10 characters; an API key may not; a successful Test connection does not). Port 25 goes on, the Microsoft rows wait with nothing decided, the job stays open with `waiting_reason` `microsoft_stopped`, and `microsoft_lane` in the status and in a job's `validator` shows since when and "4 of the last 22"; who started it again, when and why are columns on the stop's own record, and only checks after it count. No migration beyond v55 (it has not shipped): the new columns and the `email_validation_lane_checks` table are part of it.
- **Fix**: Round 6, later points. **One address that makes the checker answer HTTP 500 every time no longer stops its lane.** A 5xx other than 524 and 504 proves nothing yet: the control inbox is asked afresh (an answer from before the fault proves nothing now), in its own slot. Safe: the fault is this address's, its try, one retry, then `no_answer`. Not safe: the checker is down, no row's try is used and the lane waits; a control check that got no answer at all from the checker is not recorded as a failed control check. No slot for it just now: the check is owed, and when the owed check has answered safe and the same row fails again the fault is the address's (the row's last error keeps the owing). A refused connection, a TLS fault or a refused token is the checker's at once. The openapi outcome words of a row are `already in CRM` and `suppressed`, not `skipped`; `checked` is `passed` + `not_checked` + `rejected`; the report's file name no longer doubles the `.csv` of the job's name (`email-validation-cold-batch-7.csv`, `email-validation-cold-batch-7-rejected.csv`).
- **Fix**: Round 6, second part. (1) **The trust brake works**: an invalid verdict is a row rejected with reason code `invalid` and an empty result, and the group's window of its last 50 real answers (safe, risky, rejected as invalid; never no_answer, unknown, insert_failed or in_doubt) now counts exactly that, so a group whose answers turn mostly invalid is no longer acted on; `emailValidation.status` and a job's `validator` carry `brakes` (`provider_group`, `invalid`, `of`, `since`), empty when none holds, kept on the gate's row and moved with every real answer. After six doubts (about 14 hours) a row whose "invalid" the brake keeps doubting ends rejected with the new reason code `in_doubt` (never `invalid`, never added as not checked), has its own line in the job's reject reasons and does not hold its address, so the person can be uploaded again. (2) The control inbox is always asked, whatever its provider's switch or pace says (at least one check a minute, always by SMTP over port 25). (3) A batch of fewer than 10 approved rows in which the database refuses every contact ends row by row as `insert_failed`; from 10 rows it is still read as the batch's fault. (4) **The Microsoft stop is split in two windows**: every Microsoft domain except outlook.com stops the lane at more than `web_stop_max` (default 5) of its last 30 checks without an answer, outlook.com alone (exact match, case-insensitive) at more than `web_stop_outlook_max` (default 15), either stopping the whole lane; both limits are validated settings (1 to 29); the status and the job answer show both windows (`window_a`, `window_b`: `silent`, `of`, `max`) and which one stopped the lane (`stopped_by`); a clear refusal and a captcha are not told from a page the checker doesn't know by the checker, so they are simply unanswered in their domain's window. (5) `unknown_page_policy` per provider group (`no_answer`, the default, or `not_checked`) decides how the probe's headless trouble ends after its one retry; it is kept by every other save of the integration. (6) Smaller: the day roll-up takes a passed row's -1 from the day it passed; Test connection holds the lane for a 429's wait; the purge marks its day only after it worked; pause, resume, cancel and the Microsoft restart limit their body; `AbortProbeSlot` is gone; a contact that cannot be written out is refused at staging as `invalid_contact`; `Check` judges the method of the address's own provider family; in a job of kind check an address of a provider we don't check is `not checked` (an upload keeps `added, not checked`); a check asks the suppression list too, its dry run included; `daily_cap` is null in both the status and a job's `validator` when there is none; reasons start with a capital. New columns and indexes are part of v55 (it has not shipped): `email_validation_state.brakes`, `web_stopped_window`, `web_a_silent`, `web_a_of`, `web_b_silent`, `web_b_of`, `email_validation_lane_checks.lane_window`, and the indexes of the answer window, the lane windows and the address hold.
- **Fix**: Second outside reading of the verified upload. (1) **A provider switched to another method while a job runs no longer strands its waiting people.** Each waiting row was stamped with the lane its provider was asked in, so after a switch nobody asked about it and the job never ended. Now they move to the new lane and keep their tries, or, when the provider has been switched off for five minutes (a slip of the switch changes nothing), they are added as "not checked", like the people of a provider that was off from the start. (2) Yahoo switched on without a pace of its own runs at the default pace; it stayed at 0, so its people waited for ever. (3) A check begun before midnight and given back after it takes nothing off the new day's count. (4) A later part of a file that names no hash of the whole file is never reported as "the same file" as an earlier upload. (5) A failed lookup of a job's kind is an error, not the wrong outcome words. (6) **A save of the integration keeps what it does not name**: the settings per provider (field by field), both limits of the Microsoft stop, the pace, the wait before the retry, the probe's IP, the control inbox and the two options of the rules. The console form sends only the fields it shows, so changing the daily cap alone switched Microsoft off without a word. To go back to a default, send the default.
- **Feature**: A verified upload works in the order of its **file** and leaves **people we already know** alone. Every pick (the free rules, the mailbox check, the insert) goes by the line of the file (`row_number`), not by the order the rows reached the database; a retry waits its turn without holding up the rows behind it, the older of two open uploads goes first, and a file sent in several parts names each part's `row_offset` so the parts may arrive in any order. An address that is already a contact of the workspace is, by default (`existing_contacts` "skip"), not checked, not added to the new lists and not changed in any field: its row ends `skipped` with reason `already_contact`, counted on its own (`already_in_crm`) in the dry run, the job, the report and the totals, and it takes no probe slot; `existing_contacts` "update" checks and upserts it as before. An address on the suppression list is refused before any check (reason `suppressed`, its own count) in both modes, and one that is both a contact and suppressed counts once, as suppressed. Both are judged at staging, with one query each for the whole stage batch, and again inside the insert transaction, which is `ON CONFLICT DO NOTHING` in skip mode, so a player who signs up while the file is being checked keeps their contact and lists and the row ends `already_contact`. One job takes several lists, and a passed row gets the contact, **all** the job's list memberships and its own state in one database transaction (a failed list write leaves no contact, no membership and the row approved; a worker killed between two batches leaves nobody subscribed twice), so with the people already in the CRM skipped a half-written contact can no longer be mistaken for a known one. The ETA is served from per-provider-group counters kept on the job row and leaves out the addresses that need no mailbox check (`pending_by_group`, `no_check`, a finish time per group); while the free rules of a job still have rows its `waiting_reason` is `checking_rules`, and while the validator is down `next_start_at` and `finish_at` are absent. A stage with a NUL byte or bytes that are not UTF-8 in one row used to answer 500 for the whole file: such a row is now refused on its own, and a database refusal is logged by its code and condition, never by the values it was asked. No migration beyond v55 (it has not shipped).
- **Change**: The address check's parser, role list, free-provider list, typo suggestion and disposable-domain list are now AfterShip's email-verifier (v1.5.0, MIT; its SMTP check and the daily auto-update of its list are off). What stays ours: the implicit MX by an A record, the null MX, the per-batch DNS cache, the RFC 5321 length guards, and the rule that a typo is rejected only when its domain also has no mail server (a domain that takes mail is risky, with the suggestion carried for the report). The CC0 domain list and its refresh script are removed; the Supabase hook asks the same list. Look-alike domains of the big providers (gmial.com, hotmial.com, yaho.com) are on AfterShip's list and are now rejected as disposable.
- **Fix**: **An import never loosens what protects a person already in the CRM.** Self-excluded, marketing allowed and account disabled (`custom_string_3`, `_4` and `_5`, or the fields the `cancel_on_release` rule names, with marketing allowed) are filled when empty or made stricter, and never looser: a file with "Self-excluded: false" would have made a self-excluded player mailable again. It is decided in the write itself, so a flag the casino sets while an upload runs counts. A checked upload is always bound; `contacts.import` is when a signed-in person calls it, and not for an API key, through which the sync writes the casino's own word both ways. "TRUE", "1" and "yes" are stored as "true", a blank is no value, and when a file names a person twice the strict row wins, also across the calls of one upload. `kept_stricter` in the answer of `contacts.import` and on the job says how many people kept a stricter value.
- **Console**: The import start page reads a country written out ("Australia") as its two letters, and knows the archive's own export, so an import without checks of it also advises to check the addresses first.
- **Fix**: Closing a page of the mailbox check while it loads is no longer logged as a server error, nor is the session check of such a request: a request its caller cancelled is logged as information. A deadline that runs out and a database fault are errors as before.
- **Change**: A **full mailbox is rejected** by the mailbox check, no longer passed as risky: mail to it bounces. Its reason is its own (`full_mailbox`, "The mailbox is full"), in the live feed, the reasons list and the report. An upload also puts the address on the block list as `bounced` with source `full_mailbox`, in the transaction of the decision, and an address that is a contact already leaves its lists as after a hard bounce; "check a list" blocks nobody. **An upload blocks the address of a mailbox that does not exist** in the same way (reason `invalid`, source `mailbox_missing`); the guard that decides whether such an answer may be acted on is as it was, and one in doubt blocks nobody. The report says "blocked by hand" for an address whose source on the block list begins with `manual`. A server that accepts every address stays a pass with a caveat.

## [54.0] - 2026-12-12

- **Feature**: `POST /api/automations.enrolMissed` enrols the people who joined a flow's list while the flow was paused. Pausing a flow drops its database trigger (`AutomationService.Pause`), so anyone who joined the list in the meantime never entered the flow, not even after a resume. The route takes `automation_id`, `joined_after`, `per_hour` (default 250, at most 3600) and `preview`, needs write access to automations, and refuses a flow that is not live or whose trigger is not someone joining a list (subscribed, confirmed, resubscribed). The people are the active members of the trigger's list who joined after `joined_after`, who pass the trigger's own conditions (compiled by the trigger generator and read now), and who were never in this flow: no `automation_trigger_log` row and no `contact_automations` row, whatever its status, also for `every_time`. Anyone remembered in `email_suppressions`, self-excluded (`custom_string_3` is `true`, any case) or disabled (`custom_string_5` is `true`, any case) is left out; an empty or missing flag does not match, as in the cancellation of queued emails before a release. `preview` answers the counts (would enter, already in the flow, left out by reason: suppressed, self-excluded, disabled, conditions not met) and changes nothing. Otherwise the run is a background task (`enrol_missed`) that enrols one person at a time through `automation_enroll_contact`, so the enrolled count, the timeline and the once-log stay right; oldest member first, or highest lifetime deposits first when the workspace labels a numeric custom field "lifetime deposits" or "total deposits" (the answer says which field, `order_field`). Its state lives in the task, so it survives a restart, and a second start while one is running answers 409 with the run's id. `action` steers it: `pause`, `resume`, `stop`, and `status` reads it; deleting the task from the task list stops it too. Each enrolment re-checks every rule under a lock on the person and on their membership row, so two runs at once, or a run and the live trigger, enrol nobody twice. The task system now honours a later `NextRunAfter` that a processor sets when it asks to be run again, which is how the run keeps its pace on its own clock and not the scheduler's tick. The call is audited with the numbers only. No migration.

- **Feature**: A sender domain's mail can now be held, by one word that every send path asks after (`sender_domains.state`: `active`, or held by whoever its word names — `held_manual` a person's hold, `held_blocklist` a listing of the domain checkers, `held_gate` the warm-up gate's, reserved for its seed; a CHECK keeps the column to those four, and any state that is not `active` holds). Until 54 the caps of a domain were enforced (v52) but its holds were not: the pool pick picked held senders anyway and journeys stalled on them, holds lived in hand-made `brg_*` trigger tables on the box, and the stored blocklist verdict meant nothing. From 54 one eligibility function (`domain.CheckSenderEligibility`, which also answers how many the domain may send today against its per-domain cap, counted across every integration its senders sit on, and takes the send's context — which campaign asked, whether the recipient is a new address — for the scope and role rules planned for later) is asked by the pool pick of an automation's email step before a send is queued, so a held domain's senders are never picked and the pool falls back to its other senders; by a broadcast's sender pools, which leave a held domain's senders out and share their volume among the rest; and by the queue worker before the provider call, through the round's snapshot of the records (a snapshot younger than ten minutes stands in when the read fails, so a database hiccup does not lift the holds): a held domain's rows are left out of the round's fetch entirely and stay pending as they are, and a hold that lands after the snapshot releases the row it caught with the queue's retry delay and its attempt returned — a hold never fails a journey or a broadcast row and never burns a row's attempts. A pool left with no sender that may send waits: an email step is looked at again **every hour** instead of falling back to the template's sender, which can sit on the very domain the hold is on, and the rows of a broadcast whose every sender is held are queued and wait in the queue. A sender-side or content-rejection retry whose other senders exist but are only held waits too, and a content rejection's one retry is not spent on it. The pick reads the day's sends of a domain as one grouped count, kept for 30 seconds for each workspace, and the states fresh every time. Through the same audited route as ever (`senderDomains.update`), a person holds a domain with a reason (`held_manual` needs it) and releases **only** a manual hold, with a reason too, which the audit row keeps; the gate's and the blocklist's holds are the controllers' own and are changed by API keys only (a person is refused with a 403 that says who holds it), and the blocklist verdict moves the state itself: a listing holds an active domain and never lifts another holder's hold, a repeated listing moves nothing, the domain of a big mail provider (gmail.com, outlook.com, yahoo.com.au, bigpond.com: the address check's own provider list) is recorded as listed and never held for it, a delisting releases only the hold the listing made, and a hold released while the domain is still listed lands in `held_blocklist`, not `active`. A hold stops marketing mail (broadcasts and automations); transactional mail is not held. The console shows each sender's state with its reason, since and by on the Sender domains page and on the integration's card, with a Hold this domain / Release button (and, for the controllers' holds, who releases them) and the binding rule in plain words, plus a help line naming the order things are judged in: suppression > list status > sender state > pool pick among eligible senders > effective daily cap > provider rate.

## [53.0] - 2026-12-11

- **Feature**: A hard bounce only bounces the player's list when it is about the player's **mailbox**. The database function that turns a bounce recorded on a message into the contact's status on the message's list (`apply_message_status_to_contact_lists`) used to bounce that list for any hard bounce, so a rejection that followed the **sender** (a DMARC refusal, a block list, an unresolvable sender domain) or the mail's **content** (Gmail's "likely unsolicited mail", Microsoft's HM08) still gated the player out of every later email of the flow, though the flow's delay had judged it and retried from another sender. Now the writer says: the delivery-event ingest classifies the reason it stores (the same classes the flow's delay reads, in one place, not copied into SQL) and tells the database through a transaction-local setting, `notifuse.bounce_suppresses`, set just before the message update. A bounce that does not suppress still marks its message bounced, for the delay to judge, but changes no list and writes no suppression; a bounce that does, and every complaint, now also write `email_suppressions` (`record_email_suppression()`, the SQL form of what `contactLists.suppress` writes: a complaint outranks a bounce, `first_seen` the earliest, `last_seen` the latest, the address lower-cased), for one address the suppression is written before the list row, the order `contactLists.suppress` takes, and across addresses the order is fixed by the callers: the message status batch and `contactLists.suppress` each take a per-address advisory lock for every address they will write, in ascending key order, before writing any, so a batch whose triggers reach the addresses A then B cannot deadlock with a suppress of B then A (two such writers each holding one address and waiting for the other's). A writer that says nothing suppresses, as before 53, and a message with no list changes nothing, as before. Migration 53 installs the function and `record_email_suppression()` on every workspace and makes the pre-42 workspaces' second status function (`update_contact_lists_on_status_change`) read the same setting; no table, column or trigger is created, dropped or altered, so no automation trigger function is regenerated. Lists a bounce set to bounced before 53 stay as they are: the classifier lives in one place and the migration cannot run it. The email step's retry-although-bounced exception stays for the journeys in flight when 53 lands and for a writer that records a bounce without saying. The other two ways a provider's bounce marks a contact bounced now remember the address too: a hard bounce with no message to record it on, and the consecutive-soft-bounce threshold, both through `MarkEmailsAsBounced`, which writes `email_suppressions` by the same statement `contactLists.suppress` uses, in the same transaction as the list update and under the same ordered address locks. The threshold itself is now the workspace's own **soft bounce rule** (`soft_bounce_rule` of the Sending rules page): its count, over its window of days, and a rule that is switched off escalates nothing; the default of the rule is five soft bounces over 30 days (the count was three), read from one place for every workspace, so a workspace that never saved its sending rules (which counted five with no window) and one that saved them without touching this rule behave alike, the Sending rules page shows five, nothing changes silently, and an owner lowers it on purpose (the CRM sync reads the same rule through `workspaces.getSendingRules`, so it sees five where it saw three for a workspace that never changed it). Bounce text is classified in one place, the domain package (`ClassifyBounceReason` and the provider-shape `ClassifyBounce`, one pattern list), which the ingest, the flow's delay and the status function's writer all read.

## [52.0] - 2026-12-11

- **Feature**: Every sending domain of the workspace's email integrations gets a record of its own, and its sends are held to that record's `daily_cap` per 24-hour sliding window — on the queue's existing destination throttle, alongside the integration's own rate and throttle limits, whichever is stricter. The cap is enforced by the domain of the queued email's From address, workspace-wide (a domain whose senders sit on several integrations shares one bucket); a domain with no record sends as it always did. A domain that has spent its day is left out of its lane's fetch, as a destination group with no place left already is, so that its backlog, the oldest mail in the queue, never fills the batches ahead of the other domains' mail; and the throttle starts each domain's day, once, from the queue's messages (a broadcast's or an automation's, not a transactional send, which the throttle never charges) that `message_history` holds for the 24 hours behind (it keeps its own history in memory), so a restart does not give a domain a second day; the history holds one row for each message while the throttle charged every try, so after a restart a domain can send over its cap by as many as its retries of the last day, and under it by the rows the worker settled unsent. The workspace table `sender_domains` (fresh installs and a v52 migration for existing databases) holds the daily cap, the warm-up state (day, status, gates, hold, start date, last reason), the blocklist verdicts (status, since, last checked) and the provider's own view of the domain (`vendor_info`); the migration seeds one row per sending domain with `daily_cap` 480, today's effective per-domain pace, and every warm-up and blocklist field NULL, so the day it appears changes no workspace's pace. New routes: `GET /api/senderDomains.list` answers every sending domain with its record (seed values where none is stored), the integrations that use it, the broadcasts and automations whose sender pool has a sender on it, and its last 24 hours (sent, delivered, deferred, bounced, read from `message_history` by each message's From address, after its last at-sign, the way the worker reads it), and asks for read access to the workspace, as the sending rules do; `POST /api/senderDomains.update` writes a record's editable fields, and only those, in one transaction that holds the row's lock, so writers of different fields (the warm-up controller, the domain check, a person in the console) all land (an absent field is kept, validation refuses a negative cap or warm-up day, an unknown status, and a cap over the warm-up target the caller names), writes an audit row with the old and new values, and refuses the blocklist fields and `vendor_info` to everything but an API key — the domain check and the sync write those, and the console never can. The console gains Settings → Sender domains: one row per domain with today's cap, warm-up day and status, gates, blocklist, which integrations send from it and its last 24 hours; a row opens a drawer to edit the cap, warm-up day, status, gates and hold, with the blocklist verdicts and vendor info shown read-only.

## [Unreleased]

- **Console**: A sender domain's drawer shows its warm-up and its daily stop: the start limit and the growth steps as editable lines, the cut after a bad day and the share of the limit that must be used, today's limit and tomorrow's as the server answers them, a bar of the day's bounces against the stop, and the last 14 days as bars with what happened to each; it says when the stop can't see bounces because no integration reports results, and when the limit per minute on the integration holds the domain back; switching the warm-up or the stop off asks first, and Save still sends only what changed. A server that does not answer these fields keeps the old drawer. No migration.
- **Console**: The list of messages (Logs, a contact, the dashboard) says what became of each send in one chip: "Sent" only when a provider took the email, a grey "Not sent" when a check of ours stopped it (an address on the block list), and a red "Not delivered to the provider" when the provider refused it or did not answer. Before, every one of them read "Sent", with "Failed" beside it. The Error column is called Reason and says why in plain words, with the provider's code; for a bounce and a complaint too; the technical text is in the hover. The Failed filter is two filters, one for each. `GET /api/messages.list` takes `is_skipped` (we never asked a provider) and `is_refused` (failed and not skipped); `is_failed` still means both. No migration.
- **Console**: The email checker's settings have a Providers part: Check, Pause or Off for Microsoft and Yahoo (Yahoo has no Check: it says yes to every address), with the number of people a switch-off would add without a check and a question before it, and the pace of the Microsoft checks ("1 check every 3 minutes"). The pages of an import and of a check say when people wait at a paused or a slow provider, and a check's results tell Passed and Not checked apart
- **Feature**: The mailbox checks of one provider can be stopped while its people wait: `groups.<provider>.paused` in the email validation settings. Nobody of a paused provider is checked, added or rejected, whatever its method says; unpausing goes on where it stopped, in file order, with the tries kept. A job whose only people left are theirs says so (`waiting_reason` `provider_paused`, `eta.paused_by_group`) and is not finished. `emailValidation.status` names the `paused_groups` and counts the people of every running and paused upload who are not decided yet, per provider (`waiting_by_group`).
- **Change**: A provider has to be switched off for five minutes before ANY of its people are added as "not checked". Until now that held only for people already waiting for their check; people the free rules had not looked at yet were added at once. A paused upload that is resumed is looked at right away.
- **Change**: Yahoo, AOL and the domains Yahoo hosts can't be checked: Yahoo says "exists" to made-up addresses. Only off (the default) and paused exist for them; a request that names `smtp` or `browser` gets a 400, and a stored one reads as off.
- **Change**: The email checker's day is the UTC day, like every other daily limit: the daily cap, its reset and the 30-day totals turn at 00:00 UTC, no longer at the workspace's own midnight.
- **Fix**: An upload counts as ahead of it only people it really waits behind: those of the same mail provider in earlier uploads. Before, an earlier upload with only slow Microsoft people left made every later one say "queued" and pushed its finish time out by weeks, though its other people were being checked. And with a daily cap the finish time counts a cap's worth a day instead of putting all of the rest on the next day.
- **Feature**: `emailValidation.jobRows` filters by `result` (safe, risky, delivered, not_checked) beside `state`.
- **Console**: In a flow's email step, each sender of a pool can be kept to Microsoft addresses (Outlook, Hotmail, Live and MSN) or away from them, with one select under its name; the default is all providers. When no sender is left for Microsoft addresses the field says that all of them will send there, and the pool can still be saved. Lists of other providers written through the API show as they are and stay until changed. Campaigns do not offer the choice, because the server takes it for flow steps only. No migration.
- **Feature**: `GET /api/workspaces.integrationHealth?workspace_id=` answers, for every email integration of the workspace, what its sends did since the server started, for the Console's Integrations screen ("OK, last send 14:36", "401 login refused, 14:31, 4 errors in 1 h"): `{since, integrations: {<id>: {last_sent_at, errors_last_hour, recipient_errors_last_hour, last_error, last_error_class, last_error_at, waiting}}}`. Only an outcome that reached the provider counts: the queue worker reports it right after the provider call, where the circuit breaker hears the same outcome, and a held sender domain, an integration that is off, a suppressed address, an open circuit, a send cut by the shutdown and a wait for the throttle report nothing. A refusal for the sending pace (the provider's 429) of a queued email is no error while the queue can answer it by slowing down; it only shows the provider was reached. Bad addresses (class `recipient`) count in `recipient_errors_last_hour` only and never become the last error. The numbers are kept in memory (a fixed ring of 60 one-minute buckets for each workspace and integration, one mutex, no query, no migration, nothing on the hot path but a lock and an increment), so a restart empties them and `since` says when the server started counting. Every email integration is a key, also one with nothing to report; what nothing happened to is `null`, never a zero that would read as OK: `errors_last_hour` is `null` until a send has reached the provider since `since` and a number, 0 included, from then on; `last_sent_at` (the provider's last acceptance), `last_error`, `last_error_class` and `last_error_at` are `null` until there is such an event. `last_error` is the provider's text cut to 200 characters with every email address in it replaced by `[address]` (the mask goes first, so no half of an address survives the cut); `last_error_class` is one of the words `pkg/emailerror` already has, `recipient`, `provider` or `unknown`, listed as an enum in the OpenAPI entry. `waiting` is always a number, the emails of the integration pending or failed with a retry to come, from one grouped count by integration id on `idx_email_queue_integration` (no query on `message_history`, which stores no integration). The transactional API and the double opt-in confirmation share one place (`EmailService.SendEmailForTemplate`) and report to the same recorder; test emails, the provider connection test and a campaign's test send do not. Read access to the workspace is what it takes, the permission of `workspaces.get`. Times are RFC 3339, UTC.
- **Console**: Settings → Integrations says in the Health column whether an integration's emails go out: OK with the last send, failing sends in red with their number in the last hour and the provider's words, or that nothing was sent since the server started, which is never called OK. Bounces that go unreported still come before OK. The line above the table counts the integrations with an error, and the drawer has the same in full with the emails waiting (`workspaces.integrationHealth`, read once a minute for all rows). A server without the route keeps the column as it was. No migration.
- **Feature**: Contacts > Import and validation has its other two tabs: Check a list, where addresses are pasted or uploaded and checked with nothing added to any list (a dry run first, then the results with their reasons, the earlier checks and a report to download), and Validation status, which says whether the validator is on and answering, whether its server is on a block list, how much of today's capacity is used, its last error and connection test and what it decided in the last 30 days.
- **Feature**: The mailbox checks of one provider can go slower than one a minute: `groups.<provider>.seconds_between_checks` in the email validation settings (60 to 3600; 180 is one check every three minutes). When it is set it decides that provider's pace and `pace_per_minute` is ignored; without it nothing changes, and 0 goes back to the pace per minute. The gap holds over a restart, the finish time uses it (`eta.seconds_between_checks` names the slow providers), the other providers go on at their own pace, and the control inbox keeps its own. No migration.
- **Feature**: The console has a Contacts > **Import and validation** area (`/contacts/import`, loaded on demand): the history of imports with their state and totals in the workspace's timezone (read in one request every five seconds while one runs and the tab is visible), a validator status chip on every tab, and a New import page. A cold import is staged in a job (the dry run says how many addresses are new, already in an earlier job, or the same file, before anything is staged), one or several lists can be chosen, the page says from the workspace's own automations which live flows the import starts (joining a chosen list, a contact being created), which may start (a segment, rejoining a list, an existing contact updated) and which are paused or drafts, and a confirmation names the live ones before Start. People already in the CRM are skipped unless asked to update them (`existing_contacts`, sent to a server that knows it). A warm / known import keeps today's behaviour through the existing import drawer, started from the same page. Check a list and Validation status are placeholders until their pages land.
- **Fix**: The console's build sets its own memory limit (4 GB) instead of taking Node's default, which depends on the machine: about 2.1 GB in a container with 14 GB, and the build already needs nearly that much
- **Fix**: A queue fetch no longer comes back short — or empty — while another instance's transaction holds the rows at its head. The fetch's inner LIMIT picked the candidates before the outer `FOR UPDATE SKIP LOCKED` skipped the locked ones, so rows locked at the head of the index shortened the round, and a head held longer than a statement (an operator's transaction, a bulk ingest) made the batch empty while the due rows behind it waited. The lock is now taken on the candidate scan itself: each eligibility branch is a CTE whose `FOR UPDATE SKIP LOCKED` sits above its sort and below its limit, so a branch skips the rows another instance holds at the head of its index and keeps reading until it has its limit of unlocked rows, and the outer select locks nothing. The branches select the rows' own columns and the outer pick takes theirs, so the round is handed the rows as the lock re-read them — not the snapshot's stale version of a row another transaction updated between the statement's snapshot and its lock. The three statuses being disjoint, the statement locks at most three times the round's limit, fewer whenever a status has fewer due rows than that (the steady state, where the pending branch alone fills the round). The priority/age order, the lane/group/domain exclusions and the claim semantics are unchanged, and a 60,000-row backlog still reads through the status indexes (no sequential scan, 0.62 ms a fetch). No migration.

- **Console**: The import start page matches an archive export by itself and leaves out who must not be imported. Column names are compared without capitals, spaces, underscores, hyphens, dots and a unit in brackets ("Deposits ($)"), so `EmailNormalized` (else `Email`), `FirstName`, `Surname`, `PhoneNumber`, `CountryCode` (before a `Country` of full names), `State`, `Postcode`, `Language`, `Brands` (else `PrimaryBrand`), `Deposits` and `DepositCount` go to their fields, the last three to the fields the workspace labels "Archive brand", "Archive deposits (A$)" and "Archive deposit count". Every other column is folded into one line ("N columns are not imported", Show them), and the matching a person ends with is remembered per workspace in the browser for the next file with the same headers (names only, "Matched as last time", Match again). A cold import offers, ticked, to set Self-excluded false, Marketing allowed true and Account disabled false for everybody in a file that has no column for them (text fields found by the workspace's own labels). People are left out before anything is sent, the dry run included, cold and warm: not marketable, self-excluded, under 18, disabled, flagged for fraud or a test or demo account, read from the columns Marketable, SelfExcludedEver, IsSelfExcluded, AgeAtDataEnd, AnyDisabled, AllDisabled, IsFlaggedForFraud, IsTestingUser and IsDemoAccount (anything but the right value leaves a person out, an empty cell included, a column empty in every row is ignored, each person is counted once, and it goes by person: the same address on another row, in lower case, in the column matched to Email or in EmailNormalized or Email, is left out with it). The page says how many and why, by number only, and there is no switch to let them in; those columns are not part of the matching and no value of them is imported. Amounts with thousands commas ("49,998.75") now arrive as numbers in every number field, a language written out ("English") is stored as its code, and a country that is not two letters is left out. A cold import that skips people already in the CRM says, where the choice is made and when a list is chosen, how many of the file they are (a yellow notice with an Update them button when they are half or more, a quiet line otherwise). A warm import, and any import into no list, asks first in one confirmation ("These people are added without checking their mailboxes", "No list is chosen. Flows that start from a list won't email these people", then the flows that start); a list that comes from the archive (a tags column with an `archive_` or `_archive` tag, or the 14 columns of the archive's template) is sent back to Cold (verified) there. The page of a finished import that added nobody says why, the biggest reason first, and what to do next. Every import button of the console (Contacts, a list's) opens this page, a list's with that list chosen (`?list=<id>`, read once); a column named by a field's technical key is shown by the CRM's name, and the technical names and the English names of the fields match in every language of the console. No server change.
- **Console**: An import without checks (Warm / known) runs on the import page itself; the old import drawer is gone. The page shows how far it is, what happens to the people, and the rows that were not added with their line, address and reason; the download now holds the rows that failed too, not only the refused addresses, and all of them. Pause, Resume, Cancel and going on from the last row when the same file is chosen again within 7 days work as before, with progress saved by the old drawer too. Leaving the page while it runs, or is paused, asks first. When the server can't be reached the import stops before that batch and can go on with it, in place of marking everybody left as not added. The line of a row is its line in the uploaded file, also when people of the file were left out
- **Feature**: Each import in Contacts > Import and validation has a page of its own, opened from the history or after Start: while it runs it shows its progress, why it waits, the server's own estimate, a live feed of the last 50 checks and Pause, Resume and Cancel, and once it has ended it shows what went into the list (safe and risky apart), who was not checked, already in the CRM or suppressed, the rejects by reason and the report. The page also says when the Microsoft checks stopped themselves (since when, how many got no answer, how many people wait), lets a workspace owner start them again with a reason of at least ten characters (everybody else reads that an owner can), and words the waiting reasons of a validator on a block list, a failed test address and a wait for the next try, and the providers whose answers are not trusted for now.
- **Fix**: A relay that stops answering once its connection is up no longer holds an integration's whole SMTP round. Only the dial and the TLS handshake had deadlines; everything after them — the greeting, EHLO, STARTTLS, AUTH, MAIL FROM, RCPT TO, DATA, the body and its final reply, QUIT — waited for the server for as long as it pleased, and the SMTP lane holds one slot at a time (`SMTPSendConcurrency` default 1), so the hung send held the integration's next queued rows too, with nothing logged. Every exchange now waits at most the command deadline, and no exchange's deadline goes past the message deadline, so a conversation of many exchanges cannot outlast its message either: 30 s per command (the dial's own value — this client hands a pre-composed message to a relay it authenticates with, not the arbitrary traffic RFC 5321's minutes-long timers are sized for), 120 s per message (roughly a dozen exchanges at the command deadline, a message with CC and BCC recipients), both configurable (`SMTP_COMMAND_TIMEOUT`, `SMTP_MESSAGE_TIMEOUT`; a non-positive or unparseable value falls back to the default, since no deadline at all is not on offer). The message body is bounded by progress instead of by one exchange — each chunk written re-arms the patience, so a large message on a relay that keeps reading, however slowly, goes through where one whole-body deadline failed it, while a relay that stops reading mid-body is refused within one idle period; the reply after the terminating dot gets a scanner's patience (2 minutes, still capped by the message deadline) because content scanners read the whole message before they answer, and QUIT gets 5 seconds and cannot fail the send — the message was accepted before it. A cancelled send — a stop that has waited out its shutdown grace — is refused before each exchange and unblocked while it waits, instead of waiting for the next deadline; the dial and both TLS handshakes run on the send's own context too, so a cancellation surfaces as a cancellation wherever it lands, not as an i/o timeout. When it is the message cap rather than one exchange's patience that fires, the failure says the message deadline was reached rather than blaming a command the server did answer. A server that takes the whole message and then never confirms it may have accepted it, so its retry can arrive twice: each one is logged with a running total for the integration (`unconfirmed_total`). On the timeout the send fails as a retry: the queue's classifier reads it as a retryable provider error, so the row is retried — not bounced, not given up on — and the failure's text names the stage and the timeout, and no address, in the queue row's last_error and in the worker's own failure logs alike: the settlement's warning no longer carries a recipient field, and the classified error's debug line redacts an address the server's own refusal quoted. No migration.
- **Console**: Settings → Integrations is three tabs, Email sending, Email validation and Other, in place of one long page of cards. Each sending integration is a row (a card on a phone) with its on/off switch, the state of its senders' domains with the worst hold named, whether the provider reports bounces, its slowdowns, what it sent in the last 24 hours against the lowest daily limit in force and which limit that is, its pace, its throttle and its domains. The switch asks for a reason both ways, says what happens to the emails first, and afterwards how many wait or were cancelled. What the card also held (slowdowns, sender state, webhooks, used for, details, delete) is in the integration's drawer, with the two notes of each sender. The validation integration is a row with its own switch, its limits, and a connection test whose last answer and time stay on the page. What could not be read is said to be unread, never shown as normal.
- **Console**: Settings → Sender domains is redrawn to read at a glance. The table uses the whole width of the window, with the domain and its edit button pinned; the state comes first and names who holds a domain (a person, the bounce gate, a blocklist) and since when; the last 24 hours are a column each with the bounce percentage, red above 5% once a domain has sent 100 emails; a line above counts the domains, the held ones and the ones above the gate; and every empty value is a word ("No cap set", "Not checked", "In no pool") instead of a dash. Holding and releasing a domain moved into its drawer, which follows the server after either. On a phone each domain is a card, the held ones first. Dates read on the workspace's clock. `console/e2e-live/` is new: Playwright checks of a screen against a real test server, with nothing mocked (`playwright.live.config.ts`).
- **Feature**: Every release of held mail now cancels, first and in the same transaction, the queued emails of players who self-excluded or whose account was disabled after their mail was queued. Until now that was Ops' own script, run by hand before every release (`scripts/server/cancel_excluded.sql`, brg-crm #84); now `senderDomains.update` does it inside the write, whatever takes a domain from a held state to `active` or raises its cap from 0 — the console's release button and an API key's alike — and a cancelling that fails fails the release and leaves the hold standing. The selection is the script's, so the two give the same numbers: the whole queue (not only the released domain's rows) joined to contacts on `lower(email)`, `pending` and `failed` rows locked `FOR UPDATE` under a 5 s `lock_timeout` and turned into the new `cancelled` status with the script's own `last_error` wording; `processing` rows are mid-send, left alone and counted. What the rule blocks is the new `cancel_on_release` sending rule, two checks whose default is the CRM's own flags (`custom_string_3` self-excluded, `custom_string_5` disabled, blocking on "true" in any case); an empty or wrongly-sized rule is refused, so the cancelling cannot be switched off by leaving it out, and a workspace that never saved its rules runs on the default. The answer, the audit row and the log carry the numbers only — `released_waiting` (the domain's queued emails that may now go), `cancelled` in all, of which `cancelled_self_excluded` and `cancelled_disabled` (a row both flags mark is counted in both, as the script counts it, so the two don't add up to the total) and `already_going_out` — never an address. `preview: true` answers the same numbers, asks for no reason and writes nothing, not even an audit row. A cancelled queue row is terminal for the worker (never fetched, never retried, not swept by the retention window) but the delay step behind it keeps waiting on it, so the journey of an excluded player stays parked and the flow queues no later email for them. No migration.
- **Feature**: Every email integration has an on/off switch, `workspaces.setIntegrationEnabled`, that stops the whole provider without touching anything else. An integration that is on stays on until an owner switches it off with a reason (required to switch off and to switch back on, at most as long as a sender domain's `state_reason`); each change is audited against the integration with its old and new value and that reason, and setting what is already set is a success that changes and audits nothing. The switch lives in the workspace's integrations (no migration), an integration stored before it existed never names it and so reads as on, and `workspaces.updateIntegration` keeps the stored switch whatever its body says or leaves out: the switch is written alone, on the row as it is at that moment, and every save of the workspace keeps the stored one, so neither can undo the other. Switched off: the queue worker gives the integration no lane (nothing of it is fetched, claimed, failed or counted as an attempt, and its rows wait as they are — an integration that is off is not missing, so the orphan pass leaves its rows alone and no row is ever moved onto an off integration or off one because it is off); a flow's sender pool leaves its senders out as a held domain's and the others share the volume, a pool left with no sender that may send waits hourly with skip_reason `integration_off`, and a step with no pool queues as it always did and its row waits; a broadcast's pools fall back the same way; transactional sends and test emails through it are refused at once with a 4xx naming the switch and its reason, nothing sent by another provider instead. The campaign test to one address and a sign-up's confirmation email are refused the same way. Switching an integration back on is a release like any other: the queued emails of players the `cancel_on_release` rule blocks are cancelled first, a cancelling that fails leaves the integration off, and the answer and the audit row carry the numbers under `release`. `preview: true` answers the same numbers, asks for no reason and writes nothing. Receiving is untouched: webhooks and the bounce and delivery sync of a switched-off integration keep working. The route answers the integration without secrets plus `waiting`, how many of its emails are pending or failed-with-a-retry in the queue; `workspaces.get` answers the switch (`enabled`, `disabled_reason`, `disabled_at`, `disabled_by`). Other integration types are refused — the mailbox probe's own enabled lives in its settings and moves with them.

- **Console**: Releasing a sender domain says first, in the dialog, how many waiting emails go out and how many are cancelled because the player excluded themselves or the account is disabled (`senderDomains.update` with `preview`, which writes nothing); when the numbers cannot be read the dialog says so and the release still works. The hold dialog, the note under the table and a cap raised from 0 say the same rule in words.
- **Fix**: A page cursor that `messages.list` or `webhookEvents.list` never handed out is answered with a 400 that says so, instead of a 500 and two error lines in the log. A cursor sent without URL-encoding now works: its "+" arrives as a space, which no cursor holds, so it is read back as "+". `automations.nodeExecutions` answers 404 when the contact has no journey in that automation, where it used to answer 500 and log an error that named the contact's address. No migration.

- **Feature**: A new kind of integration, "Email validation (Reacher)", holds the connection to a mailbox checker: its address, an optional Cloudflare Access service token (stored encrypted, never shown again), on or off, checks a minute, a daily limit and how long to wait before asking again. "Test connection" checks one fixed address of ours and says whether the checker is reachable. Nothing uses the integration yet. Every request names the mail-server method for addresses hosted by Microsoft and Yahoo, and an answer found any other way is refused: left to itself the checker types those addresses into the provider's password-reset page. No migration.
- **Change**: The address check of every import now takes its disposable-domain, role-name and free-provider lists and its address parser from `github.com/AfterShip/email-verifier` v1.5.0 (MIT; its own SMTP check and list download are switched off). Our own disposable list and its refresh script are gone. The typo rules stay ours, because the library has no Australian provider. Over 174 sample addresses the only changes were more role names (hello@, manager@, hr@ and the like, still imported), `outloo.com` now refused, and one domain with no mail server now called disposable. No migration.

- **Fix**: The consecutive-soft-bounce count counts only bounces that suppress the address. The counter summed every stored bounce event of the address since its last delivery, so sender-side rejections (a blocklist, a DMARC refusal, a refused sender address) and content rejections (Gmail's "likely unsolicited mail", Microsoft's HM08, Postmark's MessageContent/RuleBlocked) — which the classifier deliberately marks non-suppressing, because they are not about the mailbox — pushed a valid address toward the threshold: with the default rule of five, three content rejections followed by two genuine soft bounces suppressed an address whose mailbox had never failed. Now each stored bounce is classified at count time exactly as its ingest classified it: through the one construction of the classifier input (the event's own bounce fields under the provider kind its source and integration_id resolve to — a built-in provider's own source names its kind, a delivery-event row is the sync's integration_id (`delivery-events`) and classifies as SMTP whatever its source says, the kind its ingest judged it as — the source alone would misjudge an ingested ses row as the SES webhook's, since ses is both a sync provider and a webhook source), asking both questions of the one classifier home — how permanent the bounce is (`ClassifyBounce`: only a SoftCount verdict counts, never a hard one) and whether its stored reason suppresses (`BounceCountsTowardSuppression`). The query itself keeps no hand-kept SQL list of ignored subtypes (the SES-only list had already drifted from the classifier and let Postmark's message-level rejections count); it returns one row per distinct stored reason, with the number of events carrying it, and the classifier runs once per distinct reason. A rejection that followed the sender or the mail neither counts nor breaks the streak, so the count's "consecutive" stays "since the last successful delivery", the only reset a player's address knows, and such a soft bounce does not even trigger the count query. A bounce stored before the bounce columns existed counts as it always did (its empty fields are the classifier's safe SoftCount and its empty reason suppressing). Five genuine soft bounces escalate exactly as before. No migration.

- **Fix**: The links of an email no longer change a subscription when their page loads. The footer unsubscribe link (`action=unsubscribe`, with the list's token) opened the notification center, which sent the unsubscribe as soon as it loaded, and the double opt-in confirmation link (`action=confirm`) sent the subscribe as soon as it loaded, so the link scanners that open every link of a message (Microsoft Safe Links, Proofpoint, Mimecast) and headless renderers unsubscribed players who never asked to leave and confirmed subscriptions nobody asked for. The page now asks first. The footer link is treated as the List-Unsubscribe header link already was (`action=confirm_unsubscribe`): it names the list and asks, and only the visitor's click on the Unsubscribe button sends the unsubscribe, after which the success banner shows. The confirmation link shows a "Confirm subscription" card naming the list, and only the click on its button sends the subscribe, after which the existing success or failure banner shows; a membership that is already active is told so without asking, and one already bounced or complained is not asked, as with the unsubscribe links. Emails already sent carry the same links, so they ask too. An unsubscribe link still scopes the page to its one list (or to the unsubscribe-from-everything action when it names none), and its token never subscribes: a link that carries one and says `action=confirm` shows no card and subscribes nobody. The server is unchanged: no GET or HEAD on `/unsubscribe-oneclick` (it redirects to the confirmation page), `/unsubscribe`, `/subscribe` or `/preferences` ever changed a subscription (the server confirms a pending membership only on the POST `/subscribe` the card's button sends, with the email HMAC the link carries), the RFC 8058 one-click POST of the mail client's Unsubscribe button and the page's JSON POST to `/unsubscribe` unsubscribe as before, and the `List-Unsubscribe` and `List-Unsubscribe-Post` headers are as they were. No migration.

- **Fix**: A message sent again goes out from the sender its queue row has now, and its history row says so. The row was re-dated at the re-send and cleared of its failure, but kept the channel options (the From address, its name, the reply-to) of the attempt that failed, so a message an operator requeued onto another integration, with a From that integration owns, still read as the first sender's: a sender domain's day and its restart seed, the warm-up, a bounce and a delivery event matched by time and sender were all charged to a domain that sent nothing. The mark the worker writes just before the provider call (`BeginResend`) now takes the channel options of this attempt, built by the same function as the write of the send, and the upsert takes the options of a send written over a failed row in the same statement that re-dates it, with the Message-ID a stop-on-reply row carries; a first send and every other write are unchanged, except that the From name the provider is given (the queue row's own) is now recorded for every send: until now only a name set by the email's own options was, so a row sent under the sender's name had no `from_name`. `message_history` stores no integration or provider kind of its own: the From is what attributes a message. No migration.

- **Feature**: `CUSTOM_ENDPOINT_TRUSTED_HOSTS`, a comma-separated list of exact hostnames an operator sets in the environment, lets those hosts be a workspace's custom endpoint without the DNS ownership check on `workspaces.update`, which a host behind another Cloudflare account than the API endpoint can never pass (its proxied addresses differ, and Cloudflare refuses a cross-account CNAME to a proxied host, error 1014). Entries are trimmed, lower-cased and stripped of a trailing dot and compared with the endpoint URL's host (port dropped); hostnames are ASCII (an internationalised name is written in its `xn--` form, and a look-alike character is never folded onto an ASCII letter), there are no wildcards, and an entry with `*`, a non-ASCII character, an IPv4 address in any notation a browser accepts (`127.1`, `2130706433`, `0x7f000001`) or that is otherwise not a valid hostname is ignored, the startup log naming its position and never its value. A listed host skips the DNS lookup and logs `custom endpoint <host> is on CUSTOM_ENDPOINT_TRUSTED_HOSTS; DNS ownership check skipped`; every other host is verified as before, the URL is validated as before, and an unset or empty variable changes nothing. No migration is needed.

- **Fix**: A message that failed and is sent again is dated at the send that goes out, and a row whose history cannot be written no longer holds its integration. A campaign's retry revives a failed queue row with its own message id, and the history row of that id kept the date of the attempt that failed, days before: the delay after the email counted from that date, a delivery or bounce event matched by address missed the message (the event fell outside the window that starts at the old date), and a sender domain's day was counted from it. The worker now marks the history row of a message it has tried before as sent, just before the provider is called (after the throttle handoff, and before the stop-on-reply row of a Mailgun automation email): `sent_at` is the send that goes out and a recorded failure is cleared; the repository's upsert does the same for any send written over a failed row. No migration. If the provider then refuses the message and that refusal cannot be written to the history row, the queue row is not retried or given up on as if all were well: it is moved aside and its next attempt marks the row again. That mark is also the write that meets a history row another transaction holds (a bulk ingest of delivery events, an operator's UPDATE left open): it waited for the lock for ever, with the email's place, and an SMTP integration has one place, so one such row stopped the whole integration with nothing logged. Every history write on the send path now waits `HistoryWriteTimeout` at most (5 seconds). A row whose history cannot be written is not sent: it goes back to the queue, due later (the queue's retry delay, doubled each time), is said once in the log with no address, and is given up on as failed after seven tries, so the rows behind it are sent. The count of tries is on the row (`payload.moved_aside`), so a restart of the worker does not start it over, and a retry that revives the row starts it again. A send that panics is settled instead of ending the worker.

- **Feature**: An email step of a flow can send its **recently active players first**. The step's optional `recency_priority` names up to ten contact fields — a custom datetime column (`custom_datetime_1..15`) or a top-level key of a custom JSON field (`custom_json_2.last_play_at`) holding an RFC 3339 timestamp or a plain date — and one to three ascending day tiers (say 180 and 730). At enqueue the step reads the latest valid timestamp among those fields off the contact it already has loaded (no extra query) and queues the email into the matching band of its own priority: a normal step writes 5, 6, 7 (and 8 at three tiers), a high one writes 1, 2, 3 (and 4), so the freshest players of the step go first while the high band still stands entirely before the normal one, and a player with no valid timestamp on any field lands in the last band, behind every dated one. A plain `YYYY-MM-DD` value names a calendar day, not a moment: its age is the difference of calendar days, both sides UTC, so a date exactly at a tier's edge falls within the tier whatever the hour of the send. Tiers are capped at 3650 days (ten years). The queue's existing priority order does the rest; unparseable or missing values are ignored, a step without the setting queues exactly the 3/5 it always did, and the flow editor's email step form offers it as a "Send recently active players first" section (field picker with free-typed `custom_json_N.key` entries, capped at the ten fields the server accepts, tier inputs defaulting to 180 and 730 days). A draft saves the setting with no field picked yet, as it saves a step with no template, though the tiers it already spells must be valid (at most three, ascending, 1 to 3650 days); a flow whose email step has one cannot be activated until a field is picked, and an edit to a flow that is already live is held to the same check, so the executor never meets a setting it would fail every email on. The form's "Add tier" stops at 3650 days and is disabled when no larger tier is left. The setting lives in the automation node's config JSON: no migration, no version change.

- **Feature**: A sender pool entry of a flow's email step can be limited to mailbox providers: `only_groups` names the destination groups (`gmail, microsoft, yahoo, apple, other`, the destination throttle's groups) its sender may take, and `except_groups` the ones it may not; an entry with neither list serves every group, as every entry did before. The recipient is classified by the destination throttle's rule table (no DNS), the pool is narrowed before the weighted pick, and the weights of what is left carry on in proportion. When no entry serves a recipient's group the whole pool sends — never a failed send — with one warning per automation, step and group. A sequential pool with group-limited entries keeps its turns for each group, so a group's senders share that group's volume by their weights however the groups' recipients interleave; a pool without group lists keeps its one position as before. The classifier is the throttle's domain list, with no MX lookup: a custom domain whose mail is hosted on Microsoft counts as `other`, not `microsoft`. The lists apply to flow email steps only: a broadcast variation's sender pool that carries one is refused at create and update (a broadcast's sending does not classify its recipients). The lists are validated where the pool is (unknown group, both lists on one entry, a group listed twice) and go through the existing automation API; no console change, no migration (the pool lives in the automation's config JSON).
- **Feature**: The console fits a phone and a laptop alike, and shows only what this deployment uses. Below 768 px the side navigation and the Settings menu are drawers behind menu buttons, the header keeps the workspace switcher, Help, language and the account menu on screen, and no page scrolls sideways: tables scroll inside their own box (the dashboard's failed-messages table, which used to run out of its card, hides the columns that are empty for every message and gives Error a fixed width with the whole text in a tooltip). Smaller changes in the same pass: the contacts table's refresh and column picker sit in a toolbar above it with a visible scroll bar; Danger Zone is drawn as one (red alert, red field on a typo, red button once the ID matches); the audit-logs licence notice is a plain info banner with one sentence, and Settings, Audit logs keeps only the retention setting and a link, the log and the notice living once under Logs; Sending rules puts each switch on its label's row, spaces its cards 16 px apart, uses one help-text style and keeps Save in a sticky bar; the Web Analytics install snippets wrap long lines and have the Copy button in a header row; the contact drawer draws labels muted and values in the primary colour and puts empty fields behind "Show empty fields". A new `console` block in the workspace settings (`workspaces.update`, owners; `show_blog`, `show_web_analytics`, `show_smtp_bridge`, `help_url`) chooses which optional sections the menus list: Blog, Web Analytics and SMTP Bridge are hidden unless switched on under Settings, General (their pages still open from a direct link), and the Help menu, whose "Documentation" and "Report An Issue" items opened the vendor's public docs and GitHub issue tracker, now leads to the workspace's own help link or is not shown at all. A `workspaces.update` body that leaves `console` out keeps the stored block. No migration is needed: the block lives in the workspace's existing settings JSON.

- **Fix**: A flow no longer advances past an email its recipient rejected for who **sent** it. Live on 10 Dec 2026, 25 players' day-2 emails were accepted by Bird and then rejected by Gmail/iCloud for sender-side reasons (DMARC `5.7.26`, iCloud `4.1.8` and the like): the async bounce set `bounced_at` minutes after the send, the delay behind the step counted its hours from the send and moved on, and those players never got the email at all. A delay that follows email steps now judges the newest email's outcome at the moment it is due to advance: when its bounce reason is a sender-side rejection (one documented list of signatures — DMARC/SPF/DKIM and unauthenticated-email codes and words, blocklists (named as the big lists word them — "listed in zen.spamhaus.org", "listed on the SpamCop Blocking List", "blocked using Barracuda Reputation" or `dnsbl.sorbs.net`, "in a black list at …" — a listing verb (listed, blocked, blacklisted, banned) with a named list, an IP the words own as the sender's — client, source, connecting, your, "from [ip]" — that is listed or blocked, or an IP tied to a named list by a listing phrase or by that list's own lookup URL; an IP merely blocked, or merely near a list name, is not read as the sender's), Microsoft's banned-sender codes, a refused sender address or domain (iCloud's `4.1.8`, the enhanced codes `5.1.7`/`5.1.8`, Postfix's "Sender address rejected", read before any recipient phrase it explains but never in front of a recipient failure the line also names) — classified with recipient-side precedence: a reason carrying a bad-address code, phrase or provider prefix — a bounce that merely mentions SPF/DKIM in an appended footer, Gmail's `4.7.28` rate deferral naming "your SPF domain", Domino's "recipient not listed in public Name & Address Book", a blocked mailbox, the recipient's own rules — is never read as one; the 4.x.x deferral codes count only on a message whose final outcome is the hard bounce carrying them; and spam-content rejections — Gmail's unsolicited-mail block, rspamd, `Rejected by spam filter`, `[HCM2]`, `[HM08]` and UniOne's `err_spam_rejected` prefix (read after the recipient-side precedence, so the same prefix over a bad-address line — a `5.1.1`, "user unknown", "does not exist" — still suppresses; the one exception is that prefix over the generic words "mailbox unavailable" next to the word "policy", which is the provider calling a policy refusal, not a dead mailbox, and is content; a blocklist mention stays sender-side even inside a `5.7.1` line) — sit in their own class with its own behaviour, the owner's ruling: the rejection followed the mail's sending domain (kp1's Gmail "unsolicited" and Microsoft HM08 are domain-driven; the same template lands in the inbox from kp2), so the player is **not** suppressed (the filter judged the mail, not the address) and the email gets the same **one retry** — sent from a sender on **another sender domain** when the pool has one — after which the flow **advances**: a journey is never held for content — not even when the step's pool has no other sender left to retry from, where the step sends nothing, drops the exclusion and moves the journey on, and the delay behind it advances with the content mark. The pass that judges a content rejection carries `content_rejected: true` and the template id in the delay's output so a log-tier check can count them per day. Every class carries its behaviour — suppress, retry, advance — in one table the flow's delay node **and the delivery-event code** read: a bounce that followed the sender or the mail's content (not the mailbox) still marks its message bounced, for the delay to judge, but no longer marks the contact bounced on all of its lists (the list the message was sent for follows the same class, from migration 53 on)), the journey goes back to the email step that sent it and the same template is re-queued from **another sender** of the step's pool, the rejected one excluded — exactly one retry per email step per journey, derived from the journey's own executions, and it works for the **first** email of a flow (day 1) exactly as for any later step, because the delay only names the step to go back to. The bounced list status that any bounce records does not stop that one retry (the bounce said the sender was refused, not the mailbox); an opt-out or a complaint still stops everything. With no pool, no other sender, or after the one retry, the journey is **held** on the node and re-checked hourly, sending nothing: the pass's output says `delay_from: held_sender_reject` with the rejected sender's domain (never the recipient) and the matched reason, so a checker can count held journeys (the alerting lives in the CRM). To make that judgement pass happen at all, the delay now stays on its own node until `sent_at` + its duration is due — the waiting pass writes no journey-history entry, and the delay still resolves at `sent_at` + duration with exactly one logged pass, as before — because scheduling the advance on the next node, as the delay did until now, handed the journey on at the due time without the delay node ever running again. Bad-address bounces (`5.1.1` user unknown, mailbox full, and anything else on the list's non-matches) and delivered emails advance exactly as before. Known limit: a rejection is judged at the delay behind an email step, so a pooled email step with no delay behind it (the last node of a flow, or one followed directly by another email, a filter or a condition) is never retried. Authentication and blocklist signatures also have to say the SENDER was refused: a bounce that only carries a result footer (`DMARC policy=none`, `spf=pass`, "listed in our spam policy page") or a bad-address phrase ("unknown recipient", "no mailbox", "invalid recipient") is a dead address and is suppressed as before. Transactional mail and broadcasts are untouched.

- **Fix**: With a per-destination throttle on, `max_per_window` is now also the integration's hard total per window, as its own help text always said. The engine gave each destination group its group limit (or `max_per_window` when unnamed) and nothing capped the sum, so the throttle of 10 Dec 2026 — 5 per 15 minutes with group limits of gmail 4, microsoft 2, yahoo 1, apple 1, other 1, meant as 480 a day in total — let 9 through a window (about 860 a day). A send now needs room in both its group's window and the integration's total window, with the same sliding window, the same random spread, and its total place given back exactly as its group place is when a send does not happen. Slowdowns still lower a group's limit and never the total. With `per_destination` off nothing changes: `max_per_window` was already the shared limit.

- **Feature**: `POST /api/contactLists.suppress` applies a provider suppression (`bounced`, `complained` or `unsubscribed`) to every list of up to 1000 addresses in one guarded statement, for the sync service and other automated suppressors to use instead of `contactLists.updateStatus`. A bounced write takes only active and pending memberships and a complained one also escalates bounced ones, so an unsubscribe saved between a caller's read and its write is never overwritten (and a later re-enable can no longer restore an opted-out player to active) and a stronger suppression is never weakened; `unsubscribed` is accepted for an opt-out that cannot be tied to one list (the sync's day-late unsubscribes): it takes active, pending and bounced memberships — an opt-out is the player's choice and wins over a bounce — and never touches a complained or already-unsubscribed membership; `deleted_at` is never written, so a suppression never revives an operator's removal the way `updateStatus` does. Addresses are matched case-insensitively across every list (no `list_id` in the request), an address with no matching membership is not an error, and the answer reports how many rows changed and how many distinct addresses were asked for. `contactLists.updateStatus` itself is unchanged: the console keeps using it to re-subscribe someone deliberately. No migration is needed.

- **Fix**: A delivery event matched by recipient address is no longer lost when the provider's clock puts it slightly before the send. The match required the message's `sent_at` (stamped on our clock at the provider handoff) to be at or before the event's time; UniOne's events came 0.07-0.67 s before it on 10 Dec 2026 and went unmatched. The match now allows a send up to two minutes after the event (`deliveryEventClockSkew`). A wrong match would need a second send from the same sender to the same address inside those two minutes, which the per-integration rate limits rule out.

- **Removed**: send-time eligibility (was off); its columns stay unused

- **Feature**: `POST /api/contactLists.suppress` applies a provider suppression (`bounced` or `complained`) to every list of up to 1000 addresses in one guarded statement, for the sync service and other automated suppressors to use instead of `contactLists.updateStatus`. A bounced write takes only active and pending memberships and a complained one also escalates bounced ones, so an unsubscribe saved between a caller's read and its write is never overwritten (and a later re-enable can no longer restore an opted-out player to active) and a stronger suppression is never weakened; `deleted_at` is never written, so a suppression never revives an operator's removal the way `updateStatus` does. Addresses are matched case-insensitively across every list (no `list_id` in the request), an address with no matching membership is not an error, and the answer reports how many rows changed and how many distinct addresses were asked for. `contactLists.updateStatus` itself is unchanged: the console keeps using it to re-subscribe someone deliberately. No migration is needed.

- **Fix**: A flow delay that follows an email step counts from the moment that email was **sent** (handed to the provider), not from the moment it was queued. The email step only queues the mail, and a big enrolment behind a rate-limited integration drains for hours, so a day counted from queue time could run out before day 1 went out — on 10 Dec day 2 nearly reached 3,766 players ahead of their day-1 email. The delay now finds the emails its journey queued and waits on the delay node until the newest has gone out, then counts from its `sent_at`; the resolved step's output says `delay_from` (`sent_at` or `now`) and the send time it used. While the journey's send is still queued — `pending`, `paused`, `processing`, or `failed` with a retry to come — the delay waits as long as the row stays live, with **no time cap**: sending is capped well below what a big enrolment needs, so day-1 rows can sit pending for days and must still be waited for. The re-check backs off the longer the journey has waited on the send (derived from the queue row's `created_at`): every 5 minutes at first, 15 minutes after a quarter hour, 60 minutes (the cap) after an hour — and always sooner when the delay itself is shorter (a queued email cannot be sent before now, so a re-check never waits past the delay's own duration). The re-checks are not counted as passes in the node's stats or journey history. The delay falls back to counting from now (now + the delay's duration) only when the send is known never to happen: the queue row is terminal (`failed` with no retry left), or gone with no message-history row, or a row is stuck in `processing` untouched for over 24 hours (abandoned worker claim; a warning names the entry and workspace, and the output's `fallback_reason` says `send_failed`, `no_send_record` or `stuck_processing`) — so nothing hangs. A delay with no email before it counts from now exactly as before.

- **Fix**: The console shows every date in the workspace's timezone, not the browser's. The dashboard, its timezone picker and the period it counts days in opened on the browser's zone (Europe/Malta for a workspace set to Australia/Brisbane), and the message, webhook and contact-timeline dates were formatted on the browser's clock under a label naming the workspace's zone. They now start on the workspace's timezone setting and fall back to the browser's only for a workspace with none; a zone picked on the dashboard lasts until the page is reloaded and is never stored. The broadcast send-or-schedule form and the blog publish form start on the workspace's timezone too, and name the zone next to the time. The deliverability page keeps its UTC days, which the server counts.

## [51.0] - 2026-12-11

- **Feature**: Every email address is checked before it is stored, by `contacts.import`, `contacts.upsert`, the authenticated `lists.subscribe` and the public `/subscribe` form (and so by the console's CSV import). The rules run in a fixed order and the first that fails decides: **syntax** (one `@`, a valid local part and domain, RFC 5321 lengths, no spaces or control characters); **suppressed** (the address hard-bounced or complained before: `suppressed_bounced`, `suppressed_complained`); a contact that already has a **delivered message** is `valid` and skips the rest; a **typo domain** (`gmial.com`, `hotmial.com`, `gmail.co`, ... a reviewed map of misspellings, which rejects without asking DNS, plus a Damerau-Levenshtein distance-1 match against the popular providers only, which rejects only when DNS says the domain cannot receive mail (a real domain one letter from a popular one, such as `cloud.com` beside `icloud.com`, is a normal address); the corrected address is the `suggestion`); a **disposable domain** (the CC0 `disposable-email-domains` list, embedded in `pkg/disposable_emails`); **DNS** (the domain does not exist, has no MX and no A/AAAA record, or publishes a null MX: `no_mail_domain`; a timeout or SERVFAIL is only `risky` `dns_unavailable`, never a reason to reject). An invalid row is not imported and comes back in a `rejected` array of `{row, email, reason_code, reason, suggestion}` (always present; an import in which every row is rejected is still HTTP 200). A **risky** row (a role address such as `info@`, or a mailbox nobody has confirmed: `mailbox_unknown`) is imported. The check never connects to a recipient's mail server: its only network traffic is a DNS lookup per distinct domain per batch, at most 16 at a time with a 2 s timeout, cached in process (24 h for a working domain, 6 h for a dead one, errors never cached) through the system resolver; `ADDRESS_CHECK_DNS=false` turns the DNS rules off. `email_check: "mark_only"` (for the casino sync and sign-up, and for edits of stored contacts) imports every row instead, marks an invalid address `invalid` and never subscribes it to a list. An address that fails the syntax rule cannot be stored under any mode and is still reported. `contacts.upsert` answers `action: "rejected"` (HTTP 200) with the row, and `lists.subscribe` answers `rejected` next to `contact_lists`, with nothing created. The public `/subscribe` form refuses an invalid address (typo, disposable, a domain that cannot receive mail) with HTTP 400 and one generic message, `Please check your email address.`: no reason code, reason or suggestion (those are the operator's), nothing created, and it ignores `email_check`. An address that bounced or complained before is answered with the HTTP 200 of a success and nothing is created (no contact, no membership, no confirmation email), so the form cannot tell anyone whether an address is suppressed. The transactional send and the other internal contact writes are never checked, and neither are workspace onboarding and the demo seeder. The old disposable check in the subscribe flow looked the whole address up in a list of domains and never matched; the new rule looks up the domain.
- **Feature**: Contacts have `email_check_status` (`valid`, `risky`, `invalid`, `unchecked` for rows from before), `email_check_reason`, `email_check_source` (`import_rules`, `delivery_history`, and the validator's names) and `email_check_at`, returned by `contacts.list` and `contacts.getByEmail`, shown in the contact drawer, and usable in segments. They are written only by the check (a result of a background validator is only replaced by an `invalid` one), never by a contact payload, and a check result alone writes no timeline row and fires no `contact.updated` webhook.
- **Feature**: The workspace remembers every address that hard-bounced or complained in `email_suppressions` (primary key: the lower-cased address, no contact needed). `contactLists.suppress` now also writes it, in the same transaction as the list statuses, for every address including one with no contact: a complaint outranks a bounce, `first_seen` keeps the earliest date, and the optional `source` and `seen_at` of the request are kept. The memory survives the contact's deletion, so the address is rejected at the next import, and the queue worker looks the recipient up (one primary-key read) right before each provider send: a queued email to a suppressed address is not sent and is settled as skipped (`skipped: address suppressed (bounced)` on its message_history row), however it got there. New `POST /api/emailSuppressions.lift` `{email, reason}` (write access to lists and contacts) deletes the suppression and writes who lifted it, why and what it was to `email_suppression_lifts`, a queryable table; a contact with the address also gets a timeline entry, and the contact drawer has a "Lift suppression" button that asks for the reason.
- **Improvement**: The console's CSV import shows "N imported, M rejected" and a "Download failed emails (.csv)" button. The file (columns `row`, `email`, `reason`, `suggestion`, `reason_code`) is built in the browser from the API answer and never stored on the server.
- **Improvement**: The disposable-domain list (`pkg/disposable_emails`, used by the address check and by the Supabase before-user-created hook's "reject disposable emails" option) is now the CC0 [`disposable-email-domains`](https://github.com/disposable-email-domains/disposable-email-domains) blocklist, embedded from `pkg/disposable_emails/domains.txt` (source, licence and fetch date in its header), in place of a much larger scrape of another list that had no refresh. `scripts/refresh-disposable-domains.sh` fetches the list, prints the domains added and removed, refuses a download that is empty, an HTML page, much smaller than the current list or that lists a major mailbox provider, and rewrites the file for a monthly pull request. The match is on the exact domain, case-insensitively.
- **Improvement**: A partial index `idx_email_queue_automation_contact` on `email_queue (source_id, contact_email) WHERE source_type = 'automation'` serves the flow delay's "is my email still queued" lookup, which read every queued row of the automation to find one contact's (about 8 ms and 1,800 buffers on a 60,000-row automation, 0.04 ms and 4 after). Migration 51 (also in the new-workspace schema) adds the index, the two tables and the four contact columns without rewriting `contacts`. The migration registry now refuses a version registered twice, and a test pins that migration files are numbered without gaps or repeats.

## [50.0] - 2026-12-10

- **Fix**: Automation scheduling is fair across automations. The scheduler took the oldest due contacts of all automations together, so one automation with a large backlog starved every other: on 10 Dec 2026 new signups waited hours at the welcome flow's trigger behind about 70,000 due contacts of the cold and cross-sell flows, at about 50 contacts per batch. Each batch now takes every live automation's oldest due contact before anyone's second (a per-automation top-N, still oldest first within an automation, rows still locked with SKIP LOCKED). A new workspace index `idx_contact_automations_auto_sched ON contact_automations(automation_id, scheduled_at, id) WHERE status = 'active'` (fresh installs and a v50 migration for existing databases) keeps the selection to an index range read: about 12 ms on the live data against about 4.9 s for ranking every due row.

## [49.0] - 2026-12-10

- **Feature**: Every message statistic now puts a message in a period by when it was **sent** (`sent_at`), not by when its row was recorded (`created_at`): the dashboard's email metrics chart and its totals, the live flows table, and the flow stats drawer (totals, per-step and per-link counts) all range on `sent_at` for the period selected, and a message never sent is outside every period (counts that are not period-filtered are unchanged). The Logs page keeps paging on `created_at`, which since 48.6 is stamped at the send. The analytics `message_history` schema keeps both time dimensions and its "Recent Messages" measure now counts messages sent in the last 30 days. A new workspace index `idx_message_history_sent_at_id ON message_history(sent_at DESC, id DESC)` (fresh installs and a v49 migration for existing databases) serves the range conditions the same way the `created_at` index served them before.

## [48.7] - 2026-12-10

- **Feature**: The Logs page's message history has a **Sender** column (the message's From address, shown by default) and an **Integration** column (the name of the integration that owns that sender now, hidden by default), both in the column picker. Message ID and Metadata are now hidden by default. Column choices are stored under a new key, so the new defaults apply once for everyone.

## [48.6] - 2026-12-09

- **Fix**: A queued email's message history now records as its `created_at` and `sent_at` the moment it is handed to the provider (its first attempt), not the moment it was queued, so the Logs page and the flow stats show a send when it happens instead of hours in the past with a long queue.

## [48.5] - 2026-12-09

- **Feature**: A SendGrid email integration can send through a SendGrid-compatible API of its own: its settings take an `api_domain` (`sg.example.com`), and its mail then goes to `https://` plus that domain with the same SendGrid path (`/v3/mail/send`) and the same `Authorization: Bearer` key. Webhooks are never registered, read or removed on such a domain (its owner reports events another way): registering answers "not registered" without calling it. When the API refuses a call, the error now carries its answer (up to 300 bytes on one line) after the status code, so a refused send says why, for example an unauthorised from address. An integration without a domain sends to `api.sendgrid.com` exactly as before. Only the domain is set: the scheme is always https, and a domain pasted as `https://sg.example.com/` — with scheme, upper case or trailing slashes — is normalized to `sg.example.com` when saved. A domain that is not a hostname (a single label without a dot, an `http://` scheme, a path, a query, user info, a space) is refused with a 400 naming the value; a port may follow (`sg.example.com:8443`). The domain lives in the integration's settings document, so no migration is needed, and the console's integration form shows it as an optional field beside the API key. Integrations saved before the field existed load and send unchanged.

## [48.4] - 2026-12-09

- **Feature**: `deliverability.suppressedList` takes `group=email` and then answers one entry per address (`addresses`, each with its `status`, which is `mixed` when its lists differ, its `list_count`, the most recent `reason` and `date`, and its `lists`), paged by address so an address on many lists is never split across two pages. A bounced list carries `restore_status`, the status re-enabling it would restore (`active`, or `pending` for a double opt-in never confirmed), and none when its history does not show it was subscribed before the bounce. A cursor that does not belong to the kind of page asked for, or is not a cursor at all, is now a 400 instead of a 500 or a silently wrong page. Without `group` the endpoint answers as before.

- **Change**: `deliverability.reenable` takes `email` and `list_ids` (the single `list_id` is still accepted; an empty list of ids is refused, it never means every list) and judges each list on its own with the trunk's rule: a list comes back to the status its history records, or is refused with a `reason`. The answer is 200 with `success` and one result per list (`list_id`, `outcome` of `reenabled`, `refused`, `not_found` or `failed`, the `status` it came back to or has, the `reason` when refused), where a single refused list used to answer 409 or 404. A server error on a list answers 500 with the results of the lists that did go through. Each list that was re-enabled is its own audit log row, the first in the request's row, and records the status the list actually came back to.

- **Improvement**: Console and unsubscribe page polish. Deliverability shows the suppressed contacts as one row per address with an expandable row per list, asks which bounced lists to re-enable and says which come back as pending, shows the daily outcomes in six columns with each count beside its rate (amber and red by the workspace's thresholds, now also written Elevated or High), and shows a failed load as an error with Retry instead of an empty table. The automations page and the flow stats drawer get a Retry, a table that keeps its rows while it reloads and a two-row tile layout in the drawer. Every filtered list ends in Clear filters, category and tags read the same everywhere, a tags field states its limits (lowercase, 20 tags of 32 characters, a category of 64), the throttle form lists the maximum, its window and the per-destination limits together, and clearing a slowdown asks first. The unsubscribe page offers a retry after a failed unsubscribe, says that "unsubscribe from all" ends marketing emails only, and shows large full-width buttons. Counts, rates and dates are formatted the same way across these screens.

## [48.3] - 2026-12-09

- **Feature**: `GET /api/messages.automationsSummary` returns the message totals of every live automation of a workspace in one request, the same numbers `messages.automationStats` gives one flow (sent, delivered, bounced, complained, failed, opened, clicked, unsubscribed and the tracked bases of the open and click rates), counted by a single query grouped by automation instead of one per flow. The optional `from` and `to` bound the messages counted by `created_at`, the column the dashboard's email metrics chart filters on and the one `idx_message_history_created_at_id` covers (`from` inclusive, `to` exclusive); a live automation with no message in that range is listed with zero totals. It needs read access to message history and to automations, like the console that shows it, and answers only for the workspace in the request. No migration is needed.
- **Change**: `from` and `to` on `messages.automationStats` and `messages.automationLinkStats` now bound `created_at` with `to` exclusive (they bounded `sent_at`, `to` inclusive), so a flow's stats drawer counts the rows the dashboard's Live flows table counted. The console passed no range to these endpoints before, so nothing it showed changes.
- **Feature**: The console dashboard gains a "Live flows" table below the email metrics chart: one row per live automation with its enrolled and active counts and, for the selected period, sent, opens %, clicks %, bounced, complaints, unsub. % and failed, with a total row. The flow name opens the flow's stats drawer for the same period. The section is not shown to a member who cannot read both automations and message history.

## [48.2] - 2026-12-09

- **Feature**: The senders of an email integration can carry two optional notes, `route` ("Leaves through", for example `Postal, mail-dispatch.org`) and `purpose` ("Used for", for example `Kanga's official domain`), free text of at most 200 characters, trimmed and left out of the stored sender when empty. They are sent with the integration's provider on `workspaces.createIntegration` and `workspaces.updateIntegration` like the rest of the sender (an update replaces the whole senders list, so a sender sent without them has them cleared), and nothing reads them to send. They live inside the integration's JSON document, so no migration is needed, and senders saved before the fields existed load and save unchanged. An over-long note is refused with a 400.

- **Feature**: The console's integrations page shows the senders of an email integration as a table with the columns Sender, Leaves through and Used for. Senders that share both texts are one row, listed as wrapping chips, in the order they first appear; the senders with neither text come last, under an em dash. The sender form gains the two inputs, and the add, edit, delete and default actions stay in the integration's edit drawer.

## [48.1] - 2026-12-09

- **Feature**: A workspace gets sending rules: one settings document, under `sending_rules` in the workspace settings, for what its owners can tune about sending. It holds the amber and red thresholds of the Deliverability page for the complaint rate and the hard bounce rate (`deliverability_thresholds`, `0 < amber < red <= 100`), the daily bounce rate alert (`bounce_alert`: `enabled`, `rate_pct`, `min_sent`), the rule that treats a contact as bounced after repeated soft bounces (`soft_bounce_rule`: `enabled`, `count`, `window_days`), the sign-up alert (`signup_alert`), the automatic slowdown of a destination group that starts refusing mail (`auto_slowdown`: `enabled`, `trigger_421_pct`, `factor`, `duration_minutes`), and the pace a new email integration starts with (`default_integration_throttle`: `rate_limit_per_minute` and the same `throttle` block an integration stores). A workspace that never saved them runs on the defaults, and so does any field a saved document leaves out. `GET /api/workspaces.getSendingRules?workspace_id=` answers the rules in force and the defaults to any member who can read the workspace, API keys included, which is how the CRM sync reads the rules it acts on; `POST /api/workspaces.updateSendingRules` replaces them and `POST /api/workspaces.applyDefaultThrottle` writes the default throttle to every email integration, both for owners only and both recorded in the audit log. Every number is validated, whether or not its rule is switched on (the default throttle's maximum and window too), and the automatic slowdown stays within what the slowdown API accepts. Group limits an owner cleared stay cleared: `default_integration_throttle.throttle.group_limits` is always stored, as an empty object when there are none, since a document without the key reads as the default limits. Applying the default throttle patches only the `rate_limit_per_minute` and `throttle` keys of the email integrations that differ, under the lock of the workspace row, the way a destination slowdown is written: it never rewrites the name, the settings, another integration or a credential from an earlier read, so a change committed while it waits is kept, and a credential that cannot be decrypted does not stop it.

- **Feature**: A new email integration takes the rate limit per minute and the throttle block of the workspace's sending rules when its `workspaces.createIntegration` request names neither (a rate limit of zero or none, and no `throttle`). A request that names a rate limit keeps what it named and nothing is filled in around it: a rate limit with no `throttle` block still means no throttle, as it always did, and a `throttle` with no rate limit is still refused. The console fills the new integration's form with the rules' pace, so what it saves is what it showed.

- **Feature**: The console's Settings gain a Sending rules page, after Integrations: the thresholds, the bounce and sign-up alerts, the soft bounce rule, the automatic slowdown and the default throttle of new integrations, each with a line saying which component reads it, a Save button, a link to reset every field to the defaults, and an action to apply the default throttle to all email integrations, behind a confirmation that counts them. Members who are not owners see the rules read-only. The Deliverability page now colours a day's complaint rate and hard bounce rate amber and red by the workspace's thresholds.

## [48.0] - 2026-12-09

- **Feature**: One email can spread its recipients across several senders. A broadcast variation (`sender_pool` next to its `sender_id`, in `test_settings.variations` of `broadcasts.create` and `broadcasts.update`) and an automation email step (`sender_pool` in the step's config, next to `sender_id`) take a pool of 2 to 50 distinct senders, each with a `weight` of 1 to 100 percent, the weights of one pool adding up to exactly 100, and a `mode`. Every recipient's email then goes out through the sender the pool picks for them, and through the integration that owns that sender, with that integration's rate limit and per-destination throttle, its retry and its delivery events, exactly as if the email had that sender as its `sender_id`; the message history records the From that was used. A pool replaces `sender_id`: one sent beside a pool is dropped when the variation or step is saved, and one already stored behind a pool is not used. An email without a pool sends as before. The modes: `sequential` takes turns in proportion to the weights, so that after any number of sends each sender has had its exact share to within one send (40/60 gives 400 and 600 of a thousand, 33/33/34 gives 330, 330 and 340); `random` picks at random in proportion to the weights; `sticky` gives a recipient the same sender every time, from a hash of the workspace and the contact's address (lower-cased) laid over the pool's senders in order, so the same player gets the same sender on every email that uses the same senders, and changing the weights moves only the players between the old and the new boundary.

  The position of a `sequential` pool is kept in the database, one row per broadcast variation or automation step in the new `sender_pool_cursors` table of each workspace (migration v48), so the turns carry on after a restart and workers that send at once never take the same turn. A broadcast takes a turn only for an email it queues, and stores the turns of a batch in the same transaction as the batch's emails, and only while no one else has moved the pool in the meantime: a batch that fails, or finds the pool moved, writes nothing and is built again, so it never skips a turn or takes one twice. If the position cannot be read the broadcast tries again and then pauses, with the reason "Sender pool position unavailable". A test send of `broadcasts.sendToIndividual` takes its turns from a sequence of its own and never moves the broadcast's. An automation step takes one turn for each contact's journey: an email that could not be queued and is tried again keeps the sender the first try picked, so retries take no turn. `random` and `sticky` keep no state.

  A pool is checked when it is saved: a malformed one, a sender no email integration of the workspace owns, or one that only an integration too transactional for marketing owns, is refused with a 400 that says which variation or step and which sender. It is checked again at send: a sender that has been deleted since is skipped, with a warning logged once, and the weights of the others carry on in proportion (a `sticky` pool moves only the players of the sender that is gone); when none is left, the email goes out with its template's sender. An automation step that names an integration resolves the pool's senders on that integration alone, as it does a single sender; a step that names none lets each sender go out through the integration that owns it. `broadcasts.sendToIndividual` picks the sender from the pool for the recipient it is given, and the `sender` filter of `broadcasts.list` matches the senders of a variation's pool.

- **Feature**: The console's broadcast variation drawer and automation email step offer a "Sender pool" next to "One sender": add senders from the grouped picker, give each a weight in percent with a live total that must be 100, pick the mode, or split the volume evenly; the pool shows compactly where the sender shows today.

## [47.0] - 2026-12-09

- **Fix**: A hard bounce no longer overwrites a contact's opt-out. It turned every list row that was not already complained or bounced into `bounced`, including an `unsubscribed` row, and re-enabling the bounce on the Deliverability page then made the contact `active` again; the same happened to a `pending` row (a double opt-in the contact never confirmed). A hard bounce now turns only an `active` or a `pending` row into `bounced` (a dead address must stop being mailed) and never an `unsubscribed` one. A complaint turns an `active`, `pending` or `bounced` row into `complained` and leaves an `unsubscribed` row as it is. This holds for the built-in provider webhooks, `messages.ingestDeliveryEvents` and the status triggers alike; the migration reinstalls them on every workspace (and the pre-42 trigger function on workspaces that still have it).

- **Fix**: `deliverability.reenable` moves a bounced row back to the status it had before the bounce, read from the contact's timeline: the newest entry about that membership has to be the bounce, and its previous status `active` goes back to `active`, `pending` to `pending` (the contact still has to confirm). A bounced row whose newest entry is anything else, or whose previous status is anything else or cannot be established (no timeline entry, or one without a previous status), is refused with a 409 that says why, and the console shows that message; a contact who went back to pending is told so. Rows that an earlier version overwrote from `unsubscribed` stay bounced for good; they cannot be re-enabled by hand. The answer now names the status the row went back to, and the audit record shows it.

- **Fix**: The double opt-in email of a list, and any other email sent with the sender its template names, now goes out through the integration that owns that sender. When the sender lives on another integration of the workspace than the marketing one, the email used to go out from the marketing integration's default address instead, through its connection. A sender that only an integration unable to serve marketing owns is not routed to: the email goes out from the default sender and the log says so.

- **Improvement**: A queued email whose sender moved to another integration while it waited, as when an integration is split into one per sending domain, is sent through the integration that now owns the sender instead of being failed for good. This applies when exactly one other integration that can serve marketing has the email's From address (the sender it was queued with, as one sender that has both its id and the address, first; then the address alone, since an integration split off through the console gives its senders new ids, and the email takes the new id); the email keeps its From, its attempts are not used up, an email whose integration was deleted after the split is handed over the same way instead of failing, and one log line an hour per sender and integration says emails were moved. A claim on a queued email now names the integration it was fetched for, so a second instance that waited for its turn cannot claim an email the first has moved. An email whose From no usable integration owns, or that several own, is refused as before, and a log warning once an hour for each sender names the integration to check (and, for a broadcast, to retry it). Retrying a broadcast finds the owner the same way, and moves the retried emails' provider kind and rate limit to it.

- **Improvement**: Saving a marketing or blog template that uses `notification_center_url`, `tracking_preferences_url`, `tracking_optout_url` or `confirm_subscription_url` now answers with a `warnings` list (`all_lists_credential_link`), and the template editor shows a warning while it is edited. Those links carry the contact's email HMAC, which opens their whole preferences page and unsubscribes every list; the unsubscribe link of a list (`unsubscribe_url`) carries a token for that list alone. Saving is never refused.

## [46.1] - 2026-12-09

- **Feature**: An automation email step can be marked high priority, with `"priority": "high"` in the step's config (absent or `"normal"` is the step as it was; any other value is refused when the automation is saved, and no migration is needed). Its emails are queued with priority 3 instead of 5. The worker already takes the lowest priority number first within an integration, oldest first within a priority, so a welcome or verification email from such a step goes ahead of every broadcast and automation email waiting in the queue, instead of behind a campaign's backlog. It works with the destination throttle as any row does: a high priority email whose destination group has no place left stays queued, uncounted as an attempt, and does not hold back the other groups; it is the first of its group when the window opens. Broadcasts are unchanged, and a steady stream of high priority emails goes ahead of the rest for as long as it lasts.

- **Feature**: The automation email step form gains a "High priority" switch, and a step that has it shows a "High priority" tag on the canvas.

## [46.0] - 2026-12-09

- **Feature**: Broadcasts and lists gain a category (one optional grouping, up to 64 characters) and tags (up to 20 lowercase labels of up to 32 characters each, trimmed and deduplicated); templates and transactional notifications gain tags. They are set through each entity's create and update endpoints — an update that names neither keeps the stored values, and a template save that omits tags keeps them on the new version. `broadcasts.list` gains the filters `category` (exact; `__none__` selects broadcasts without one), `tags` (match any) and `sender` (the sender a variation effectively sends from: its override, else its template's), its search now also matches the subjects of the templates the variations send, and it answers `categories` and `tags` aggregates alongside the rows. `transactional.list` gains a `tags` filter (match any). Tag filters ignore case and surrounding spaces. A category or tag list outside those limits is refused with a 400 on every create and update endpoint. The categories and tags are the operators' own filing: the notification center's preferences response, which lists the public lists to the contact, never carries them.

- **Feature**: The console's broadcasts, templates, lists and transactional notifications pages each get a filter bar: search (by name and, for broadcasts and templates, subject — on broadcasts the subject of the templates their variations send), a category filter on broadcasts and lists, a tags filter on all four, plus status and sender on broadcasts and public/private on lists. On broadcasts and transactional notifications the filtering happens server side; on templates and lists, which load everything, client side. Every filter lives in the URL, so a filtered view can be shared as a link. Each item's create/edit drawer offers the category (with the workspace's existing categories as suggestions) and the tags, and the list pages show them compactly next to the name.

## [45.1] - 2026-12-09

- **Feature**: An email integration can limit how fast it sends to each receiving provider, the way a mail server's throttling does. A new throttle block on the integration (`throttle`: `enabled`, `per_destination`, `max_per_window`, `window_seconds` of 60, 300, 900 or 3600, `spread_randomly`) caps the integration at `max_per_window` emails in any window, in total or, with `per_destination`, for each of Gmail (`gmail.com`, `googlemail.com`), Microsoft (`outlook.*`, `hotmail.*`, `live.*`, `msn.com`), Yahoo (`yahoo.*`, `ymail.com`, `rocketmail.com`), Apple (`icloud.com`, `me.com`, `mac.com`) and every other domain separately, so that a full Gmail window does not hold back Outlook mail. With `per_destination`, an optional `group_limits` object (`gmail`, `microsoft`, `yahoo`, `apple`, `other`, each at least 1) gives a group a limit of its own in place of `max_per_window`, and a group it leaves out takes `max_per_window`; without `per_destination` it is kept and not read. It applies to broadcasts and automations on top of the integration's rate limit per minute, and the stricter of the two wins. An email over the limit stays queued and goes when the window allows: it is never dropped or failed, and does not count as a send attempt. With `spread_randomly`, the window's emails are spaced apart with random jitter instead of going out at once. An integration without the block sends exactly as before.

- **Feature**: `integrations.setDestinationSlowdown` and `integrations.clearDestinationSlowdown` slow one destination group of an email integration down for a while, and end it, for a caller that sees the group's servers refusing mail. A slowdown has a `factor` from 0.05 to 1 and an `until` at most 24 hours ahead, and lowers the group's limit (its entry in `group_limits` when it has one) to `ceil(limit * factor)` (at least 1) until then; later calls replace the group's slowdown, and ended ones are removed. They work for an API key with write access to broadcasts, change only the integration's slowdowns, are recorded in the audit log, and answer the slowdowns in force (`{"success": true, "slowdowns": [...]}`). When the throttle is not per destination, a slowed group is limited on its own on top of the shared limit; when the integration has no throttle enabled, a slowdown scales its rate limit per minute. Updating the integration keeps its slowdowns.

- **Feature**: The console's email integration form gains a "Throttle settings" section (enable, per destination, maximum emails per window, an optional limit of its own for each destination group, window size, spread randomly), and the integration lists its active slowdowns (group, share of the limit, end time, reason) with a Clear button.

## [45.0] - 2026-12-08

- **Feature**: Automations gain a category (one optional grouping, up to 64 characters) and tags (up to 20 lowercase labels of up to 32 characters each, trimmed and deduplicated), set through `automations.create` and `automations.update`. An update that names neither keeps the stored values. `automations.list` gains the filters `q` (name contains, case-insensitive), `category` (exact; `__none__` selects automations without one) and `tags` (match any), a `sort` parameter (`name`, `updated_at`, `status`, `created_at`, each with an optional `:asc`/`:desc` suffix), and answers `categories` — every distinct category of the workspace's automations with its count — alongside the rows.

- **Feature**: The console's automations page shows a compact table by default (with the flow diagram a row-expand away), keeps the card view behind a toggle that the browser remembers, and adds a toolbar: search (debounced), status, category (with counts) and tags filters, sorting, and grouping by category in collapsible sections. Filters, sort and pagination live in the URL, so a filtered view can be shared as a link, and the page shows 50 automations per page by default (25, 50 or 100). The automation editor's settings offer the category, with the workspace's existing categories as suggestions, and the tags.

## [44.0] - 2026-12-07

- **Feature**: Contacts gain ten more custom fields of each typed kind: `custom_string_6` to `custom_string_15`, `custom_number_6` to `custom_number_15` and `custom_datetime_6` to `custom_datetime_15` (custom JSON fields stay at five). The new fields behave exactly like the existing ones everywhere: they are read and written through the API (`contacts.upsert`, `contacts.import`, `contacts.list` and `contacts.get`), CSV import and export, the contact drawer and the contacts table's column picker, segments and the automation trigger conditions, the per-recipient data feed, workspace custom field labels, contact timeline change tracking and `contact.*` webhook payloads.

## [43.0] - 2026-11-07

- **Feature**: Contacts can now agree to or refuse open tracking and click tracking, each on its own. Their choice is stored on the contact (`tracking_opens_consent`, `tracking_clicks_consent`, with the date and source of the change), set through the API, the console, CSV import and the notification center, exported, filterable in the contact list and in segments, usable as an automation trigger field, and sent in contact webhooks. A contact who refused gets no open pixel or no tracked links, and a later refusal also stops recording opens and clicks of emails already sent.

- **Feature**: Workspace settings now turn open tracking and click tracking on separately, and choose what happens for contacts whose choice is not recorded: track them (the default, as before) or not. Some regulators, such as the Italian Garante and the French CNIL, expect tracking to require consent; **if that applies to you, set "Contacts without recorded consent" to "Do not track"**.

- **Feature**: The notification center says on one line whether email performance tracking is on for the contact, with a dialog where they make that choice. Templates can link to that dialog with `{{ tracking_preferences_url }}`, or offer a one-click refusal with `{{ tracking_optout_url }}`, which asks the contact to confirm before recording anything.

- **Feature**: A broadcast can be sent without open and click tracking, keeping its UTM parameters. Transactional notifications get the same option (`tracking_mode: no_tracking`), next to `disabled`, which also leaves out UTM parameters.

- **Improvement**: Open and click rates, in broadcast statistics, A/B test results, the analytics dashboard and per-link click rates, are now counted over the emails that were tracked, and their tooltip says how many when some were not. The automatic A/B winner is chosen the same way; when no variation has a tracked email for its metric, you pick the winner, and the console now offers that choice on every completed test, including those set to choose their winner automatically. Emails sent before the upgrade count as tracked, so their rates do not change.

  Contact webhook payloads gain the four tracking consent fields; make sure a receiver that validates payloads accepts them.

- **Improvement**: From this version on, automations carry contacts through more than ten steps in a row without a delay, and a journey interrupted between two steps, by a restart for instance, picks up again at the next step.

- **Improvement**: When an email provider answers that emails arrive too fast, the email integration now slows down, then climbs back to its rate limit once emails go through. The refused email is sent again at the slower pace and keeps its attempts, and its broadcast keeps sending. A quota named in the refusal, or refusals that continue for 30 seconds at a tenth of the rate limit, pause the integration's broadcasts.

- **Improvement**: A broadcast that also goes to the list's unsubscribed contacts ("Exclude unsubscribed recipients" switched off), for a security, outage or legal notice, no longer carries the List-Unsubscribe header, so mail clients show no Unsubscribe button on it. Draft and scheduled broadcasts are sent this way too; emails already queued before the upgrade, for a broadcast that is paused or still sending, keep the header. The unsubscribe link in your template is unchanged.

  **Before you upgrade, check that this switch is on for your regular campaigns**, including those created through the API without `exclude_unsubscribed` before 42.0, which were saved with it off.

- **Fix**: Links whose URL holds a `%` that starts no escape, such as `https://shop.com/50%off`, now get the UTM parameters and the web analytics identity token like any other link, and their clicks count in the per-link click statistics and segment link filters. These links already redirected and counted in the email's click total.

- **Fix**: In emails sent from this version on, a link written with a space after its URL no longer gets its UTM parameters after the space, which sent the recipient to a different page, often a missing one. Links with a leading space or a line break inside now get their UTM parameters and identity token, and clicks on such links count per link, in emails already sent too. A `mailto:` or `tel:` link written with a leading space is no longer wrapped in a tracking redirect.

- **Security**: The build tooling of the console, the notification center and the web analytics SDK now uses `minimatch` 11, which fixes a denial of service through crafted glob patterns ([GHSA-g3hv-75wg-m249](https://github.com/advisories/GHSA-g3hv-75wg-m249)). Neither runs in the shipped app. The console also moves to Lingui 6, whose translation tooling no longer uses a `glob` version that keeps reading the disk after its time limit ([GHSA-3g3m-2fjr-6pw4](https://github.com/advisories/GHSA-3g3m-2fjr-6pw4)); building the console now needs Node.js 22.19 or later.

## [42.2] - 2026-11-05

- **Improvement**: Tracked links now ask the visitor to confirm before opening another site whenever Notifuse cannot verify that the email itself contained the link. Links in emails sent from now on carry that proof and redirect directly as before. Links in emails sent before the upgrade that lead to another site, legacy `/visit` links and links clicked from a template preview show a confirmation page naming the destination. Unsubscribe and notification center links keep working directly.

  **Upgrade while no broadcast is paused or still sending if you can:** emails queued before the upgrade go out with unsigned links, so their links to other sites show the confirmation page.

- **Improvement**: A workspace whose creation stopped partway can now be created again under the same ID, and a leftover database that already holds tables is refused with a message naming it. A workspace deleted while in use no longer gets its database back. Updates at startup no longer stop on a workspace whose database has no tables, which is now set up shortly after startup. An update that cannot start because a workspace's database is missing says how to fix it, and instances starting together now apply updates one at a time.

- **Fix**: Without a licence covering granular permissions, an owner can now put a member or an API key back on full access from the permission editor; only a narrower set needs the licence, as for invitations and new API keys. The permission editor, the invitation form and the API key form now grey out only the choices that would narrow access and keep "Grant all" available.

- **Improvement**: The members list now shows Full Access for every member and API key with full access, including one that can also read audit logs, and No Access for one whose permissions were all revoked. The count shown for other members only includes permissions that grant access.

- **Security**: Requests naming a workspace that does not exist no longer open database connections or close other workspaces' idle ones.

## [42.1] - 2026-10-28

- **Security**: Single sign-on now uses `go-jose` 4.1.6, which fixes a denial of service where a crafted RSA key in the signing keys published by the identity provider could use excessive CPU ([GHSA-mgcc-cww5-fp2q](https://github.com/advisories/GHSA-mgcc-cww5-fp2q)).

- **Fix**: `gomjml` now comes from the Notifuse fork, which carries [gomjml PR#59](https://github.com/preslavrachev/gomjml/pull/59) until it is released upstream: a font declared in an email template with `mj-font` under the name of a font Notifuse otherwise loads from Google Fonts (Lato, Open Sans, Roboto, Ubuntu or Montserrat) now replaces Google's stylesheet instead of being loaded alongside it, so emails use your own font files.

- **Improvement**: The SMTP settings of the setup wizard and system settings now require a password when a username is entered, and a username when a password is entered, before testing or saving the connection. Leave both empty for a server that needs no login.

## [42.0] - 2026-10-23

- **Security**: Webhook subscriptions and automation webhook nodes now refuse private, loopback, link-local and reserved addresses, when the URL is saved and when it is called.

  **If your webhooks reach a service on your own network — n8n or another container on the same Docker network, an internal API — set `WEBHOOK_DELIVERY_ALLOW_PRIVATE_HOSTS=true` before you upgrade.** Until it is set, those webhooks stop delivering, and a contact that reaches such a webhook node fails that journey after its retries.

- **Security**: Email provider webhooks now only act on emails Notifuse sent to the address each event names. Other events are ignored and no longer listed in the Email Provider Webhooks logs, and soft bounces already recorded count towards the bounce threshold on the same terms. **If a relay of yours posts events for an SMTP integration to `/webhooks/email`, set each event's `message_id` to the email's `X-Message-ID` header and its `recipient` to the address the email was sent to.**

- **Security**: The email editor now displays template content without running its scripts, email and blog theme previews run in a sandbox, and a contact's page views only open pages of the workspace website or of a domain listed in web analytics settings.

- **Security**: Email provider event webhooks (`/webhooks/email`) and the Supabase hooks now refuse bodies over 10 MiB and 1 MiB, far above what providers send, or that take more than 30 seconds to arrive, and the server now closes connections that take more than 20 seconds to send their headers or stay idle for 70 minutes. Each event of a SendGrid, SparkPost or Mailjet batch now keeps only its own payload in the webhook event log.

- **Security**: Workspace databases are now only created for existing workspaces, under a name that is always checked and quoted.

- **Security**: `SECRET_KEY` can now list several keys separated by commas, to replace it: the first key encrypts and signs, and when Notifuse starts it re-encrypts with that key the stored data the other keys open. Notifuse no longer starts when that first key is the `SECRET_KEY` value `compose.yaml` used to provide by default, the `env.example` placeholder or shorter than 32 bytes, or when `SECRET_KEY` cannot open the stored data (none of the stored workspaces or, before the first workspace, none of the encrypted system settings; or a stored setting that single sign-on or the SMTP bridge needs), and `compose.yaml` now requires `SECRET_KEY`. Tokens are also checked against the kind of account they were issued for, the system settings answer only a session that is still signed in, and an invitation link only opens the workspace and address it was sent for, until it expires. The address of an API key can no longer be invited, and API responses no longer include a workspace's encrypted secret key.

  **If your `SECRET_KEY` is one of those values or shorter than 32 bytes, including when a tool such as Coolify copied the `compose.yaml` default into your settings: in the same step as the upgrade, generate a key with `openssl rand -base64 32` and set `SECRET_KEY=<new key>,<current key>`, writing twice any comma your current key contains.** An earlier version would read the list as a single key. Stop every instance, then start them all on 42.0 with it; once they all run, set the new key alone, without quotes or spaces around it. If you never set `SECRET_KEY`, your current key is the former default, which the installation guide gives. Setting the new key without your current key after it would leave your stored data unreadable. Everyone then signs in again, API keys must be deleted and created again, pending invitations must be sent again, and scripts that call `user.rootSignin` or `demo.reset` sign with the new key.

  **If your `SECRET_KEY` contains a comma, write each of its commas twice in the same step as the upgrade**: Notifuse now reads a single comma as a separator between keys.

- **Fix**: Audit log entries for workspace actions now carry the actor's name, and actions taken with an API key are recorded with the `api_key` actor type. Entries recorded before the upgrade are unchanged.

- **Improvement**: In the email editor, a raw HTML block now shows the fonts imported in the template, and all of its content when its column changes width.

- **Improvement**: An invitation link that was already accepted, cancelled or has expired now says the invitation is no longer valid, instead of failing with an error or signing out the person who opened it.

- **Improvement**: Web analytics goals tracked with numbers or booleans in `properties`, or a numeric string `value` such as `'49.90'`, are now recorded along with the rest of the visit. `trackGoal` converts these before sending, and skips, with a console warning, a goal it can't convert or that exceeds a limit.

- **Security**: On a UTF-8 database, web analytics no longer drops the visits it receives alongside a visit holding text, a goal value or a session id the database can't store. Such a visit is now kept, less any page view or goal that can't be stored, with its other details in a form the database accepts.

- **Fix**: On PostgreSQL servers that report errors in a language other than English, web analytics now creates a missing monthly partition, as it already did on English ones, instead of dropping the visits dated in that month along with the other visits written with them.

- **Improvement**: The blog API (categories, posts and themes) is now in the API reference. `blogPosts.list` pages with `page` and `limit` (not `offset`), and a missing blog permission answers 403.

- **Fix**: An email's `List-Unsubscribe` link opened in a browser now leads to the notification center, which asks the contact to confirm (#450). One-click unsubscribe also accepts `multipart/form-data`.

- **Improvement**: A Custom Endpoint URL saved with a trailing slash no longer adds `//` to tracking, unsubscribe and notification center links.

- **Improvement**: Links whose URL contains an apostrophe or a double quote, such as `…/blog/what's-new` or a link personalised with a name like O'Brien, now take recipients where they point, with or without click tracking, as do links that encode a character, such as the `&#038;` WordPress writes for `&`. A code-mode link whose URL holds `&quot;` or `&#X27;` no longer fails to compile.

- **Fix**: Unsubscribing from an automation email now works for contacts who aren't on the automation's list, and for emails sent before the contact or its list was deleted.

- **Fix**: Unsubscribes reported by Mailjet are now recorded as unsubscribes instead of spam complaints: the email counts as unsubscribed rather than complained, and `email.unsubscribed` is sent instead of `email.complained`. When the email was sent for a list, the contact is also unsubscribed from that list by the rules of its unsubscribe link (for an automation email queued before this version, the automation's current list). The webhook event log, the contact timeline and the integration's webhook status show these events as unsubscribes, with no need to register the webhooks again; unsubscribes reported before the upgrade stay complaints.

- **Improvement**: A list can no longer be deleted while a live automation uses it for its emails, adds contacts to it or is triggered by it. `lists.delete` then answers `409` naming those automations (a member or API key that can't see automations is only told how many): pause them first. An automation that uses a deleted or missing list in one of these ways can't be activated, and a live one can't be saved while it still does. If saving a live automation fails and its previous version can't be put back live, the automation is now paused when it can be, and the error says what state it was left in.

- **Fix**: Spam complaints on automation emails, and hard bounces from contacts who were never on the automation's list, are now recorded on that list, so the list's broadcasts and the marketing and blog emails of its automations no longer reach that address. This covers automation emails queued from this version on, which carry their list in the message log and in `email.*` webhook events. A `list.complained` or `list.bounced` event is recorded too, unless the contact was removed from the list. Contacts who were never on it now appear there as `complained` or `bounced`, and match its "in list" segment conditions that don't filter on status.

- **Improvement**: Spam complaints and hard bounces are less likely to be lost, or to make part of an import fail, when they arrive while the same contacts are being imported or subscribed. The conditions of automations triggered by `email.complained` or `email.bounced` now see the list status the complaint or bounce set.

- **Improvement**: A contact removed from a list now stays removed when they unsubscribe, and changes to their status no longer trigger `list.*` events. A hard bounce now also marks the lists a contact was removed from, so they can't be added back to them, as when the bounce came before the removal. Subscribing a removed contact again after an unsubscribe, from the subscribe form, the notification center or `lists.subscribe`, now asks for double opt-in, as for a contact on the list, and the subscribe form no longer sends a confirmation email to a removed contact who bounced or complained.

- **Fix**: Broadcasts created through the API without `exclude_unsubscribed` now leave out unsubscribed contacts, as in the console. Bounced and complained contacts are always left out, and unsubscribing keeps an existing bounce or complaint. Broadcasts created before the upgrade keep their saved setting.

- **Security**: Contacts can no longer join a private list from the notification center: they can only leave the private lists they are on. The page no longer shows private lists they left or were removed from, nor a public list they were removed from as one they are on. Integrations that used `/subscribe` with an `email_hmac` to add contacts to private lists must use `lists.subscribe` instead.

- **Fix**: Liquid typed in the visual editor is now kept as typed (#438), and templates saved with curled quotes, `≠` or `&gt;` in their Liquid are repaired when they render. A comparison that now runs may show Liquid's type error, such as a number compared with a quoted value (`> "100"`): remove the quotes.

- **Improvement**: In the visual editor, block attributes, such as an image's alt or title text, can now contain `"` and `<`.

- **Security**: Liquid inside contact data, data-feed values or API-provided data is now rendered as plain text when a visual-editor email is compiled. A single render's output is capped at 10 MB.

- **Fix**: Resending a workspace invitation now sends a working link (#436). Inviting an address again refreshes its pending invitation instead of adding a second one, and accepting finds the invitee's existing account whatever the letter case.

- **Improvement**: Invited users can sign in with SSO before opening their invitation (#436). Their first SSO sign-in creates the account, even in invited-only mode or outside `OIDC_ALLOWED_DOMAINS`, and the workspace list shows their pending invitations with a **Join** button. This needs an identity provider that vouches for the address (`email_verified`; from Google, only for a Gmail or Workspace address; from Microsoft Entra ID, `xms_edov` for a member of your tenant); otherwise SSO creates no account for an invited address, even with `OIDC_AUTO_CREATE_USERS`, and the invitee uses the emailed link. A sign-in refused by the domain allowlist now says so.

- **Improvement**: Signed-in users other than the root user who belong to no workspace now see the workspace list instead of the workspace creation form.

- **Improvement**: The notification center now saves a contact's browser language and timezone on their first interaction rather than on page load, so email security scanners that only open the page no longer change them.

- **Security**: Dependency updates clear the open Dependabot and `npm audit` advisories that have a fix, including `dompurify` 3.4.17 and `seroval` 1.6.9 in the console, and `vite` 7.3.7 and 8.3.3 for advisories in its development server. `braces` and `katex` stay open until a usable fixed version exists.

- **Security**: The server is now built with Go 1.26.10, which fixes vulnerabilities in its HTTP/1 and HTTP/2 handling, MIME parsing, TLS, certificate verification and HTML templates. Building from source now requires Go 1.26.10 or later; if a Docker build stops with “go.mod requires go >= 1.26.10”, run it again with `--pull` (for example `docker compose build --pull`).

- **Improvement**: Signing in after moving an instance to a new domain now explains the fix: set `API_ENDPOINT` to the new address and restart (#435). The self-hosting docs gain a "Changing your domain" page.

- **Improvement**: `CORS_ALLOW_ORIGIN` now accepts a comma-separated list of origins, as documented.

- **Improvement**: `templates.update` on a deleted template now answers `404` and leaves it deleted (#442).

- **Improvement**: Creating a template with the ID of a deleted template now says why it is refused, and `templates.get` returns `deleted_at`. The template editor says that the editor mode can't be changed after creation (#442).

- **Improvement**: "Detect from website URL" now only picks a logo that loads as an image (#432).

- **Fix**: A contact removed from a list is now treated as off the list everywhere: broadcasts, segments, automation conditions and nodes, the API's `contact_lists` and a template's `contact.contact_lists`. Upgrading updates existing segments and live automations, and affected contacts get one `segment.left` or `segment.joined` event per segment.

- **Improvement**: Adding a removed contact back to a list with the status they had now records `list.subscribed` (or `list.pending` while awaiting double opt-in) on their timeline and as a webhook event, so "every time" automations triggered by it enroll them again, imports included. A re-add that moves them to awaiting double opt-in now sends `list.pending` as a webhook event too. Removing a contact who is already removed records nothing.

- **Improvement**: Webhooks now receive `list.pending` when a contact who unsubscribed from a list subscribes again and has to confirm, as their timeline already showed. Until now, webhooks heard of them again only when they confirmed. A status change to pending from the console, the API or an automation's Add to List node sends it too, with the status the contact came from in `previous_status`.

- **Fix**: A broadcast filtered by several segments now sends one email to a contact who belongs to more than one of them, where it could send one per segment. Such a contact also counted as several recipients in the broadcast's totals and in its A/B test.

- **Improvement**: Broadcasts to large lists are faster to send. Fetching each batch of recipients no longer rereads the part of the list already sent.

- **Fix**: When an A/B test's winner is picked by hand, the rest of the list now receives only the winning variation.

- **Improvement**: A broadcast now reaches each contact once when its A/B winner is picked through the API during the test phase, or when it is paused and resumed while a batch is being prepared.

- **Improvement**: A broadcast whose sending keeps failing is now marked failed once its last retry has failed, instead of one attempt early while that retry went on to send to the rest of the list. A pause made during that last attempt is kept.

- **Improvement**: Telemetry, when switched on, now also reports whether a workspace uses SendGrid.

- **Improvement**: Broadcasts and automation emails now go out at the rate limit set on their email integration. Each email integration sends up to 10 emails at once (1 over SMTP), where a workspace sent one at a time and never more than 3,000 per minute, and the queue is fetched without sorting its whole backlog each time. Keep the limit at or below what your provider accepts, minus your transactional traffic. `EMAIL_QUEUE_CONCURRENCY` and `EMAIL_QUEUE_SMTP_CONCURRENCY` set the number of simultaneous sends.

- **Improvement**: Restarting Notifuse during a broadcast now lets the emails being sent finish instead of sending them again after the restart. When a provider failure pauses broadcasts, the emails being sent at that moment are paused with the rest, and the integration's other queued emails, such as automation emails, go out again after the cooldown, starting with a single test email. An integration with a low rate limit no longer holds up the sends of other workspaces.

- **Improvement**: With several Notifuse instances on the same database, an email that one instance has just failed or given up on is no longer sent again straight away by another.

- **Improvement**: Template names can now be up to 255 characters (#463), and an accented letter in a template or workspace name counts as one character. The console shows the limit of the name and ID fields of templates, transactional notifications and workspaces as you type, and an ID filled in from a long name now fits its limit. The API now refuses with the reason (400) a transactional notification whose ID is over 32 characters or whose name is over 255, and a new workspace whose ID is over 20 characters or has uppercase letters.

- **Change**: The database schema moves to v42. Workspace databases get updated `contact_lists` and `message_history` trigger functions, and their stored segment queries and live automation triggers are updated in place; segments are re-evaluated for contacts removed from their lists. The system database is untouched.

## [41.0] - 2026-09-17

- **Feature**: Audit logs. Logs → Audit logs shows who did what in a workspace — a member invited, a permission set changed, an API key created, an integration edited, a template saved, a broadcast scheduled, a contact deleted — with the address it came from, the request it belonged to, and whether it succeeded, failed or was refused. The security-sensitive entries carry a before/after of what changed, with every password, secret and key replaced by `[redacted]`; the fact that they changed is kept, the values are not. Failures are recorded too: a sign-in for an unknown address, a wrong or expired code, a request refused by a permission check or by the licence, each with the reason the response deliberately does not give away. What is never recorded is the data plane — contact upserts, sends, tracking, custom events — which belongs in Logs, not in a trail.

  Entries live in the system database, keyed by workspace, so deleting a workspace deletes nothing from the log: the record of who deleted it, and of what they did before, survives. The table is append-only — a database trigger refuses every UPDATE and TRUNCATE, and every DELETE except the retention purge — so no code path in Notifuse, and no stray statement through its database role, rewrites history. It does not stop the owner of the database, who can disable the trigger, and the docs say so rather than pretending otherwise. A root user can switch the tab to the whole deployment: every workspace plus the deployment-level entries — sign-ins, the licence, the system settings.

  Reading the log is an opt-in grant. Owners always see it; a member or an API key sees it only when given the new Audit logs read permission, which is deliberately not part of "full access" — full access should not imply reading every colleague's email address, IP address and refused actions, and adding it to full access would have turned every existing full-access member into a restricted one on upgrade. The tab filters by date, action, outcome, actor, target and IP, pages by cursor, and exports the current filter as CSV or NDJSON (up to 100 000 rows; the export is itself recorded). Retention defaults to 365 days; an owner sets the workspace's own in Settings → Audit logs (0 keeps forever, otherwise 30 to 3650 days) and a root user sets the deployment default in the system settings. Each purge that removed something is recorded. Also available as `auditLogs.list`, `auditLogs.get`, `auditLogs.actions`, `auditLogs.export` and `workspaces.setAuditLogSettings`.

- **Change**: Audit logs are the sixth Licensed Feature, in the Enterprise tier. The gate is on **recording** and on nothing else: without a key covering `audit_logs` nothing is written, and nothing is refused — the page, the export and the retention setting stay available and show whatever was recorded while a key covered it. A key that lapses past its 30-day grace stops recording and writes one marker entry, `licence.recordingStopped`, so the gap is never silent; installing a key writes `licence.recordingResumed`. The startup log says `audit_logs_recording=false` when this applies. Enterprise keys issued since v40 already carry `audit_logs`, so nothing has to be re-issued. The LICENSE file of v41 and later names the sixth capability; v40 and earlier are unchanged, as the licence promises. The retention purge never consults the licence: deleting data must not depend on it.

- **Improvement**: Every API response now carries an `X-Request-ID` header, generated when the client sent none and echoed when it did. It is stored on every audit entry, so an entry can be tied back to the application log line that served it.

- **Change**: The database schema moves to v41: an `audit_logs` table in the system database, with its append-only guard and retention functions. Workspace databases are untouched.

- **Improvement**: The AI email designer now knows which category a template belongs to and designs for it. A marketing template gets a footer carrying a visible unsubscribe link and a link to the notification centre, and the assistant keeps that footer when it rebuilds the layout; a transactional template gets neither, since an API send has no list to unsubscribe from; a double opt-in template gets its confirmation button. Its list of Liquid variables now says which ones are available for which kind of send, so it stops using a variable where the send would render it empty.

- **Fix**: The AI assistants no longer stop halfway through the job. The email designer would set the subject, leave the template empty, and only build it once you asked whether it had finished; the blog assistant could do the same with an article. It gets one response per message and never sees the result of a tool call, but nothing told it so, so it would set the subject, wait for a turn that never came, and leave the template empty until you asked whether it had finished. Both are now told to make every change in one response, to build the email or the article before writing the subject or the title so a long answer loses the commentary rather than the work, and to write the reply as ordinary text. That last point cannot be obeyed by Gemini, whose function-calling contract puts the answer after the tool results rather than alongside them, so a Gemini turn left a correctly built email under a collapsed Thinking block with no reply anywhere. When a response carries tool calls and no text, the assistants now send the results back for one more round purely so the model can write that reply; a model that already answered never triggers it and nothing extra is billed. An email or article that arrives incomplete, which is what a response cut off by the token limit looks like, now says so in the thread instead of failing silently.

- **Security**: Cleared the eleven open Dependabot alerts. `google.golang.org/grpc` moves to 1.83.2 in both Go modules, closing a crash in gRPC's xDS server on a request with no `:authority` or `Host` header; Notifuse runs no xDS server, but the module version is what a scanner matches on. The three front-ends move to `vitest` 4.1.11, because the arbitrary-file-read fix in `@vitest/mocker` has no 3.x release, and to `js-yaml` 4.3.2; both are build-time only, and `npm audit` is clean in all three.

## [40.0] - 2026-09-04

- **Licence**: Notifuse v40.0 and every later release are published under the **Business Source License 1.1**, and each one converts to **AGPL-3.0-or-later four years after it ships**. Every version up to and including v39.x stays AGPL-3.0-or-later permanently; the change is not retroactive and cannot be made so.

  What you may do is close to what you could do before, and the Additional Use Grant says it in full rather than leaving it to interpretation. You may run Notifuse in production, for a business, at any scale. You may read, modify and redistribute the source. You may host it for other people **and charge them for it** — the grant permits third-party hosting explicitly, which is the clause most licences of this kind exist to forbid. The one thing it withholds is using a Licensed Feature in production without a key, and the five are named in the licence file itself rather than on a web page we could quietly edit: a fourth workspace, a permission set that is not full access, an Amazon SES tenant, single sign-on, and a multilingual template variant.

  The reason is maintenance, and it is worth being direct about it. Notifuse is built and maintained by one person. Under AGPL, anyone could take the whole thing, run it as a paid service, and contribute nothing back — and the practical answer to "who pays for the next five years of security patches, provider integrations and Postgres upgrades" was nobody in particular. BSL closes that one door and leaves every other one open. It is the same step Sentry, HashiCorp, CockroachDB, MariaDB and Grafana each took at the point where the project became something people run in production and depend on, and it is a sign the project is being run as a business that expects to still be here in ten years rather than as a side project that might not be. Software you put your customer communications through should be boring about its own survival.

  We think the four-year conversion is the part that matters most, because it is what makes this reversible in your favour and not in ours. Nothing is withdrawn permanently. Every line published under BSL becomes AGPL on a clock that runs per version and does not depend on us still being here, still being solvent, or still being interested. If Notifuse disappeared tomorrow, the code you are running today becomes free software on schedule regardless.

  Practically, for most people, nothing changes. If you self-host without a licence key, you are unaffected by the licence and affected only by the five capabilities below. There is no telemetry gate, no activation, no account and no phone-home; verification of a key is offline against a signature compiled into the binary. `notification_center/` is MIT so you can embed it anywhere, and `web_analytics_sdk/` stays AGPL-3.0-or-later because it runs in your visitors' browsers. `LICENSING.md` sets out which licence applies where.

  One consequence for contributors: pull requests are not currently being accepted, and a contributor licence agreement (`CLA.md`) will govern them when they are. A project that is not purely AGPL cannot take patches under an inbound licence it has no right to relicense, and pretending otherwise would be storing up a problem for whoever inherits this.

- **Change**: Five capabilities now require a licence key. Notifuse stays free to run and to self-host, and an installation with no key keeps everything it has today except these: creating a **fourth workspace**; **granting permissions that are not full access** — setting a member's permissions, inviting a member with a restricted set, or creating an API key with a restricted scope; **provisioning a new SES tenant**; **adding or editing a translation of a template**; and **signing in through single sign-on**. The first four refuse at the moment you create or change something and answer 402 naming the capability that is missing; the fifth simply stops offering the SSO button.

  Nothing you already have is taken away, in any licence state. Restricted permissions already held by a member or an API key stay enforced exactly as granted — nothing widens to full access on upgrade. SES tenants already provisioned keep sending through their own tenant, and the send path contains no licence check of any kind. Custom domains keep resolving, so tracking links, unsubscribe URLs already delivered and customer-facing blogs stay up. Magic-code login always works and sessions in progress survive. Scheduled broadcasts, automations, webhooks and every integration keep running. An invitation issued while licensed is still accepted after the key lapses. Removing a member is always allowed — it is what revokes a leaked API key — and no workspace, contact, key or setting is ever deleted, hidden, disabled or made read-only. The console is never put into a restricted mode of any kind. An installation already holding more than three workspaces keeps every one of them; it simply cannot create another. In the console, a control the licence does not cover is greyed out before anything is pressed, with a notice naming the capability and the plan — narrowing a member's permissions, switching a translation on, switching SES tenant isolation on — and everything you already have stays visible and can be removed.

  Template translations are gated on **authoring** and on nothing else. Translations already saved keep being sent, in every licence state — the send path resolves them without asking about the licence — editing the rest of a template that carries them is never refused, and removing one is always allowed. What an unlicensed installation cannot do is add a language or change the content of one.

  **If you sign in with SSO, read this before upgrading.** On an installation running SSO without a licence covering it, the SSO button disappears from the sign-in page and everyone signs in with a login code instead. Nobody is locked out: an SSO account always carries a verified email address, magic-code login is available unconditionally in every licence state, and sessions already open are unaffected — the change is only visible at the next sign-in. The startup log says `sso_gated=true` when this applies, and the system settings panel says so next to the switch. Installing a licence that includes SSO brings the button back immediately, with no restart.

  Install a key by pasting it in Settings → Licence as the root user, or by setting `NOTIFUSE_LICENSE_KEY` — the environment variable wins over a stored key, and while it is set the console refuses to save one rather than storing a value that would lose to it at the next restart. Verification is offline against a signature compiled into the binary: no phone-home, no account, and nothing about your licence is sent to Notifuse to verify it. One key covers one deployment, meaning one Postgres database whatever the number of API containers. A key that reaches its expiry date keeps granting everything for a further 30 days before the installation falls back to free-tier limits.

  Connecting Zapier still mints its fixed, five-resource API key in every licence state: that scope is the product's, not a permission you chose, so no licence is needed for it.

- **Improvement**: Telemetry, when switched on, also reports `version`, `license_tier`, `oidc_enabled`, `rbac_custom` and `ses_tenant` — never a key, an organisation, an issuer or a tenant name — and `TELEMETRY=false` still turns all of it off.

- **Change**: The setup wizard no longer pre-ticks "subscribe to the Notifuse newsletter". Opting in is a choice you make, not one you have to undo; the switch is still there.

- **Improvement**: The web analytics browser SDK is now shipped as a static file next to the console and notification center bundles, instead of being compiled into the server binary, and the script served on `/na.js` now carries the licence notices of everything it bundles. Official Docker images behave exactly as before. If you build the server yourself and run the binary from outside the repository, copy `web_analytics_sdk/dist/notifuse-analytics.min.js` into a `web_analytics_sdk/dist/` directory beside it — the server looks for it relative to its working directory, and serves no `/na.js` at all when it is missing rather than serving a broken one.

- **Fix**: A broadcast could lose recipients without saying so. Sent counted the messages a provider had refused, so a campaign that missed a third of its audience still reported itself Complete, and the reason sat in a Logs column that read a field the API has never returned, over an SMTP client that had already thrown the server's explanation away. Sent now counts only what the provider accepted, a campaign reads "Completed — N failed", Logs shows the provider's own words, and a provider that starts refusing everything pauses the campaign and emails the workspace owners instead of quietly spending the remaining recipients' retries. Figures for past broadcasts shift accordingly, and the same correction applies to the Sent measure in analytics.

- **Fix**: A rejection that names the recipient — a mailbox that does not exist, a full mailbox — is no longer retried three times over generic SMTP, and no longer counts toward the circuit breaker that throttles the whole workspace. None of these were being recognised, so an imported list carrying a few dead addresses in a row slowed every other send.

- **Improvement**: Failed recipients are kept and can be retried. When every delivery attempt for a recipient was refused, the queue entry used to be deleted and there was no way to find who had missed the email, let alone send it to them. Those recipients are now held for seven days and a Retry button on the broadcast sends them the same message again — fix whatever the provider objected to first. Also available as `broadcasts.retryFailed`.

- **Security**: Cleared the high-severity findings a container scanner reports against the published image. `golang.org/x/crypto` moves to 0.55.0 (CVE-2026-56854) and `golang.org/x/net` to 0.58.0 (CVE-2026-46600) in both Go modules; neither vulnerable code path is reachable from Notifuse, which imports only `bcrypt` and `idna` from them, but the module version is what a scanner matches on. The runtime base image moves from `alpine:3.19` to `alpine:3.24`, which is the only way to clear CVE-2026-40200 in musl — 3.19 reached end of life in November 2025 and its image never received the patched package. A side effect worth knowing: the `psql` and `pg_dump` bundled in the image go from 16.11 to 18.6, so they now work against the PostgreSQL 17 server Notifuse runs on instead of refusing with a version mismatch.

- **Security**: Cleared the eight open Dependabot alerts. `google.golang.org/grpc` moves to 1.83.1 in both Go modules, closing CVE-2026-84304 — a stream of fragmented HTTP/2 DATA frames could exhaust the server's memory. The console's `@tiptap/core` moves to 3.31.2, so a `__proto__` key can no longer be turned into an executable DOM attribute by the blog editor's `mergeAttributes()`, and `fflate` moves to 0.8.3 in both front-ends (CVE-2026-45820, an infinite loop on a malformed ZIP64 archive). The other two, `browserslist` 4.28.8 and `@humanfs/node` 0.16.8, are build-time only.

## [39.1] - 2026-08-29

- **Feature**: Zapier can send. A Zap can now send one of your transactional notifications — an order confirmation, a password reset, a shipping update — picking the notification from a list, choosing who receives it, and filling the template's variables from whatever triggered the Zap. The template, the sender and the tracking stay in Notifuse; the Zap only supplies the recipient and the data. Sending creates the contact if the address is new, and updates it with any contact fields the Zap fills in. Giving the step your own message identifier makes it idempotent: sending again with the same one returns the original message instead of a second email, which is what protects a password reset when Zapier retries a step.

  This is why an API key created by connecting Zapier is now granted **Transactional** read and write. That verb is wider than sending a notification you configured: it also permits creating, editing and deleting transactional notifications, testing templates and providers, and relaying through the SMTP bridge. A leaked Zapier token can therefore send mail through your provider. Connections made before this release keep the narrower grant — add Transactional to the key in Settings → Team, which takes effect on its next request and does not change the token, so no Zap needs reconnecting. Message history remains unreadable to the key either way.

- **Improvement**: `transactional.send` on a workspace with no email provider configured now answers 400 naming that, instead of a 500 whose body said only "Failed to send notification" with the cause left in the server log. Other send failures — a provider that was down, rate-limited or rejected the message — still answer 500, because those are worth retrying.

- **Improvement**: The metadata you attach to a transactional send is now visible. `transactional.send` has always accepted a `metadata` object and kept it with the message, but nothing ever showed it back to you. Logs gains a Metadata column — hide it from the column picker if you would rather not see it — and previewing a message shows a Metadata tab when that send carried any. Only transactional sends carry metadata; broadcasts and automations never set it, so the column reads empty for those. Filtering the log by metadata is not part of this.

## [39.0] - 2026-08-18

- **Feature**: Zapier. Settings → Integrations lists Zapier beside your other connectors, and connecting it creates an API key scoped to just what a Zap needs. From there a Zap can react to what happens in Notifuse — a contact created, a list subscribed to, a segment a contact entered — or reach the other way and create contacts, update them and subscribe them to your lists. Each Zap you switch on registers its own webhook subscription, which appears in Settings → Webhooks marked as Zapier's; switching the Zap off in Zapier removes it for you. Deleting the Zapier integration revokes the key it created, so the Zaps using it stop.

- **Fix** (direct API usage only — the console sends every field its forms own): Endpoints no longer clear the fields your request left out. A call naming only a name could blank a broadcast's schedule and audience targeting, an integration's credentials, a notification's channels, an automation's workflow, a blog theme's files or a workspace's file-storage settings. They patch now: omit and the stored value stands, send and it replaces, send empty and it clears. `lists.update` is the exception — an omitted or null `is_double_optin` or `is_public` answers 400 instead of guessing, because turning off confirmed opt-in is a consent change.

- **Fix**: Four fields the console dropped on save. Editing a webhook subscription switched it off and deliveries stopped silently; saving system settings blanked the OIDC redirect URI, breaking proxied SSO callbacks; saving a template detached the integration that owned it, which no API call could undo; and unchecking a broadcast's data feed left it running.

- **Feature**: A webhook subscription can be scoped to particular lists or segments. List and segment events previously reached every subscription watching that event type, whichever list or segment they concerned, leaving the filtering to whatever received them. Naming the lists or segments you care about now keeps the rest from being sent at all. Leave it unset and the subscription keeps receiving everything, exactly as before.

- **Fix**: A webhook subscription's signing secret is no longer handed out by editing it. The secret is owner-only, but renaming a subscription — or simply switching it off and back on — answered with the whole subscription, secret included, to any member holding webhook write permission. It is now returned only when a subscription is created or its secret deliberately rotated, which remain the two moments you are meant to copy it.

- **Improvement**: Outbound webhooks are now safe on more than one instance. Notifuse is designed to run as a single instance, and a second one would pick up the same queued deliveries independently, so a receiver saw the same event two or three times with nothing to tell the copies apart. A delivery is now claimed by one instance before it is sent, so running several no longer duplicates them. Receivers that built their own duplicate filtering can keep it; it will simply stop firing.

- **Improvement**: `tracking_enabled` has been removed from the broadcast create and update endpoints. Nothing ever read it — email tracking is a workspace-level setting — so clients sending it were being answered with success and no effect. Drop it from your requests; tracking itself is unchanged.

- **Improvement**: Outbound webhooks stop hammering an endpoint that has stopped answering. A subscription whose deliveries keep failing is now switched off automatically and records why, so a webhook you find disabled can be told apart from one you disabled yourself, and an endpoint replying "410 Gone" is retired at once. Retiring one takes sustained failure rather than a burst: a receiver that is briefly unreachable during an import is retried, not switched off, however many deliveries it refuses in that moment. Switching a subscription back on clears its failure history. Deleting a subscription now also clears the deliveries still queued for it, which previously lingered for the whole retention window and crowded out live traffic.

- **Improvement**: `contacts.upsert` and `lists.subscribe` now report what they did. Upsert returns the stored contact as it ended up after the merge, and subscribe returns one entry per requested list with the membership status it landed in — which double opt-in, an earlier unsubscribe or a bounced address can each decide for you. Both are additions; the fields existing clients already read are unchanged.

- **Fix**: `customEvents.upsert` no longer relabels an event's origin. A later write always stamped its own source over the stored one, so an event bridged in from Web Analytics became API-sourced the first time any call touched it — and because the outbound-webhook trigger excludes analytics events by reading that same field, those rows then started fanning out to third-party webhook subscribers. A write now leaves an origin it was not asked to change.

- **Improvement**: `customEvents.upsert` answers with the event as stored rather than with the request you sent. The write keeps the fields your body left out and discards a write whose `occurred_at` is not newer than the one already recorded, so the request was never a reliable description of what the row ended up holding.

- **Improvement**: `segments.contacts` can return whole contact records instead of email addresses alone, most recently joined first, so building on a segment no longer costs a lookup per address. Pass `expand=contact` to ask for it; without it the endpoint answers exactly as before.

- **Improvement**: `contacts.upsert` and `contacts.import` accept any JSON value in a `custom_json_*` field. They refused anything that was not an object or an array, while `lists.subscribe` stored the same value happily — so the same contact body succeeded through one endpoint and failed with a 400 through another.

- **Fix**: Endpoints answer with the right status when a request cannot be served. A revoked API key and a resource that no longer exists both came back as a server error, which reads to any client as "this instance is broken" rather than "this credential is dead" or "that list is gone" — so integrations retried instead of reconnecting or moving on. Revoked keys now answer 401, missing resources 404 naming what was not found, and deleting a webhook subscription that is already gone succeeds.

- **Feature**: API keys can be scoped. When you create a key you can now choose which resources it may read and write, instead of every key holding the run of the workspace. Leave the permissions out and the key gets full access as before, and you can change a key's scope at any time without re-issuing it. Two to know before narrowing one: sending transactional email needs Transactional write, and Contacts write is also what permits deleting contacts.

- **Change**: Several endpoints now enforce the permission they always implied — contact timelines, list membership, analytics queries, provider tests and workspace details. Members invited before permissions existed hold read-only grants, so a few write actions they could perform will now be refused; an owner can restore them from the members screen.

- **Change**: Sending transactional email requires Transactional write, over the API and the SMTP bridge alike. Registering webhooks with an email provider is now restricted to owners, like the integration it belongs to. The task endpoints require the permission belonging to the task's own feature, and tasks can no longer be created directly.

- **Change**: New Segments and Webhooks permissions. The v39 migration grants them to existing members, API keys and pending invitations, so nothing loses access on upgrade — re-narrow a key if that is not what you want.

- **Improvement**: Notifuse refuses to start when its database has been migrated by a newer build than the one starting. Such a database used to be reported as up to date and the build served traffic against a schema it was never compiled against; startup now stops instead, naming both versions and the two ways out — deploy a build at least as new as the database, or restore a database stamped no higher. Plan upgrades around it: a rolling deploy has to replace every replica before the first one migrates, because an older replica restarting afterwards will not come back up, and rolling back to a previous image needs a database from before the upgrade, since there is no down-migration and nothing lowers the recorded version for you.

- **Fix**: Closed several ways to gain access you were not granted. Any member could invite someone with any permissions they chose, an API key's address could be used to sign in as a person, and removing a key reported success even when the key had not actually been revoked.

- **Improvement**: A refused request now answers "forbidden" and names the missing permission, instead of a server error. This reaches the contact, list, segment and webhook endpoints too, which previously answered a permission refusal with a server error.

- **Improvement**: Web Analytics no longer credits a visit to your own domain. A session that starts mid-visit — when the 30-minute inactivity window lapses on a tab left open, or on the visitor's next internal click — took whichever of your pages they arrived from as its referrer, so your own hostname appeared in the referrers report and the visit's real acquisition source was lost. A referrer on the same host as the landing page is now dropped and the session reads as direct; another host, such as a docs subdomain, is still a real referral. Rows already recorded keep their values.

- **Fix**: The console no longer opens in the wrong language. Every time you opened it, the language remembered in your browser and the one saved on your account were fetched at the same time, and whichever arrived second decided the interface — so it could come up in a language you had only ever tried out, intermittently, with the language button still naming the right one. Your saved language now always wins, and a language is only remembered when you actually pick one.

- **Improvement**: Open tracking no longer leaves an empty row at the bottom of your emails. The tracking image sat on a line of text, so every tracked email ended about eighteen pixels taller than its own layout — in Outlook, a sliver of blank space you could still scroll into below the footer. The row now takes no height at all. Nothing changes about how opens are counted.

## [38.0] - 2026-08-17

- **Feature**: Web Analytics — the Staminads feature set, rebuilt on PostgreSQL. A ~21 KB gzipped cookieless browser SDK (`/na.js`) streams sessions, pageviews and goals into monthly-partitioned tables per workspace, with engaged-time metrics (TimeScore, bounce rate), editable channel-attribution rules (40 defaults, with historical backfill), goals carrying a value and a declared type — purchase, subscription, lead, signup, booking, trial or other, because only your site knows which it is — 10 custom dimensions, geo resolution from a bundled MaxMind GeoLite2 City database, and a console section with Dashboard, Explore, Goals, Filters, Annotations and Settings tabs plus a live view. Visitors can be tied to a contact: `NotifuseAnalytics.identify(email, hmac)` attaches a verified address to a session — the signature is checked against the workspace secret, so only your own server can mint one — and an address it vouches for becomes a contact if it is not one already, while visitors arriving from a tracked email link are identified automatically with no code. An identified visitor's sessions and pageviews then appear on the contact timeline, any page openable in a side panel, and both navigation and goals are usable in segment conditions, with goals also able to trigger automations (navigation never does). Calling identify() is itself the opt-in: a workspace that wants anonymous reporting simply never calls it, and obtaining consent to store browsing history against a contact remains yours to do. Charts can be annotated — a launch, a price change, an outage — each pinned to the timezone it was entered in, and broadcasts annotate themselves the moment a send starts. An AI assistant answers questions about your own traffic from the same reports the dashboard draws, so its answers and the charts beside them can never disagree; it can also drive the screen — period, comparison, filters, Explore reports — needs an LLM integration configured under Settings → Integrations, and never groups or filters by visitor email address. The v38 migration adds the tables to existing workspaces and grants the new web analytics permission to existing members and pending invitations; the feature is off until enabled in a workspace's Web Analytics settings. For high-traffic installs, `compose.alloydb.yaml` runs the same schema on AlloyDB Omni's columnar engine.

- **Improvement**: A sent broadcast links straight to its web analytics reports. Two icons in the broadcast's header open the Explore and Goals tabs filtered to that broadcast's UTM campaign over its send window plus the following week, and every variation row carries the same pair narrowed to its own UTM content — so an A/B test's two creatives can be compared by what they did on the site, not only by opens and clicks. The links need a UTM campaign on the broadcast: without one they stay disabled, because filtering on an empty campaign matches every untagged visit rather than none. A broadcast that sets its own UTM content disables the per-variation links for the same reason, since every variation then ships that one value instead of its template's.

- **Improvement**: The General and Blog workspace settings now use the same floating save bar as Web Analytics. It appears only once something has changed, offering Discard and Save Changes plus a Cmd/Ctrl+S shortcut, and leaving the section with unsaved edits asks for confirmation instead of dropping them silently — so the save control is no longer stranded below the fold of a long form. Pressing Enter in a field no longer submits these forms; save from the bar or with Cmd/Ctrl+S.
- **Improvement**: Saving blog settings no longer erases the SEO canonical URL. The console never loaded the stored value into the form, so every save sent it back empty and the blog's `<link rel="canonical">` tag disappeared. The field is now populated from the saved settings.

- **Improvement**: Tracked email links are no longer altered or missed. Appending UTM parameters rewrote the entire query string — dropping pairs Go's URL parser rejects (`?sid=1;2`, `?discount=50%off`) and re-escaping the rest — while uppercase `<a HREF="…">` was skipped altogether, leaving those links with no click tracking, UTM parameters or identity token. Links are now matched case-insensitively and left byte-for-byte as authored apart from what Notifuse appends; per-link click reporting groups by the rewritten URL, so an affected link starts a new row from this release.

- **Improvement**: `analytics.query` no longer answers an empty breakdown with one invented row. A grouped query that matched nothing returned a single row with an empty dimension and zero measures, which reads as real data and hides a table's own empty state. Ungrouped totals still answer zero, because a KPI has to render a number.
- **Improvement**: A sign-in link that carries an email (`/console/signin?email=…`) no longer loses it on the first click. A stale token in the browser makes the console's opening `user.me` call fail, and the 401 handler redirected to a bare `/console/signin` — discarding the query string that page needs — so the visitor got an empty form and only the second click worked, once the token had been cleared. The redirect is now skipped when the browser is already on the sign-in page.
- **Improvement**: The console renders Ant Design's own strings in Japanese, Italian and Brazilian Portuguese. All three were offered in the language picker and their translations shipped, but the map that hands a locale to Ant Design covered only five languages, so date pickers, table filter and sort menus, pagination and empty states silently stayed English for them. Notifuse's own strings were translated throughout, which is why this read as a half-translated screen rather than a missing language.

- **Improvement**: Listing, editing and deleting transactional notifications now require the Transactional permission. The three endpoints checked workspace membership only, so a member whose transactional access had been revoked could still read the notifications, repoint one at a different template and delete it — the console offered the permission and the API ignored it.
- **Improvement**: `analytics.query` now covers the whole of a date range's last day. A `timeDimensions` range ending on a bare date stopped at that day's midnight, so a report ending today showed nothing for today and a single-day range came back empty — the console compensated by asking for tomorrow instead. Bounds given as an explicit timestamp are still used exactly as sent.

- **Improvement**: Integration credentials are no longer sent back to the browser. Editing an integration and leaving a credential field blank now keeps the stored one, so only a value you actually type replaces it.
- **Improvement**: A send that fails no longer stores its template data in clear. Recording the failure rewrote the whole message history row from the copy held in memory, which still carried the plaintext variables, overwriting the blob that was encrypted when the row was created — magic links, confirmation tokens and API keys included. Transactional and double opt-in sends were affected; broadcasts and automations record failures differently and were not. Rows already written that way are left as they are.
- **Improvement**: Deleting a contact now erases every copy of their address. Message history and inbound webhook events had their identifying column replaced with `DELETED_EMAIL` while the address remained inside the stored payload on the same row — both of which are returned by their list endpoints — and custom events, segment memberships and segment-queue entries were not cleaned at all.
- **Improvement**: Deleting a contact now cancels email already queued to them. Queued messages carry the address independently of the contact record, so a broadcast or automation send that had not yet drained would still arrive after the contact was erased.

- **Improvement**: A List Status node now renders in an automation's Flow Stats. It appeared there with no icon and no title, and all three of its branches were dropped, so everything downstream of it floated on the canvas disconnected from the flow it belongs to.

- **Improvement**: Text that had gone missing from three screens is back, in every language. Broadcast status badges and their tooltips rendered blank, the automation Add node menu listed raw keys like `list_status_branch` instead of node names, and the toast shown when single sign-on refuses a login carried no message at all. Each passed its translation function into a helper, which silently disabled it and left those strings resolving to nothing — translations most of them already had.

- **Feature**: Automation triggers can filter who enters. A trigger now takes **entry conditions** — the same builder segments use, over contact properties, list memberships, past activity and goals — so an event enrolls only the contacts that match. Set them in the trigger panel under Entry conditions. A contact who does not match is never enrolled, which differs from a Filter node after the trigger: that enrolls first and then exits, and with **Once per contact** it uses up the contact's single entry. A count of past activity includes the event that fired the trigger, so "opened at least 3 emails" enrolls on the third open.

- **Improvement**: Every automation node takes an optional description, not just the Filter node. It appears under the node's title on the canvas and in Flow Stats, so a flow of Email and Delay cards explains itself without opening each node. Removing a condition tree now asks for confirmation first.

- **Improvement**: Undo in the automation editor now works in whole edits rather than single characters. Typing in a text field — a webhook URL, a custom event name, a node description — recorded a step per keystroke, so Cmd+Z crawled back one letter at a time and a long edit could push earlier node and connection changes out of the 200-step history. A run of typing in one field is now a single step.

- **Improvement**: An automation's status and the database trigger that enrolls contacts for it are now kept in agreement. They were saved separately, so an automation could keep enrolling after being paused or deleted, or show Live and enroll nobody; enrollment now checks that the automation is live, and two people acting on the same automation at once no longer silently undo each other.

- **Fix**: In the Blog and Email AI assistants, a reply that only used a tool and wrote no text left the conversation in a state the AI provider rejected, so the next message failed. The conversation is now repaired before it is sent.
- **Fix**: `user.me` answers 500 instead of 401 when it cannot verify a session at all. A transient database error was reported as an expired session, and the console deletes the stored token on any 401 — signing people out over a blip.
- **Fix**: Duplicate rows are recognised on a PostgreSQL server running a non-English locale. They were detected by matching the driver's English error text, which PostgreSQL translates according to `lc_messages` — so on a French or Japanese server single sign-on reported an account already linked to another identity as a generic “sign-in failed, please try again”, re-running the setup wizard failed instead of accepting the root user it had already created, and creating a template whose id was already taken answered a bare 500 rather than saying which id clashed. Detection now keys off the SQLSTATE, which no locale changes.
- **Fix**: The transactional notification endpoints now answer 403 when a member lacks permission, instead of a 500 — or, when the denial came from the template check, a 400 blaming the template (`invalid template for channel email: Insufficient permissions…`). `transactional.testTemplate` went further and answered 200 with the denial buried in the response body; it also answers 404 again for a template that genuinely does not exist.
- **Fix**: The blog feed no longer compresses its response for a client that refused compression. `Accept-Encoding: gzip;q=0` is an explicit refusal, and the feed read it as consent.

## [37.3] - 2026-08-06

- **Fix**: A broadcast that was interrupted once no longer displays that error for the rest of its send. Recording why a run was cut short — which now happens on every restart, since an interruption stops consuming the retry budget — wrote a reason that nothing cleared until the whole broadcast finished, so a send progressing perfectly well kept showing a red error from a restart that happened slices ago. The reason is now cleared when the task is claimed again, and still shown while the task is waiting to resume.

## [37.2] - 2026-08-05

- **Improvement**: A broadcast no longer dies when the connection that triggered it goes away. Task execution ran on the triggering HTTP request's context, so the dispatcher's own 53s client timeout — only 3s above a 50s broadcast slice — cancelled the run mid-batch, aborting the enqueue transaction and surfacing as `sql: transaction has already been committed or rolled back` followed by a misleading `[BROADCAST_NOT_FOUND] ... context canceled`. Execution is now bounded by the task's own deadline instead of the caller's connection, and each dispatch waits for as long as its task may legitimately run rather than a fixed 53s (which also silently truncated the 300s segment-recompute tasks).
- **Improvement**: `max_retries` is now a consecutive-failure budget instead of a lifetime one. It was never reset, and *pausing* a broadcast counted as a failed attempt, so three pause/resume cycles — or three transient failures hours apart during a long send — permanently killed a broadcast. A run interrupted by a restart or a hung-up caller no longer consumes the budget at all, and resuming a broadcast clears it.
- **Improvement**: A failed batch enqueue no longer skips recipients. The sender reported the whole batch as processed even though its single transaction had written nothing, so the orchestrator advanced past those contacts and they were never mailed — with every enqueue failing, a broadcast would march through its entire audience and still report itself as sent. The batch is now retried from the same cursor.
- **Improvement**: A broadcast interrupted past its retry limit is now paused with a reason, and resumable from where it stopped, instead of being stranded. The write that finalised its status ran on the very context whose cancellation caused the failure, so it silently did nothing and left the broadcast stuck in "sending" for good with its task dead.
- **Improvement**: An A/B test whose first sending run was cut short — a transient database error, a restart — could then send the **entire audience** as a single blast with variations mixed, instead of only the test sample, and leave the broadcast stuck in "testing" with no way forward. The run that opens a test phase records the phase in the task's state, but a failed run saves no state, and the next run had no way to recover the phase from the broadcast's own status.
- **Change**: `GET /api/cron` returns `202 Accepted` immediately instead of holding the caller open for the whole run, restoring the behaviour external cron setups relied on before in-process execution landed. A caller that gives up no longer cancels the tasks it started, and overlapping triggers are ignored while a run is in flight.

## [37.1] - 2026-08-04

- **Feature**: Amazon SES integrations can isolate their sending reputation. Notifuse provisions a tenant per integration with its own suppression list and associates the configuration set and sender identities with it, so one workspace's bounces can no longer pause sending or suppress recipients for another. Sends moved to the SES v2 API, which is the only place the tenant parameter exists. Isolation can be switched off again at any time — sends revert to the shared reputation on the next message, while the tenant keeps its suppression list for when it is switched back on. An existing tenant and configuration set can be used instead under Advanced, and everything is off by default — AWS bills per tenant per month (#400)
- **Fix**: Emails sent with both CC and BCC through Amazon SES dropped their CC recipients. The attachment path wrote a `Cc:` header but built the envelope from the To and BCC addresses only, so the CC recipients were never actually delivered to — the message looked correct in the inbox of everyone who did receive it.
- **Fix**: Amazon SES sends no longer look up the configuration set on every message. AWS allows that call once per second per account and region, so any send rate above one per second was throttled, and a throttled lookup silently sent the message with no configuration set at all — losing its delivery, bounce and complaint tracking. The name is now recorded when webhooks are registered, and the lookup that remains for older integrations is memoised and de-duplicated.
- **Fix**: Updating an email integration through the API no longer erases server-managed SES state. `workspaces.updateIntegration` replaced the whole provider object, so any client whose payload omitted them wiped the inbound topic ARN — breaking stop-on-reply — along with the configuration set and tenant names. These fields are now preserved server-side.
- **Fix**: Unregistering webhooks on an Amazon SES integration no longer deletes the configuration set when a tenant sends through it, which would have made every subsequent send fail. Deleting the integration now removes the whole set of provider resources — the configuration set and, for a Notifuse-managed tenant, the tenant itself — in the order AWS requires, so nothing is left billing after the integration is gone. Reading webhook status also no longer crashes when the configuration set exists with no event destination, which is the normal state of an operator-supplied one.

## [37.0] - 2026-08-02

- **Security**: Segment and automation conditions that filter contact-timeline events by a field value built their SQL by splicing the field name straight into the query text. A crafted `field_name` could close the quote and append arbitrary SQL, and the segment preview count turned that into a boolean oracle — any workspace member could read any table in their workspace database. JSONB keys are now bound as query parameters, and workspace migration v37 recompiles stored segment queries so already-saved segments are repaired without being re-saved.
- **Feature**: Goal conditions can be negated. A segment or automation filter can now say "has **not** purchased in the last 30 days", which also matches contacts with no matching events at all. This was previously inexpressible: the condition compiles to an aggregate grouped by contact, so a contact with zero events produced no group and could never satisfy it — meaning a "count is 0" condition silently matched nobody, and comparisons like `sum ≤ 1000` silently excluded everyone who had never converted (#399).
- **Feature**: Goal conditions can filter on the event name, the goal name and the event's own `properties` payload, instead of only the seven goal types. The goal-name filter was already supported by the API but had no input in the console (#399).
- **Feature**: Contact datetime properties gain a "not in the last X days" operator. It deliberately includes contacts whose date was never set — someone who never converted has not converted in the last 30 days either — where a plain negation would silently drop them (#399).
- **Feature**: The segment editor counts matching contacts while a condition is still open in its form, instead of only once it has been confirmed. The count refreshes on its own as the condition's inputs change, and keeps the last valid number on screen — dimmed — while a condition is too incomplete to be counted.
- **Fix**: Changing the timeframe operator of a segment or automation condition no longer carries the previous operator's values over. Switching "in date range" to "in the last X days" kept both dates, so saving failed with `in_the_last_days requires 1 value` — and coming from a single date it parsed the year, quietly meaning "in the last 2026 days". Switching the other way silently reused the range's start date. The values are now cleared when the operator changes.
- **Fix**: Custom events whose `event_name` exceeded 37 characters could not be created at all. The timeline trigger writes `custom_event.<event_name>` into `contact_timeline.kind`, which was `VARCHAR(50)`, and because the trigger runs after insert the overflow aborted the whole event ingestion. Workspace migration v37 widens the column.
- **Fix**: Workspace migration v37 could abort startup with `cannot alter type of a column used in a trigger definition`. PostgreSQL refuses to widen `contact_timeline.kind` while any trigger depends on the column, and every live automation installs one whose WHEN clause reads it — a single active automation in any workspace was enough to stop the server from booting, on every restart. The migration now drops the dependent triggers, widens the column and recreates them unchanged in the same transaction.

## [36.1] - 2026-08-01

- **Fix**: Deleting a workspace no longer revokes the application user's privileges on the *system* database. The revoke statements applied to the connected database rather than to the workspace being deleted, so afterwards authentication failed with `permission denied for table users` (superuser deployments, the default, were unaffected). Workspace databases are now removed with a single `DROP DATABASE ... WITH (FORCE)` and the system-database cleanup runs in one transaction. To repair an already-affected install, connect to the system database and run `GRANT ALL ON ALL TABLES IN SCHEMA public TO <db_user>;` plus the same for `ALL SEQUENCES` (#396)
- **Fix**: `templates.create` and `templates.update` no longer crash the request when the `email` object omits `visual_editor_tree`. Validation called a method on the missing tree and panicked, so the connection was dropped and API clients behind a reverse proxy saw a bodyless `502 Bad Gateway`; such payloads now return `400` naming the missing field and pointing to the code-mode alternative (`editor_mode: "code"` with `mjml_source`). Also applies to per-language `translations` entries (#401)
- **Fix**: Applying preview text to a template whose MJML already contains a self-closing `<mj-preview />`, or an `mj-preview` carrying attributes, no longer injects a *second* preview element. Only the plain `<mj-preview>` form was recognised, so the other two shapes were treated as "no preview present" — the attribute form shipped two preheader blocks with the stale text still in the first, and a bare `<mj-preview />` (which an `mj-liquid` block can emit) was duplicated instead of filled. Both shapes are now matched, attributes are preserved, and a self-closing tag is expanded in place (#394)
- **Fix**: Preview text containing Liquid no longer breaks sends for code-mode templates, and preview or title text that renders to a value containing `<` or `>` no longer fails compilation. Code-mode templates escaped the preview text *before* rendering it, so a feed value containing `&` (e.g. a "News & Updates" subject) aborted the whole send with an XML parse error, and Liquid comparisons such as `{% if a > b %}` silently evaluated the wrong branch because the operator had been entity-encoded. Separately, `<` and `>` were escaped with named entities that the MJML parser decodes back into markup before parsing, so an `mj-preview` or `mj-title` block whose Liquid resolved to a value containing angle brackets failed to compile (#394)
- **Fix**: Liquid in a template's *Preview Text* is rendered again at send time for visual-editor templates whose body has no `mj-preview` block — the common case for console-built templates. The preview text was spliced into the MJML after Liquid processing had already run, so expressions like `{{ global_feed.subject }}` reached recipients literally in the inbox preview text; the injected value is now rendered through Liquid first, and malformed Liquid in preview text surfaces as a compile error instead of being sent raw. Rendered preview values containing `<`, `>` or `&` no longer break the send either: the injected text is escaped with numeric character references, which survive MJML parsing where the named `&lt;`/`&gt;` entities are decoded back into markup (#394)

## [36.0] - 2026-07-10

- **Feature**: Transactional email attachments support a per-attachment `content_id` for inline images (e.g. per-recipient QR codes) — set `disposition: "inline"` plus `content_id` and reference the image from the template as `<img src="cid:...">`. Works across all email providers; inline images are assembled in a `multipart/related` MIME subtree on Amazon SES (previously they could show up as dangling attachments in Gmail/Outlook) and the SMTP provider now emits the RFC 2045 angle-bracketed `Content-ID` header that strict clients like Outlook require (#393)
- **Fix**: SMTP connections on port 465 now use implicit TLS (SMTPS). Workspace SMTP integrations, the setup wizard's "Test SMTP Connection", and system emails (magic codes, invitations, alerts) always spoke plaintext-first SMTP — waiting for a greeting that an SMTPS server never sends before negotiating STARTTLS — so a port-465 + TLS configuration hung or timed out. With TLS enabled and port 465, the client now performs the TLS handshake immediately after connecting and skips STARTTLS. TLS on any other port still negotiates STARTTLS, and `use_tls=false` remains plaintext, including on port 465. The TLS handshakes in the raw SMTP sender (both implicit and STARTTLS) are also now bounded by the dial timeout instead of hanging indefinitely on an unresponsive server (#385)
- **Fix**: OIDC sign-in no longer permanently fails with IdPs that omit the `email_verified` claim (Microsoft Entra ID, Cloudflare Access): an absent claim decoded as `false` and rejected every first login. Setting the new env-only `OIDC_ALLOW_UNVERIFIED_EMAIL=true` (default `false`) accepts first logins whose id_token omits the claim; an explicit `email_verified=false` is still always rejected, and the rejection log now names the flag to set (#388)
- **Fix**: Enabling OIDC through the setup wizard persisted `oidc_scopes="openid"` (the wizard has no scopes field), and that stored value overrode the `openid email profile` default at boot — authorize requests then lacked the email/profile scopes, so IdPs returned tokens without an email. The wizard and the settings screen now persist the full default when scopes are left empty, and the v36 system migration heals existing rows still holding the bare legacy value (when a row is healed the server restarts once so the change takes effect immediately) (#389)
- **Feature**: Segments and automation conditions can now target link clicks by broadcast and by URL. A "clicked email" timeline condition can be scoped to a specific broadcast and/or to a clicked link, where the link is matched as a case-insensitive substring of the destination URL (e.g. `/pricing` matches `https://acme.com/pricing?utm_campaign=summer`). This makes segments and automation filters like "clicked the pricing link in the Summer Sale broadcast" possible; it builds on the per-link click data already recorded in `message_history.clicked_links`, so no migration is needed (#339, #311).
- **Fix**: Viewing the contacts of a segment no longer returns a server error. The `segments.contacts` endpoint ordered by a `created_at` column that `contact_segments` does not have, so every request failed; it now orders by `matched_at` (when the contact joined the segment).
- **Fix**: Removed the "Photo URL" option from the automation *contact updated* trigger's field list — contacts have no photo-URL field, so an automation filtered on it could never fire.
- **Fix**: Segment/automation conditions that filter contact-timeline events by a field value now work. The query builder referenced a non-existent `metadata` column on `contact_timeline` (event fields live in the `changes` JSONB as `{field: {old, new}}`), so any such condition failed at SQL execution; it now reads the field's new value from `changes`.
- **Fix / Change**: The contact timeline now records email engagement events in the same dot notation as the rest of the timeline and the webhooks — `email.opened`, `email.clicked`, `email.bounced`, `email.complained`, `email.unsubscribed`, plus `email.sent` and `email.updated` — replacing the old `open_email` / `click_email` / `insert_message_history` / `update_message_history` names. This fixes automations triggered by an email engagement event, which previously never fired because the trigger listened for `email.clicked` while the timeline stored `click_email`. Workspace migration v36 renames existing timeline rows, rewrites stored segment definitions (both the tree and the compiled query) and regenerates the triggers of already-live automations, so segments and automations keep working without needing to be re-saved. The `email.sent` and `email.delivered` options were removed from the automation trigger list — they could never fire, and an `email.sent` trigger would loop an "every time" automation that sends email. (#339)
- **Security**: `golang.org/x/crypto` is pinned to 0.52.0 in both Go modules, closing the SSH-related advisories (12 critical/high) flagged by Dependabot.
- **Fix**: Automation email nodes now display the selected template's name on the canvas for non-marketing templates (e.g. `welcome`). The canvas resolved names from a reference list restricted to `category: 'marketing'`, while the node picker lets you select an email template of any category — so a validly selected non-marketing template fell back to the generic "Template set" label; the reference list is no longer category-restricted (#391).
- **Change**: Mailjet can now only be used as a transactional email provider, not a marketing one, because the Mailjet API overwrites unsubscribe links and breaks Notifuse's unsubscribe links. Newly assigning Mailjet as the marketing provider is rejected at settings-save, and marketing sends are refused at provider resolution — so workspaces that already had Mailjet assigned keep saving unrelated settings normally, but their broadcasts fail with a clear error until they switch the marketing provider.

## [35.1] - 2026-07-08

- **Security**: Bumped `golang.org/x/crypto` to 0.52.0 in both Go modules to resolve the SSH-related advisories (12 critical/high) flagged by Dependabot.

## [35.0] - 2026-07-03

- **Fix**: The contacts multi-select no longer gets out of sync when deleting via the row's ⋯ menu — clicking a dropdown item invisibly toggled the row's selection (the click bubbles through the React portal to the row's select-on-click handler), and a deleted contact was never removed from the selection, leaving a phantom "N contacts selected" bar whose stale emails a later bulk *Add to list* would even re-create via upsert (#374).
- **Feature**: Broadcast reports now show a per-link click breakdown — total clicks and unique clickers per destination URL (UTM parameters kept, since they are commonly used to tell links apart). Clicks are recorded per URL in a new `message_history.clicked_links` JSONB column added by workspace migration v35; recording starts immediately after the upgrade, including for emails already sent (the destination URL is embedded in their tracking tokens), so the breakdown only covers post-upgrade clicks and legacy `/visit` links remain aggregate-only (#339, #311).
- **Fix**: One-time authentication emails (the built-in Supabase notifications: magic link, signup confirmation, invite, recovery, email change) are no longer rewritten through the click-tracking redirect — their links previously depended on the API being up and could be consumed by mailbox link scanners before the user clicked. Transactional notifications gain a tri-state `tracking_mode` (inherit the workspace setting, or disabled — which also suppresses UTM rewriting); an absent field on update keeps the stored value so partial edits cannot wipe an opt-out, and migration v35 sets `disabled` on existing Supabase notifications.
- **Fix**: A/B-test broadcasts no longer attribute most recipients' link clicks and `{{ utm_content }}` values to the wrong variant. When no explicit `utm_content` was set, the first processed recipient's template ID was written back onto the shared broadcast object and frozen for every later recipient — and in batch sends the template data even lagged one recipient behind the rewritten links. `utm_content` is now computed per recipient from the variant actually chosen for them, and `utm_term` is applied consistently across both send paths.
- **Fix**: The automation *Add to List* node no longer fails silently. Its "Subscribed" option stored an invalid `subscribed` status that the backend rejected (only `active`/`pending` are valid), so contact journeys stalled at that node with no visible error. The editor now stores `active`, node configurations are validated when the automation is saved so an invalid status is caught immediately, and a data migration repairs existing automations, contact lists, and timeline entries that still carry `subscribed` (#376).
- **Improvement**: Concurrent template edits no longer silently overwrite each other. Template saves were last-writer-wins, so a save based on a stale revision clobbered newer changes. The editor now sends the revision it was based on and the server rejects a stale-base save with `409 Conflict`, prompting to reload the latest or overwrite. Covers the email template, blog post, and transactional-notification editors (#378).
- **Security**: Bumped the console's `echarts` dependency to 6.1.0 to resolve a cross-site scripting (XSS) advisory (GHSA-fgmj-fm8m-jvvx) flagged by Dependabot.
- **Fix**: Resolved intermittent `pq: password authentication failed` / "failed to get workspace connection" errors under load. The workspace connection manager health-check-pinged the cached pool on every query and evicted, closed, and rebuilt it (re-hitting the `postgres` admin database) on any slow ping or transient blip; it now reuses cached pools and creates them without a global lock (#380).
- **Fix**: Adding a contact (or adding a contact to a list from the details drawer) now refreshes the contacts list immediately instead of requiring a hard page reload. The "Add" contact drawer never invalidated the React Query cache on success, and the "add to list" action only refreshed the contact details — both now invalidate the contacts list (and total count) so the new contact appears right away (#364).
- **Improvement**: Faster email rendering — Liquid engines are now reused across blocks via a pool instead of being rebuilt for every block, and constant regexes are compiled once, cutting per-block Liquid processing time by ~3× (~8× under concurrent sends) during broadcasts (#381).
- **Improvement**: AI Email Designer reliability with reasoning models (e.g. DeepSeek) — thinking now streams into a collapsible panel, the preview refreshes immediately after AI edits, a generated email that doesn't compile surfaces the MJML error instead of silently looking successful, hitting the token limit shows a non-destructive warning instead of wiping the answer, and OpenAI-compatible integrations gain a reasoning-effort selector (#363).
- **Feature**: Search templates by name on the templates list — a debounced name search beside the category filter, persisted in the URL, mirroring the broadcasts search (the already-loaded list is filtered client-side).

## [34.1] - 2026-06-25

- **Fix**: Workspace SMTP integrations now connect to servers that advertise only `AUTH LOGIN` (such as Azure Communication Services) — the raw SMTP sender hardcoded `AUTH PLAIN` and was rejected with a 504 before credentials were ever checked. It now reads the AUTH mechanisms advertised in EHLO and uses LOGIN when PLAIN isn't offered, preferring PLAIN when both are available (#368).
- **Fix**: Unsubscribing from the notification center works again. The widget's "Unsubscribe" action and per-list toggle (and the console) now post to a dedicated `/unsubscribe` endpoint, while `/unsubscribe-oneclick` is reserved for the RFC 8058 mail-client one-click carried in the `List-Unsubscribe` header (it still accepts the legacy JSON body as a backward-compatible shim). When v34.0 made `/unsubscribe-oneclick` strictly RFC 8058 for the Gmail/Yahoo one-click fix, the notification center's JSON request was rejected with `400 "Invalid request"` and contacts stayed subscribed (#371).
- **Fix**: A freshly installed root account no longer crashes the console on first login. Before any workspace existed, `user.me` returned `"workspaces": null` instead of `[]` for the `ROOT_EMAIL` user — the root path returns the workspace list straight from the database, which is a nil slice when empty — and the console crashed with `Cannot read properties of null (reading 'length')` instead of redirecting to workspace creation. The repository now returns an empty (non-nil) slice so the API always serializes `[]`, and the console normalizes a null `workspaces` to an empty array as a safeguard (#367).
- **Fix**: An `mj-button` (or `mj-social`) whose inner padding was edited in the visual editor no longer vanishes in Gmail — the inner-padding object was compiled into the CSS as a Go map literal (`padding:map[bottom:0px top:0px]`) that strict clients reject; it now compiles to a valid CSS shorthand, and the editor no longer stores padding as an object (#369).

## [34.0] - 2026-06-20

- **Feature**: Single Sign-On via OpenID Connect (OIDC) alongside magic-code login — off by default and enabled per deployment with `OIDC_*` env vars, the setup wizard, or Settings → SSO (client secret encrypted at rest), so the sign-in page shows an SSO button only when it is turned on. Invited-users-only by default with opt-in just-in-time provisioning gated by a verified-email domain allowlist; identities are keyed on the durable issuer+subject pair (never email alone) and login still requires a workspace invite or `ROOT_EMAIL` for access. Uses Authorization Code + PKCE and works with any compliant provider (Google Workspace, Keycloak, Okta, …); adds the `federated_identities` system table (migration v34).
- **Fix**: One-click unsubscribe (RFC 8058) now works end-to-end. The `/unsubscribe-oneclick` endpoint takes its parameters from the `List-Unsubscribe` URL query string — it previously tried to JSON-decode the POST body and rejected every mail-client request with `400 "Invalid request body"`. The emitted URL now also carries the `email_hmac` the endpoint verifies. And the endpoint no longer applies User-Agent bot detection, which silently dropped the automated POSTs that Gmail/Yahoo/Apple (and tools like `curl`) actually send (returning `200` while leaving the contact subscribed); it instead requires the RFC 8058 `List-Unsubscribe=One-Click` body token to deflect bare prefetch/scanner POSTs (#362).
- **Feature**: Google Gemini is now a selectable LLM provider for the AI agent (blog & email generation), alongside Anthropic and OpenAI — configure it under Settings → Integrations with a Gemini API key and model (default Gemini 3.1 Pro); when multiple LLM integrations are configured, a provider dropdown in the AI chat selects which to use.
- **Feature**: Search broadcasts by name and filter by status on the broadcasts list — a grouped status filter (All/Draft/Scheduled/Sending/Sent/Failed) plus a debounced name search beside it, both persisted in the URL; the `broadcasts.list` API now accepts multiple statuses and a name search (#335).

## [33.0] - 2026-06-16

### Database Schema Changes

- Migration v33.0 (workspace): adds `message_history.smtp_message_id` (with a partial index) for reply matching, `automations.exit_on_reply`, a partial unique index on `inbound_webhook_events` to dedup replayed replies, and redefines the `track_inbound_webhook_event_changes()` trigger so inbound events of type `reply`/`auto_reply` surface on the contact timeline as `email.replied`/`email.auto_reply`. Column adds are nullable/constant-default (instant, no table rewrite).

### Features

- **Feature**: Stop-on-reply for automations (#346). When a contact replies to a sequence email, the journey stops. Replies are ingested via a new public endpoint `POST /webhooks/email/inbound?workspace_id={id}&integration_id={id}` (Mailgun first; provider-agnostic parser registry for the rest). For Mailgun, the inbound Route that forwards replies to this endpoint is now created automatically by the same **Register Webhooks** action used for delivery/bounce webhooks (only the DNS MX records remain a manual step); the route is non-preemptive (no `stop()`, lower priority) so it never silently overrides other inbound consumers on a shared Mailgun domain. The public endpoint is rate-limited per source IP and per workspace, and permanent client errors return 4xx (not 5xx) so providers don't retry-loop. Inbound mail is classified so bounces and out-of-office auto-replies never count as a reply. A genuine reply is matched to the send strictly by `In-Reply-To`/`References` → the `Message-ID` stored at send time (persisted before the email is dispatched so even an instant reply matches), which both identifies the contact and scopes the exit to the exact automation that sent the replied-to email; replies that don't match a stored send are ignored, and a replayed/duplicate reply is deduplicated so it can't re-exit a re-enrolled journey. The matched reply is recorded on the contact timeline as `email.replied` and — when the automation has **Exit on reply** enabled — exits the contact's journey (bounded to journeys entered before the reply). The stop is enforced by a layered guarantee (event-driven interrupt + an active-guarded optimistic lock on the executor's happy *and* error paths + a just-in-time guard in the email queue worker) so it holds whether the contact is mid-delay or the next email is already queued, and a concurrent exit is never resurrected by a retry. The feature is free for workspaces that don't enable it (no extra per-send queries or index maintenance).
- **Feature**: Stop-on-reply also supports **Amazon SES** — inbound replies arrive as RSA-signature-verified, topic-bound Amazon SNS notifications; **Register Webhooks** auto-provisions the SNS topic + a coexistence-safe SES receipt rule (scoped to verified identities, region-validated), and the Message-ID SES returns at send is captured and matched host-independently (#346).
- **Feature**: `ROOT_EMAIL` now accepts multiple comma/semicolon-separated emails, so a shared self-hosted instance can have more than one root administrator without displacing the first. Root-gated actions (workspace creation, system settings, root HMAC sign-in) now check list membership instead of a single equality, and a user row is created on startup for every listed root so each can sign in immediately. Matching is case-sensitive and a single email behaves exactly as before. The console System Settings drawer edits the list as tags; the setup wizard still establishes the primary (first) root. Example: `ROOT_EMAIL=alice@example.com,bob@example.com` (#361).

### Fixes

- **Fix**: Translated email templates now send with their own inbox preview text (preheader) instead of the default language's. The inbox preview is rendered from the `mj-preview` block embedded in the email tree, but the metadata-sync that stamps it from the `subject_preview` field only ran for the default template — never for translations — so a translation kept the preview value it was cloned with, even after its preview was edited and saved. The sync now stamps every language variant, and all send paths (broadcast, automation, transactional) additionally inject each resolved variant's `subject_preview` at compile time, which also corrects already-saved translations without a re-save (#359).

## [32.3] - 2026-06-01

- **Security**: Broadcast data-feed endpoints (`broadcasts.refreshGlobalFeed`, `broadcasts.testRecipientFeed`) are no longer a server-side request forgery (SSRF) vector and now require `broadcasts:write`. The data-feed fetcher used a plain HTTP client with no address validation, so any authenticated workspace member — including a read-only member — could make the server fetch an arbitrary URL (internal services, the private network, or the cloud instance metadata endpoint) and read back the JSON response. The fetcher now uses the SSRF-safe client already used for favicon detection (dial-time rejection of private/loopback/link-local/reserved ranges, redirect re-validation, DNS-rebinding protection), and both service methods enforce the same write permission as broadcast creation. Trusted self-hosted deployments that intentionally fetch feeds from their internal network can opt out with `BROADCAST_DATA_FEED_ALLOW_PRIVATE_HOSTS=true`.
- **Security**: All broadcast operations now enforce workspace permissions. Previously only create/get/refresh/test were permission-checked, so any workspace member — including a read-only member — could update, delete, schedule, pause, resume, cancel, send, and select A/B winners for broadcasts. Mutating operations now require `broadcasts:write` and listing/test-results require `broadcasts:read`; unauthorized requests receive `403 Forbidden`.
- **Fix**: The task scheduler now executes due tasks in-process when the internal scheduler is enabled (`TASK_SCHEDULER_ENABLED`), instead of dispatching them over HTTP to its own `/api/tasks.execute` endpoint. In single-instance deployments where the app cannot reach its own public URL (e.g. a pod that is itself the load balancer's backend), the self-call failed with `connection refused` and left `send_broadcast` and other tasks stuck `pending`; HTTP fan-out is still used when the scheduler is disabled (external cron).
- **Fix**: Selecting a different email node in the automation editor now refreshes the config panel — the shared template selector (`TemplateSelectorInput`) cached the first template it resolved and ignored later changes to its controlled `value`, so switching between email nodes kept showing (and appearing to edit) the first node's template (#353).
- **Fix**: Test emails sent from the template editor now honor the template's Reply-To — the `transactional.testTemplate` path built the message from the modal's options only and never fell back to the template's `reply_to`, so test emails arrived without a `Reply-To` header (real automation/broadcast/transactional sends were already unaffected); an explicit Reply-To from the modal's Advanced options still takes precedence (#355).
- **Fix**: Workspace members with the `workspace` write permission ("full access") can now manage contact custom field labels. Previously both the Settings → Custom Fields controls and the underlying save were gated to workspace **owners** only, so full-access members had no way to add or edit field labels (#354). Custom field labels are now managed via a dedicated, permission-checked endpoint `POST /api/workspaces.setCustomFieldLabels` (granular `workspace:write` instead of owner role), mirroring the template-blocks pattern. As a side effect, `workspaces.update` no longer writes custom field labels — so an owner saving general settings can no longer clobber labels set by a member.
- **Fix**: Workspace members with the `blog` write permission can now manage blog settings — enabling the blog and editing its title, SEO, pagination, and feed configuration. Previously both the Settings → Blog editor and the underlying save were gated to workspace **owners** only, so a delegated "blog manager" granted `blog:write` could publish posts and themes but could not enable the blog or change its settings. Blog settings are now managed via a dedicated, permission-checked endpoint `POST /api/workspaces.setBlogSettings` (granular `blog:write` instead of owner role), mirroring the custom-field-labels pattern. As a side effect, `workspaces.update` no longer writes blog settings — so an owner saving general settings can no longer clobber blog config set by a member.
- **Fix**: Broadcasts to a double opt-in list no longer reach contacts who never confirmed — recipients whose `contact_list` status is `pending` are now excluded from both the recipient count and the send (#344).
- **Fix**: Typing into a button's text editor in the email builder no longer puts each character on its own line — StarterKit's `TrailingNode` was enabled in the button's paragraph-less inline schema, where it falls back to `hardBreak` and appended a `<br>` after every keystroke; it is now disabled for the inline editor (#352).
- **Improvement**: `{{ workspace.base_url }}` / `{{ workspace.website_url }}` now render in the template preview — the `/api/templates.compile` endpoint injects the workspace object server-side (filling only missing keys, so historical message snapshots are preserved), so any API consumer gets it, not just the console, and the Preview tab no longer renders `website_url` as empty (#342).
- **Refactor**: Extracted shared `WorkspaceSettings.ResolveEndpoint` and `BuildWorkspaceTemplateVars` helpers, replacing ~8 duplicated copies of the tracking-endpoint resolution and `workspace` template-object construction across the send and preview paths.

## [32.2] - 2026-05-31

- **Feature**: Exposed `{{ workspace.website_url }}` in email templates — the workspace's public Website URL (trailing slash trimmed), distinct from `{{ workspace.base_url }}` (the tracking endpoint) — so templates can compose application links like `{{ workspace.website_url }}/users/verify/xxx` instead of pointing at the tracking domain (#342).

## [32.1] - 2026-05-29

- **Feature**: Exposed `{{ workspace.base_url }}` in email templates — the resolved Custom Endpoint URL (or the default API endpoint), trailing slash trimmed — so templates can compose links from relative paths like `{{ workspace.base_url }}/users/verify/xxx` (#342).
- **Security**: Bumped `liquidjs` to 10.27.0 in console to clear 6 Dependabot alerts (critical RCE, ReDoS in `strip_html`, `date` filter padding DoS, `{% render %}` `ownPropertyOnly` bypass, empty `{% for %}` renderLimit bypass, and `strip_html` newline XSS); `npm audit fix` also cleared transitive `brace-expansion` and `ws` advisories.
- **Fix**: Mailgun webhook registration no longer fails with `400` on domains shared with other services — Notifuse now merges its callback URL into each event's existing URL set via `PUT` (up to Mailgun's limit of 3 per event) instead of always `POST`ing, and unregistering removes only its own URL while preserving other consumers' (#340).

## [32.0] - 2026-05-22

### Database Schema Changes

- Migration v32.0 adds a `language` column (`VARCHAR(10) NOT NULL DEFAULT 'en'`) to the system `users` table. Existing users default to English.

### Features

- **Feature**: System emails and the console UI are now localized per user. Each user has a `language` preference — one of `en`, `fr`, `es`, `de`, `ca`, `pt-BR`, `ja`, `it` — that drives both their console UI locale and the language of the system emails (authentication code, workspace invitation, broadcast circuit-breaker alert) sent to them. The language is changed from the console language switcher and persisted via the new `POST /api/user.updateLanguage` endpoint. Magic-code emails use the recipient's language, circuit-breaker alerts use each owner's language, and workspace invitations use the inviter's language.

## [31.0] - 2026-05-19

### Database Schema Changes

- Migration v31.0 updates the `queue_contact_for_segment_recomputation` trigger function on every workspace database to short-circuit when the inserted `contact_timeline` row is itself a segment membership event (`kind IN ('segment.joined', 'segment.left')`).

### Fixes

- **Fix**: `queue_contact_for_segment_recomputation` trigger no longer re-enqueues contacts when the inserted `contact_timeline` event is itself a segment membership change (`segment.joined`/`segment.left`). Removes a self-loop where every membership write re-queued the same contact.
- **Fix**: Recurring tasks dispatched via HTTP now write `timeout_after` in UTC. The column is `TIMESTAMP WITHOUT TIME ZONE` and the scheduler compares it against `time.Now().UTC()`; on non-UTC hosts the local-time value caused the task to appear "still running" for the host's UTC offset. Same fix applied to the broadcast-pause `next_run_after`.
- **Fix**: `GetWorkspaceConnection`'s pool health check now uses an isolated context for `pool.PingContext` instead of the caller's. A caller-context cancellation no longer triggers pool eviction.

## [30.3] - 2026-05-14

- **Fix**: UTM parameters (`utm_source`, `utm_medium`, `utm_campaign`, `utm_content`, `utm_term`) were dropped from tracked links when click tracking was enabled — the encrypted `/r/` redirect token embedded the raw destination URL instead of the UTM-augmented one. The UTM parameters are now preserved in the redirect target.

## [30.2] - 2026-05-13

- **Fix**: SES `4.4.7 Message expired` (retry-exhaustion) now suppresses on the first event, and any recipient that accumulates 5 consecutive soft bounces with no successful delivery in between is also suppressed; `MessageTooLarge`/`ContentRejected`/`AttachmentRejected` never count (#323).
- **Fix**: Email AI Assistant `setEmailTree` tool now declares `items` on its `children` array schema, so OpenAI-compatible providers no longer reject the request with `array schema missing items` (#324). Anthropic was already lenient about this; only OpenAI-compatible endpoints surfaced the error.
- **Improvement**: `/api/templates.compile` now accepts and returns `subject` and `subject_preview`, rendered through the same Liquid engine used at send time. Previously the API only returned `mjml`/`html`, so the console preview drawer rendered the subject in-browser with `liquidjs`, which could diverge from the Go-side `liquidgo` output used by the send pipeline. Any API consumer can now retrieve the rendered subject directly (#329).
- **Deps**: Bumped `liquidjs` to 10.25.7, `postcss` to 8.5.14, `fast-xml-parser` override to ≥5.8.0 (+ new `fast-xml-builder` ≥1.1.7 override), and `github.com/prometheus/prometheus` to v0.311.3.

## [30.1] - 2026-04-27

- **Security**: Bumped `go.opentelemetry.io/otel` to v1.41.0 in `telemetry/go.mod` (CVE-2026-29181).
- **Deps**: Bumped `gomjml` to v0.12.0.

### Breaking Changes

- **SMTP auth with `SMTP_USE_TLS=false`**: When TLS is explicitly disabled, the SMTP client now uses `PLAIN-NOENC` (go-mail's `SMTPAuthPlainNoEnc`) explicitly instead of `SMTPAuthAutoDiscover`. Previously, go-mail's auto-discover refused `PLAIN`/`LOGIN` over an unencrypted connection (only `SCRAM-SHA-*` and `CRAM-MD5` were tried), and `SMTPAuthPlain` itself also refused unencrypted connections at the AUTH step. `PLAIN-NOENC` bypasses both gates while sending the standard `AUTH PLAIN` command on the wire, so any server that advertises `AUTH PLAIN` (e.g. local maddy/Mailpit relays) accepts it. Operators who have set `SMTP_USE_TLS=false` have already accepted plaintext credential transit, so forcing `PLAIN` aligns with their stated intent. **Action**: none if your relay accepts `PLAIN`. If your relay only accepts `SCRAM`/`CRAM-MD5`, you must enable TLS (`SMTP_USE_TLS=true`) — auto-discover continues to apply when TLS is on.

## [30.0] - 2026-04-23

### Breaking Changes

- **Webhooks**: Signatures now conform to the [Standard Webhooks](https://github.com/standard-webhooks/standard-webhooks/blob/main/spec/standard-webhooks.md) specification and match the published verification code in the docs (#318)
  - Stored secrets are now prefixed with `whsec_` and the 32 random bytes after the prefix are base64-decoded before use as the HMAC key (previously the 44-char base64 string was used directly as raw bytes, making the published Python/JS/Go/PHP verification snippets always fail)
  - V30 migration rotates every existing webhook secret to the new format. Subscriptions, URLs, event filters, enabled state, and delivery history are preserved; only the secret value changes
  - **Consumer action required**: copy the new `whsec_…` secret from the console into your environment and update your verification code to the spec-compliant form shown in the docs. Deliveries that fire during the gap will retry automatically once the consumer's secret is updated

### Data migration

- **Timezone**: `Europe/Kiev` is rewritten to the IANA-canonical `Europe/Kyiv` across `workspaces.settings`, `contacts.timezone`, `segments.timezone`, and `broadcasts.schedule.timezone`. Stored `Europe/Kiev` continued to resolve at runtime via Go's tzdata alias, but the console dropdown (which no longer lists the obsolete name) showed an empty selection for affected rows. The `contacts` triggers are briefly disabled around the rename so it does not emit `contact.updated` webhook events or fill `contact_timeline` with rename entries.

### Other changes

- **Task dispatch no longer swallowed by auth proxies (#320, #317)**: The scheduler's internal `POST /api/tasks.execute` client now refuses to follow redirects (`CheckRedirect = http.ErrUseLastResponse`). Previously, an auth-walling reverse proxy (Cloudflare Access, Authelia, oauth2-proxy, Traefik Forward Auth, etc.) sitting in front of the API could respond with a 302 to its login page; Go's default `http.Client` followed the redirect as a GET, the login page returned 200 OK HTML, and the dispatcher logged "dispatched successfully" while the task never ran. The 302 is now surfaced in the non-200 branch (with the `Location` header logged) so the misconfiguration is loud instead of silent. **Operator note**: if your ingress performs an HTTP→HTTPS redirect on the API path, set `$API_ENDPOINT` to the final HTTPS URL — the dispatch client will no longer silently upgrade it.
- **Task scheduler**: Scheduler tick no longer waits on in-flight HTTP dispatches, so one slow recurring task can't delay dispatch of others on the same tick. Stale tasks left in `running` with an expired `timeout_after` are now reclaimed by `MarkAsRunningTx` on a subsequent tick instead of looping on 409 indefinitely (#317).
- **Task dispatch observability**: The scheduler-side "Task execution request dispatched successfully" log now includes the HTTP `status_code`, and `tasks.execute` logs an entry line on the handler side. Diffing the two streams makes any remaining silent-interception failure mode visible.
- **Feature**: Added AWS region `eu-central-2` (Europe, Zurich) to the S3 provider and integrations region selectors (#316).

## [29.5] - 2026-04-20

- **Feature**: Pause, resume, and cancel broadcasts mid-delivery — even after the orchestrator has finished enqueueing — and cancel is now allowed from the Processing state (#303)
- **Contacts**: Added in-table bulk actions (multi-select delete, add to list, remove from list, unsubscribe) with progress modal and "Skipped" tagging for no-op cases (#299)

## [29.4] - 2026-04-15

- **Feature**: Added `SMTP_BRIDGE_TLS` setting (`off` / `starttls` / `implicit`) to let operators run the SMTP bridge behind a TLS-terminating reverse proxy or in implicit-TLS (SMTPS) mode (#314)
- **Feature**: Blog RSS 2.0 and JSON Feed 1.1 syndication — automatic `/feed.xml` and `/feed.json` endpoints per workspace, per-category feeds, conditional GET with ETag, gzip, XSS-sanitized content, autodiscovery `<link>` tags, and admin-configurable feed settings
- **i18n**: Notification center confirmation banner (subscribe/unsubscribe result) is now translated in all supported languages instead of always showing English (#315)
- **Security**: Bumped transitive `github.com/prometheus/prometheus` from v0.35.0 to v0.311.2 to clear Dependabot alert for CVE-2026-40179 (stored XSS in Prometheus web UI; Notifuse only imports `model/value`, so it was not exploitable)

## [29.3] - 2026-04-12

- **Fix**: Double opt-in confirmation link now correctly transitions contacts from Pending to Active instead of resending the confirmation email in a loop (#313)

## [29.2] - 2026-04-08

- **Feature**: Added OpenAI as LLM provider alongside Anthropic — supports any OpenAI-compatible endpoint (OpenRouter, Ollama, vLLM, LiteLLM, Azure, etc.) via custom base URL, with full streaming and tool use support
- **Security**: Updated liquidjs to 10.25.5 in console and vitest to 3.2.4 in notification center to fix 5 Dependabot vulnerabilities
- **Deps**: Updated @vitejs/plugin-react to 5.2.0 in console and notification center
- **Feature**: Added System Settings drawer for root admin to view and edit system configuration from the dashboard
- **Workspace**: Enforce workspace creation limits via `MAX_WORKSPACES` env var (0 = unlimited), with "upgrade your plan" messaging in the console
- **Improvement**: Email open tracking now works independently of click tracking — added Cache-Control headers to prevent proxy caching, encrypted tracking URLs (`/t/`, `/r/`) to avoid pixel blocker detection, and padded tracking pixel (#307)
- **i18n**: Added Polish language support to the notification center

## [29.1] - 2026-04-07

- **Security**: Upgraded Vite to 7.3.2 in console and notification center to fix arbitrary file read via WebSocket (CVE-2026-39363)
- **Fix**: Removed invalid `visibility` attribute from MJML section output that caused template compilation errors (#305)
- **Fix**: Automation now exits when contact is unsubscribed/bounced/complained for marketing emails, while still allowing transactional emails to be sent (#304)
- **Fix**: Social media buttons now link directly to pages by default instead of wrapping URLs in share prompts; added "Share link" toggle to social element settings (#306)

## [29.0] - 2026-04-04

### Breaking Changes

- **Rename**: "SMTP Relay" renamed to "SMTP Bridge" throughout the application
  - Environment variables: `SMTP_RELAY_*` renamed to `SMTP_BRIDGE_*` (old names still accepted for backward compatibility)
  - Database settings keys migrated automatically via V29 migration
  - JSON API: `smtp_relay_*` fields renamed to `smtp_bridge_*` in setup endpoints
  - Frontend routes: `/settings/smtp-relay` changed to `/settings/smtp-bridge`
  - UI labels: "SMTP Relay" changed to "SMTP Bridge"

- **Workspace**: Enforce team member limits via `MAX_USERS` env var (0 = unlimited), with checks on invite, accept invitation, and direct add — API key users are excluded from the count

- **Security**: Fixed SSRF vulnerability in `/api/detect-favicon` endpoint by adding a safe HTTP client with private IP blocking, DNS rebinding protection, scheme validation, and response size limits
- **Security**: Upgraded happy-dom to 20.8.9 in notification center and picomatch to 4.0.4 in console
- **Improvement**: SMTP EHLO hostname now defaults to the from-email domain instead of the SMTP host, improving compatibility with strict providers (#301)
- **Security**: Updated lodash/lodash-es to 4.18.x, brace-expansion to 5.0.5, and yaml to 2.8.3 to fix prototype pollution, code injection, ReDoS, and stack overflow vulnerabilities

## [28.4] - 2026-03-27

- **Security**: Upgraded picomatch to 4.0.4 in notification center
- **Contacts**: Fixed dropdown menu becoming unresponsive after deleting contacts, and pagination state now persists in URL across page refreshes (#294)
- **Templates**: Test emails now load the full contact record, so Liquid variables like `{{ contact.first_name }}` render correctly

## [28.3] - 2026-03-20

- **Security**: Upgraded google.golang.org/grpc to v1.79.3
- **Security**: Upgraded fast-xml-parser to v5.5.8

## [28.2] - 2026-03-17

- **Postmark**: Added configurable Message Stream support, allowing Postmark to be used for both transactional (`outbound`) and broadcast/marketing emails (#289)
- **Broadcasts**: Fixed MJML code mode templates failing with "template missing content" error when sending broadcasts
- **Contacts**: Fixed `/api/contacts.list` rejecting partial email searches with "invalid email format" error. The `email` filter now accepts partial strings for substring matching as intended (#292)

## [28.1] - 2026-03-09

- **Transactional Emails**: Added `subject_preview` override to `email_options`, allowing dynamic email preheader text per API call with Liquid templating support
- **Templates**: Added language selection to "Send Test Email" modal and "Preview Template" drawer, allowing users to preview and test translated email variants
- **Demo**: Demo workspace now includes French and Spanish translations for all 4 email templates, showcasing the multi-language feature
- **Templates**: Downloaded template files now use the template's name as filename instead of a generic name (#286)
- **Email Builder**: Added `mj-liquid` block type for embedding raw MJML+Liquid code in the visual editor, enabling dynamic structural content like for-loops generating columns or conditional sections
- **Security**: Upgraded liquidjs to 10.25.0

## [28.0] - 2026-03-05

- **Templates**: Added option to choose between visual email builder or MJML code editor when creating templates
- **Templates**: Added ability to translate email templates to languages configured in workspace settings
- **Contacts**: Fixed invalid "Blacklisted" status option in change status dropdown, replaced with valid "Bounced" and "Complained" statuses (#285)
- **SMTP**: Added configurable EHLO hostname for SMTP connections. Some SMTP servers reject `EHLO localhost`; users can now set a custom hostname (e.g., their domain) via the `SMTP_EHLO_HOSTNAME` env var, setup wizard, or workspace integration settings. Defaults to the SMTP host value when empty.
- **Transactional Notifications**: Fixed delivery stats (sent, delivered, failed, bounced) always showing 0 by linking messages to their originating notification via a new `transactional_notification_id` column
- **Email Builder**: Fixed `<mj-attributes>` global styles not applying in preview and sent emails (#282)

## [27.4] - 2026-03-01

- **Notification Center**: Fixed browser language auto-save overwriting contact's manually chosen language. Now only auto-detects when contact has no language set.
- **Email Builder**: Fixed missing MJML component defaults (border-radius, borders, background, direction, textAlign) causing styles not to render in the WYSIWYG editor
- **Transactional Emails**: Added `subject` override to `email_options`, allowing dynamic email subject lines per API call with Liquid templating support (#281)

## [27.3] - 2026-02-28

- **Segments**: Added template filter to email activity conditions, allowing segments like "opened template X at least 3 times"
- **SMTP**: Fixed TLS override option not working for system emails (magic codes, invitations, alerts). The "Use TLS" toggle was ignored, causing certificate errors on local SMTP relays (#275)
- **Automations**: Fixed automation emails rendering `{{ notification_center_url }}` and `{{ unsubscribe_url }}` as empty strings by using the shared template data builder (#279)
- **Segments**: Fixed race condition where background task execution could pick up unrelated tasks, causing flaky segment recompute behavior
- **Security**: Upgraded rollup to 4.59.0 and minimatch to 10.2.4

## [27.2] - 2026-02-21

- **Contacts**: Fixed panic (502) when calling `/api/contacts.list` without the `limit` parameter (#264)
- **Security**: Upgraded fast-xml-parser to 5.3.6
- **Email Builder**: Fixed block toolbar not appearing on divider blocks and improved toolbar positioning
- **Setup**: Strip trailing slash from API endpoint to prevent double-slash URLs breaking sign-in (#266)
- **Email Builder**: Fixed Liquid template variables (e.g. `{{ contact.email }}`) not rendering in preview due to `&nbsp;` entities inserted by Tiptap v3 (#267)
- Update Anthropic Sonnet model from `claude-sonnet-4-5-20250929` to `claude-sonnet-4-6`

## [27.1] - 2026-02-14

- **Automations**: Per-email integration override — choose which email provider sends each email node, for IP warming and load distribution (#257)
- Update Anthropic Opus model from `claude-opus-4-5-20251101` to `claude-opus-4-6`
- **Segments**: Allow `count_value=0` in activity conditions to support "never did X" segments (#249)
- **Security**: Upgraded markdown-it to 14.1.1

## [27.0] - 2026-02-07

### New Features

- **Broadcast Data Feeds**: Added external data feed integration for broadcasts, allowing dynamic content injection from external APIs
  - **Global Feed**: Fetch data once before broadcast starts, available to all recipients via `{{ global_feed.* }}` template variable
  - **Per-Recipient Feed**: Fetch personalized data for each recipient via `{{ recipient_feed.* }}` template variable
  - Custom HTTP headers support for API authentication
  - Automatic retry with circuit breaker protection
  - SSRF protection with URL validation (blocks localhost and private IPs)
  - Real-time feed testing from the broadcast editor

### Database Migration

- Added `data_feed` JSONB column to `broadcasts` table (workspace migration)

### Fixes

- **SMTP M365 OAuth2**: Fixed XOAUTH2 authentication to use sender email instead of fixed auth email, resolving SendAs permission errors and incorrect Sent folder placement (#250)
- **File Manager**: Sanitize uploaded filenames by replacing spaces with dashes and lowercasing extensions (#252)
- **Broadcasts**: Fixed custom endpoint URL not propagating to click tracking and open tracking URLs in sent emails (#254)
- **Email Builder**: Fixed text color/background changes not applying when re-selecting already-styled text in the rich text editor
- **Contacts**: Bulk import now processes contacts in batches of 500, fixing crashes on large imports and improving performance

## [26.15] - 2026-01-31

- **Contacts**: Emails are now normalized to lowercase on import to prevent case-sensitivity issues (#231)
- **Security**: Upgraded fast-xml-parser to 5.3.4

## [26.14] - 2026-01-30

- **Email Builder**: Fixed buttons with HTML content like `<strong>` rendering as default "Button" text instead of custom content (#242, [gomjml PR#33](https://github.com/preslavrachev/gomjml/pull/33))

## [26.13] - 2026-01-25

- **Segments**: Added real-time validation when creating segments to detect duplicate IDs before submission (#243)
- **Email Builder**: Fixed clicking image blocks with links navigating away instead of allowing block selection (#239)
- **Email Builder**: Fixed popover buttons overflowing in certain languages by using auto-width with minimum constraint (#240)
- **Amazon SES**: Fixed Notifuse message ID extraction from webhook

## [26.12] - 2026-01-24

- **Transactional Notifications**: Added card-based UI with delivery stats (sent, delivered, failed, bounced) and period selector (7D/30D/60D)
- **Email Builder**: Fixed clicking links in mj-text blocks navigating away instead of allowing text editing
- **Console i18n**: Added internationalization support with translations for English, French, Spanish, German, Catalan, Brazilian Portuguese, Italian, and Japanese
- **File Manager**: Increased actions column width and simplified new folder modal

## [26.11] - 2026-01-24

- **Broadcasts**: Fixed crash on Broadcasts page when `variations` is null instead of empty array (#233)
- **SMTP Email**: Fixed URL corruption in emails where dots were stripped after quoted-printable line breaks by adding proper SMTP dot-stuffing

## [26.10] - 2026-01-23

- **Automations**: Email node template selector now shows all template categories instead of only marketing templates
- **File Manager**: Added warning modal when selecting images larger than 200KB from email editor to prevent slow email loading times
- **SES Email**: Fixed incorrect quoted-printable encoding in raw emails causing Gmail to break rendering for broadcasts with List-Unsubscribe headers or attachments (#230)
- **Email Builder**: Fixed Raw HTML block content not appearing in preview or sent emails (#229)

## [26.9] - 2026-01-21

- **Contacts**: Fixed CSV import not trimming non-breaking spaces (NBSP) from email addresses and string fields (#223)
- **Email Builder**: Fixed MJML export stripping Liquid template syntax like `{{contact.external_id}}` from links (#225)
- **Email Builder**: Preview now shows `[undefined: varName]` debug message when Liquid variables are missing from template data (#226)

## [26.8] - 2026-01-19

- **File Manager**: Added explicit "Select" button in actions column when opened from email editor, replacing row-click selection behavior
- **File Manager**: Fixed files with spaces in filename breaking image delivery by URL-encoding path segments (#209)
- **Email Builder**: Fixed MJML template import failing when content contains HTML tags like `<br>` or entities like `&nbsp;` (#218)
- **Email Builder**: Fixed link editing in text blocks requiring exact text selection to update URL

## [26.7] - 2026-01-18

- **MJML Engine**: Switched from `mjml-go` to `gomjml` v0.10.0 for MJML-to-HTML compilation
- **File Manager**: Fixed drop zone overlay staying active when dragging files out without dropping
- **Contacts**: Added CSV export with support for current page filters and all contact fields

## [26.6] - 2026-01-18

### Improvements

- **Broadcast Progress UX**: Added progress bar with ETA, clearer status badges, and tooltips to show sending progress (#185)
- **File Manager**: Added single file download, bulk delete, and multi-file ZIP download for selected files (#201)
- **File Manager**: Folder navigation now syncs with browser URL, enabling back/forward navigation and deep linking to folders

## [26.5] - 2026-01-18

### New Features

- Added **SMTP OAuth2 authentication** method with support for Microsoft 365 and Gmail SMTP servers (#184)
- Added **Twilio SendGrid email provider** integration (#178)

### Bug Fixes

- Fix resubcribe to private lists in notification center
- Fix "custom CSS" edit when imported MJML templates have missing default attributes
- Fix email editor switch settings (fullWidth, fluidOnMobile) not persisting after page refresh (#206)

## [26.4] - 2026-01-15

### Bug Fixes

- **Supabase Integration**: Fixed "Before User Created" webhook URL mismatch causing HTTP 405 errors (#198)
- **Email Builder Image Width**: Fixed invalid MJML generated when adding images via the editor. The default `width="100%"` is not valid for mj-image (only px values allowed). Images now default to filling container width when no explicit width is set (#196)

## [26.3] - 2026-01-13

### Bug Fixes

- **Email Builder Column Width**: Fixed columns displaying with zero width in WYSIWYG editor, causing text to wrap character-by-character

## [26.2] - 2026-01-13

### Bug Fixes

- **Email Reply-To Header**: Fixed Reply-To address from email templates not being included in automation and broadcast queue emails (#193)

## [26.1] - 2026-01-13

### Bug Fixes

- **Supabase Integration**: Fixed incorrect JSON field mapping for new email address in email_change webhooks. Changed `email_new` to `new_email` to match Supabase Auth API specification.

## [26.0] - 2026-01-12

### Bug Fixes

- **Automation Email Templating**: Fixed `{{ contact.first_name }}` rendering as `&{John false}` instead of `John` in automation emails. Contact data is now properly converted before passing to the Liquid template engine.
- **List Status Values**: Fixed `add_to_list` automation nodes using invalid `subscribed` status instead of `active`
- **Automation Stats**: Fixed automation stats being reset to 0 when updating automation

### Migration

- **v26**: Automatically fixes `subscribed` → `active` in contact_lists, automation nodes, and timeline entries. Recomputes automation stats from actual data.

## [25.1] - 2026-01-11

### Bug Fixes

- **Automation Terminal Delay Nodes**: Fixed bug where contacts at terminal delay nodes (delay node with no next node) were incorrectly marked as "completed" instead of staying "active" while waiting for the delay to expire
  - Contacts now correctly wait at terminal delay nodes until scheduled time, then complete

### Testing Improvements

- Fixed invalid delay node configurations in automation e2e tests (invalid unit "seconds" and duration 0)
- Added `waitForStatsCompleted()` helper for polling-based stats verification to fix test flakiness
- Improved test stability for automation scheduler timing edge cases

## [24.0] - 2026-01-10

### Bug Fixes

- **Automation Enrollment Failure**: Fixed "cannot set path in scalar" error when enrolling contacts in automations where the `stats` field contained a JSONB scalar value instead of an object
  - Migration v24 fixes existing automations by setting `stats = '{}'` where `jsonb_typeof(stats) != 'object'`

## [23.0] - 2026-01-09

### Bug Fixes

- **Automation Triggers Not Firing**: Fixed critical bug where automations with "List / Subscribed" trigger never fired for workspaces created after v18 (#190)
  - Root cause: `init.go` had outdated trigger functions producing generic event kinds (`insert_contact_list`) instead of semantic event kinds (`list.subscribed`)
  - New workspaces only got `InitializeWorkspaceDatabase()` without running migrations, so they never received the v18 trigger updates
  - V23 migration reinstalls correct trigger functions on ALL existing workspaces
  - Updated `init.go` to use semantic event kinds for new workspaces
  - Fixed e2e test that was masking the bug by manually inserting timeline events

### Database Schema Changes

- Migration v23.0 reinstalls three PostgreSQL trigger functions with semantic event naming:
  - `track_contact_list_changes()`: `insert_contact_list` → `list.subscribed`, `list.confirmed`, etc.
  - `track_contact_segment_changes()`: `join_segment` → `segment.joined`, `leave_segment` → `segment.left`
  - `track_contact_changes()`: `insert_contact` → `contact.created`, `update_contact` → `contact.updated`

## [22.6] - 2026-01-06

### Bug Fixes

- **SMTP Multi-line Banner**: Fixed SMTP connections failing with "EHLO rejected with code: 220" error when server sends multi-line 220 greeting banner (RFC 5321 compliant fix for #183)

## [22.5] - 2026-01-06

### Bug Fixes

- **Segment Date Filters**: Fixed date picker sending dates in wrong format (`YYYY-MM-DD HH:mm:ss` instead of ISO8601). Frontend now sends proper RFC3339 format for all segment date filters including contact fields, timeline timeframes, and custom events goal timeframes (fixes #182)

## [22.4] - 2026-01-06

### Bug Fixes

- **Broadcast Emails**: Fixed regression from v21.0 email queue system where system template variables (`{{ unsubscribe_url }}`, `{{ notification_center_url }}`, `{{ broadcast.name }}`, etc.) were not rendering in broadcast emails (fixes #180)
- **Message History**: Fixed regression where template data was empty in message history for queue-based sends

## [22.3] - 2026-01-06

### Bug Fixes

- **Automation Flow Editor**: Fixed stale closure bug causing nodes to disappear when adding children to ListStatusBranch handles (fixes #179)

## [22.2] - 2025-12-31

### Features

- **Programmatic Root Authentication**: New `/api/user.rootSignin` endpoint for CI/CD and automation
  - HMAC-SHA256 signature authentication using existing `SECRET_KEY`
  - 60-second timestamp window to prevent replay attacks
  - Rate limited (5 attempts per 5 minutes)

## [22.1] - 2025-12-29

### Features

- **Email AI Assistant**: AI-powered design assistant for email templates
  - Streaming chat with Anthropic Claude models
  - Tool use for modifying email structure, blocks, and content
  - Server-side web scraping and search for content inspiration
  - Auto-expand tree to selected block for better navigation

### Improvements

- **AI Assistant UX**: Both Email and Blog AI assistants now show a helpful setup prompt when the Anthropic integration is not configured, guiding users to the integration settings
- **Unified AI Assistant codebase**: Refactored Email and Blog AI assistants to share common code, reducing duplication by ~60% and ensuring consistent behavior
- **Consistent AI Assistant styling**: Both assistants now use the same color scheme for a unified experience

## [22.0] - 2025-12-28

### Features

- **Blog AI Assistant**: AI-powered writing assistant for blog posts

  - Streaming chat with Anthropic Claude models (Opus, Sonnet, Haiku)
  - Tool use for updating blog content and metadata directly in editor
  - Server-side web scraping and search via Firecrawl integration
  - Session cost tracking with input/output token breakdown

- **LLM Integration**: Anthropic API support with encrypted API key storage
- **Firecrawl Integration**: Web scraping (`scrape_url`) and search (`search_web`) tools

## [21.0] - 2025-12-23

### Database Schema Changes

- Migration v21.0 introduces the email queue system:
  - `email_queue` table for unified broadcast and automation email delivery
  - Added `enqueued_count` column to `broadcasts` table
  - Migrated broadcast statuses: `sending` → `processing`, `sent` → `processed`

### Features

- **Email Queue System**: Centralized queue for all outbound marketing emails

  - Unified delivery for broadcasts and automations
  - Priority-based processing with retry logic
  - Per-integration rate limiting
  - Background worker with graceful shutdown

- **Automation Performance**: Single-tick execution optimization

  - Process multiple nodes per scheduler tick until delay or completion
  - 10-node safety limit per tick prevents runaway loops
  - State persisted after each node for crash recovery

- **Automation Timeline Events**: Track contact journey lifecycle
  - `automation.start` event on enrollment
  - `automation.end` event on completion/exit/failure

### Breaking Changes

- Broadcast statuses renamed: `sending` → `processing`, `sent` → `processed`

## [20.0] - 2025-12-21

### Database Schema Changes

- Migration v20.0 introduces the automations system with 4 new workspace tables:
  - `automations` - Workflow definitions with trigger config, nodes, and statistics
  - `contact_automations` - Tracks each contact's journey through automations
  - `automation_node_executions` - Audit log of node executions for debugging
  - `automation_trigger_log` - Trigger event logging

### Features

- **Marketing Automations**: Visual workflow builder for automated contact journeys

  - Event-driven triggers from contact timeline (contact, list, segment, email, custom events)
  - Trigger frequency control: `once` (first occurrence) or `every_time`
  - Conditional triggers using segment filter conditions
  - Field-specific triggers for contact updates (e.g., trigger only when `custom_string_1` changes)

- **Automation Node Types**:

  - **Trigger**: Entry point based on timeline events with configurable conditions
  - **Delay**: Pause workflow for minutes, hours, or days
  - **Email**: Send templated emails using workspace email provider with tracking
  - **Branch**: Conditional branching with multiple paths based on segment conditions
  - **Filter**: Pass/fail routing based on contact attributes
  - **Add to List**: Subscribe contacts to additional lists
  - **Remove from List**: Unsubscribe contacts from lists
  - **A/B Test**: Deterministic variant selection using FNV-32a hashing for consistent splits
  - **Webhook**: POST contact data to external URLs with authorization headers

- **Visual Flow Editor**: Drag-and-drop canvas for designing automation workflows

  - Node positioning with visual connections
  - Type-specific configuration panels
  - Real-time validation

- **Automation Lifecycle Management**:

  - Draft mode for building and testing
  - Activate to go live (creates PostgreSQL triggers)
  - Pause to stop new enrollments while preserving in-progress journeys
  - Soft-delete with recovery capability

- **Contact Journey Tracking**:

  - Full audit trail of node executions with timestamps and duration
  - Contact status tracking (active, completed, exited, failed)
  - Exit reasons for debugging
  - Node execution output logging

- **Execution Engine**:

  - Background scheduler polling every 10 seconds
  - Batch processing (50 contacts per batch)
  - Round-robin workload distribution across workspaces
  - Retry logic with exponential backoff (max 5 retries)
  - Graceful shutdown handling

- **Statistics Dashboard**:

  - Enrolled contacts count
  - Completed journeys
  - Exited contacts (with reasons)
  - Failed executions

- **API Endpoints** (`/api/automations.*`):
  - `create`, `get`, `list`, `update`, `delete`
  - `activate`, `pause` for lifecycle management
  - `nodeExecutions` for contact journey audit trail

## [19.6] - 2025-12-19

- Fix: SMTP integration now works with strict SMTP servers (#172)
  - Replaced go-mail SMTP client with raw SMTP command implementation
  - MAIL FROM command no longer includes BODY=8BITMIME or SMTPUTF8 extensions that caused "501 5.5.4 Syntax error in parameters" errors
  - Message composition (MIME, headers, attachments) still handled by go-mail

## [19.5] - 2025-12-16

- Fix: Task completion now saves final state to prevent stale progress display in UI (#157)
- Fix: Prevent concurrent task execution race condition that could cause duplicate broadcast emails
- Fix: Unsubscribes via notification center link are now tracked in broadcast statistics (#165)
- Fix: Email builder now respects column width attributes in section blocks
- Fix: Contact bulk import now handles duplicate emails in a single batch (#167)
- Fix: Image alt text now supports Liquid template variables (#168)

## [19.4] - 2025-12-12

- Fix: Broadcast recipient count mismatch - `CountContactsForBroadcast` now filters soft-deleted lists consistently with `GetContactsForBroadcast`
- Fix: Contact list pagination now uses nanosecond precision timestamps to prevent skipping contacts created within the same second (#159)
- Fix: Broadcast delivery now uses deterministic ordering (`created_at ASC, email ASC`) to prevent skipping contacts with identical timestamps during bulk imports (#157)
- Enhancement: SES configuration set is now optional for transactional emails
- Fix: `mailto:` links are no longer tracked (prevents broken email client links)

## [19.3] - 2025-12-09

- Fix SES non-ASCII characters in email local part (e.g., `Añejandramendo@gmail.com`) now encoded with RFC 2047

## [19.2] - 2025-12-04

- fix update contact form
- fix non-ASCII characters in SES
- fix team table overflow when email is too long (#149)
- add TLS switch to setup wizard SMTP settings

## [19.1] - 2025-12-02

- Enhancement: Added `full_name` field to the Add Contact drawer

## [19.0] - 2025-12-01

### Features

- **Outgoing Webhooks**: Subscribe to workspace events and receive HTTP notifications
  - CRUD API for webhook subscriptions (`/api/webhookSubscriptions.*`)
  - Event types: `contact.*`, `email.*`, `list.*`, `segment.*`, `custom_event.*`
  - HMAC-SHA256 signature verification (Standard Webhooks spec)
  - Automatic retries with exponential backoff (up to 10 attempts over 24h)
  - Custom event filters for fine-grained subscription control
  - Test webhook endpoint for integration debugging
  - Delivery logs with 7-day retention
- **Contact `full_name` field**: Native field for systems without separate first/last names

### Bug Fixes

- Fixed timeline timestamps showing incorrect times (now uses `CURRENT_TIMESTAMP` in triggers)
- Fixed JSON field filters with number/time values failing validation (#140)
- Fixed contact scan error on migrated databases due to column ordering mismatch (replaced `SELECT *` with explicit column list)

### Breaking Changes

- Renamed `webhook_events` table to `inbound_webhook_events` to distinguish from outgoing webhooks

## [18.3] - 2025-11-30

- Fix: SEO settings not being persisted when creating a new blog post
- Enhancement: Featured image thumbnail now displays in the Title column with a popover for full-size preview in the blog posts list

## [18.2] - 2025-11-29

### Changes

- **API Endpoints**: Renamed custom events endpoints from singular to plural for consistency
  - `POST /api/customEvent.upsert` → `POST /api/customEvents.upsert`
  - `POST /api/customEvent.import` → `POST /api/customEvents.import`
  - `GET /api/customEvent.get` → `GET /api/customEvents.get`
  - `GET /api/customEvent.list` → `GET /api/customEvents.list`

## [18.1] - 2025-11-29

### Enhancements

- **File Manager**: Added support for modern image formats (WebP, AVIF, JPEG XL)
  - `.webp` files now display with proper image previews
  - `.avif` files now display with proper image previews
  - `.jxl` (JPEG XL) files now display with proper image previews

## [18.0] - 2025-11-29

### Database Schema Changes

- Migration v18.0 introduces custom events tracking system
- Removed deprecated contact fields: `lifetime_value`, `orders_count`, `last_order_at`
- Renamed contact timeline event kinds to semantic dotted format:
  - Contact: `insert_contact` → `contact.created`, `update_contact` → `contact.updated`
  - Lists: `insert_contact_list` → `list.subscribed`/`list.pending`, status changes → `list.confirmed`/`list.resubscribed`/`list.unsubscribed`/`list.bounced`/`list.complained`
  - Segments: `join_segment` → `segment.joined`, `leave_segment` → `segment.left`
- Added `custom_events` table for tracking user behavior and goals
- Added computed fields in segmentation engine for custom events goal aggregations

### Features

- **Custom Events API**: Track user behavior and conversion goals

  - `POST /api/customEvents.upsert` - Create or update a single event
  - `POST /api/customEvents.import` - Batch import up to 50 events
  - `GET /api/customEvents.get` - Retrieve event by workspace, event name, and external ID
  - `GET /api/customEvents.list` - List events by email or event name
  - Goal tracking with types: `purchase`, `subscription`, `lead`, `signup`, `booking`, `trial`, `other`
  - Soft-delete support via `deleted_at` field

- **Segmentation with Custom Events Goals**: Build segments based on goal aggregations
  ```json
  {
    "source": "custom_events_goals",
    "custom_events_goal": {
      "goal_type": "purchase",
      "aggregate_operator": "sum",
      "operator": "gte",
      "value": 500,
      "timeframe_operator": "in_the_last_days",
      "timeframe_values": ["30"]
    }
  }
  ```
  - Aggregate operators: `sum`, `count`, `avg`, `min`, `max`
  - Timeframe operators: `anytime`, `in_the_last_days`, `in_date_range`, `before_date`, `after_date`

### Breaking Changes

- Removed `lifetime_value`, `orders_count`, `last_order_at` from Contact model
- Segments using deprecated contact fields will be deleted during migration
- Contact timeline event kinds renamed (existing data migrated automatically)
- Segment tree `TreeNodeLeaf.table` field renamed to `source` (existing segments migrated automatically)

## [17.4] - 2025-11-28

- Enhancement: The File Manager now supports S3-compatible storage providers with path-style bucket endpoint.

## [17.3] - 2025-11-27

- New feature: Blog posts can now be scheduled for publication at past or future dates, allowing you to plan posts in advance or import posts with their original publication dates.

## [17.2] - 2025-11-27

- Fix: retrieve broadcasts list when `pause_reason` or `winning_template` is null to avoid SQL errors
- Fix: blog cache is cleared when updating mailing lists to ensure subscription forms work correctly
- Enahncement: blog theme shows a helpful error message when no public lists are configured for newsletter subscription forms

## [17.1] - 2025-11-27

- Fix: Invitation links now correctly point to `/console/accept-invitation` instead of `/accept-invitation` to match the new console path

## [17.0] - 2025-11-26

### Database Schema Changes

- Migration v17.0 introduces blog feature support

### Features

- **Blog Feature**: Full-featured blogging system with advanced templating capabilities

  - Notion-like blog post editor for intuitive content creation
  - Full control over templating using Liquid syntax for dynamic content
  - The blog is served at the root path `/` of the custom domain configured in the workspace settings when it's enabled

- **Segmentation Engine JSON Support**: Enhanced contact segmentation with JSON attribute matching
  - Support for matching contact `custom_json_x` attributes in segmentation rules
  - Advanced filtering capabilities for complex contact data structures
  - Improved targeting precision for email campaigns and contact management

### Enhancements

- **Template Permission Updates**: Custom email blocks now use template write permissions instead of workspace write permissions for better security granularity
- **Auto-unsubscribe Enhancement**: Notification center now automatically processes unsubscribe actions when the unsubscribe link loads, improving user experience

### Breaking Changes

- The console UI is now serverd at `/console` instead of `/` to avoid conflicts with the new blog feature. When the blog is disabled the `/` path will redirect to `/console`.
- Permission system updated: saving custom email blocks requires `templates:write` permission instead of `workspace:write`

## [16.3] - 2025-11-15

### Fixes

- Fix: Replace hardcoded SMTP PLAIN auth with auto-discover to support Azure Communication Email and other providers requiring LOGIN authentication

## [16.2] - 2025-11-14

### Fixes

- Fix: Setup wizard redirection loop when API_ENDPOINT differs from actual console host name
- Add `/healthz` endpoint for container health checks that pings the database

## [16.1] - 2025-11-06

### Features

- **SMTP Relay for Transactional Emails**: Built-in SMTP relay server for sending transactional emails via standard SMTP clients
  - Send transactional emails using SMTP protocol instead of HTTP API calls
  - Useful for integrating legacy systems and standard email libraries
  - TLS encryption support on port 587 with STARTTLS
  - Authentication using workspace API credentials
  - Email body contains JSON payload matching Transactional API format
  - Configuration via environment variables: `SMTP_RELAY_ENABLED`, `SMTP_RELAY_PORT`, `SMTP_RELAY_DOMAIN`, `SMTP_RELAY_TLS_CERT_BASE64`, `SMTP_RELAY_TLS_KEY_BASE64`

## [16.0] - 2025-11-03

### Database Schema Changes

- Added `integration_id` column to `transactional_notifications` and `templates` tables for integration-managed resources

### Security

- **Message Data Encryption**: Template data variables are now encrypted at rest in the database
  - Message history `message_data.data` field is encrypted using AES-256-GCM with workspace secret key
  - Only new messages are encrypted (no migration of existing data)
  - Automatic encryption on message creation and decryption on retrieval
  - Backward compatible: unencrypted messages from before this version can still be read
  - Metadata remains unencrypted for query performance
  - Protects sensitive data like tokens, API keys, and personal information in template variables

### Features

- **Supabase Integration**: Connect Supabase Auth with Notifuse
  - Auth Email Hook: Send branded authentication emails (signup, magic link, password recovery, email change, reauthentication)
  - Before User Created Hook: Automatically sync new Supabase users to Notifuse contacts
  - Auto-generated email templates for all Supabase auth events with proper Liquid variables
  - HMAC-SHA256 webhook signature verification for security
  - Optional automatic list subscription and disposable email rejection
  - Field mapping: Supabase `user_metadata` to configurable Notifuse custom JSON field
- Integration-managed templates and transactional notifications cannot be deleted (but can be edited)

## [15.0] - 2025-11-01

### 🔒 SECURITY UPGRADE: PASETO → JWT + Enhanced Authentication Security

This is a **major security release** that migrates the authentication system from PASETO to JWT (HS256) and implements comprehensive security improvements.

### ⚠️ BREAKING CHANGES

**Migration Requirements:**

- **REQUIRED**: Set `SECRET_KEY` environment variable before upgrading
  - **CRITICAL FOR EXISTING DEPLOYMENTS**:
    - If you already have `SECRET_KEY` set: **Keep it unchanged** (do not generate a new one)
    - If migrating from PASETO: Use your existing PASETO key: `export SECRET_KEY="$PASETO_PRIVATE_KEY"`
  - **For new installations only**: Generate new key: `export SECRET_KEY=$(openssl rand -base64 32)`
- Server will automatically restart after migration to reload JWT configuration

**🚨 CRITICAL WARNING**:

- **DO NOT change your existing SECRET_KEY** - it encrypts all workspace integration secrets (email provider API keys, SMTP passwords, etc.)
- Changing SECRET_KEY will:
  - ❌ Make all encrypted integration secrets unreadable (permanent data loss)
  - ❌ Break all email sending (SparkPost, Mailjet, Mailgun, SMTP credentials lost)
  - ❌ Invalidate all JWT tokens and user sessions
- **Only generate a new SECRET_KEY for fresh installations with no existing data**

**What Gets Invalidated (During PASETO → JWT Migration):**

- ✗ All user sessions (users must log in again - PASETO tokens → JWT tokens)
- ✗ All API keys (must be regenerated - PASETO format → JWT format)
- ✗ All pending workspace invitations (invitation tokens were PASETO-signed)
- ✗ All active magic codes (migrating from plain-text → HMAC-SHA256 hashes)

**Why:** PASETO tokens are incompatible with JWT verification. Clean migration ensures no security gaps.

**Important Notes:**

- If you're already using JWT (not migrating from PASETO), and you keep your existing `SECRET_KEY`, your existing sessions remain valid.
- The `SECRET_KEY` is also used to encrypt workspace integration secrets (API keys, SMTP credentials). **Never change it on existing deployments** or you'll lose access to all encrypted credentials permanently.

### Security Improvements

#### 1. **JWT Authentication (HS256)**

- Migrated from PASETO to industry-standard JWT with HMAC-SHA256 signing
- **Simplified setup**: Uses symmetric key (`SECRET_KEY`) instead of PASETO's asymmetric key pair
  - No need to generate and manage separate public/private keys
  - Single `SECRET_KEY` environment variable for all cryptographic operations
  - Easier deployment and configuration management
- Algorithm confusion attack prevention (strict HMAC validation)
- Comprehensive token validation (signature, expiration, claims)
- Compatible with standard JWT libraries and tools

#### 2. **HMAC-Protected Magic Codes**

- Magic codes now stored as HMAC-SHA256 hashes (no plain text in database)
- Database compromise cannot reveal authentication codes
- Constant-time comparison prevents timing attacks
- Migration clears all existing plain-text codes

#### 3. **Server-Side Logout**

- New `/api/user.logout` endpoint (POST, requires authentication)
- Deletes ALL sessions for the authenticated user from database
- Tokens become immediately invalid after logout
- Protected endpoints now verify session exists in database
- Returns 401 Unauthorized if session has been deleted
- Frontend integration with graceful error handling

#### 4. **Rate Limiting for Authentication Endpoints**

- Protection against brute force attacks and email bombing
- In-memory rate limiter with sliding window algorithm
- Sign-in endpoint: 5 attempts per 5 minutes per email address
- Verify code endpoint: 5 attempts per 5 minutes per email address
- Rate limiter automatically resets on successful authentication
- Thread-safe concurrent access with automatic cleanup
- Independent rate limits per user and per endpoint
- Prevents magic code brute force attacks (blocks 99%+ of attempts)

### Features

- Enhanced session verification in `GetCurrentUser` endpoint
- Added `DeleteAllSessionsByUserID` method to user repository
- Added `Logout` method to user service interface
- Frontend `AuthContext` now calls backend logout before clearing local storage
- Migration automatically cleans up incompatible authentication artifacts

### Testing

- New integration tests for logout functionality (`tests/integration/user_logout_test.go`)
- New integration tests for rate limiter (`tests/integration/rate_limiter_test.go`)
- Unit tests for rate limiter with race detection
- Fixed race condition in concurrent rate limiter test (atomic operations)
- All tests pass with `-race` flag enabled

### Documentation

- Updated security audit document (`SECURITY_AUDIT_JWT_SESSIONS.md`)
- Changed "No Server-Side Logout" from 🔴 CRITICAL to ✅ IMPLEMENTED
- Changed "Brute Force Risk" from MEDIUM to LOW
- Added detailed implementation notes and testing coverage
- Comprehensive migration guide in v15 migration file

### Post-Migration Actions Required

1. **Users**: Log in again with email/password (or magic code)
2. **API Key Holders**: Regenerate API keys in Settings → API Keys
3. **Integrations**: Update all API integrations with new keys
4. **Workspace Admins**: Resend pending invitations via Settings → Members → Invitations

### Migration Notes

- Migration v15 is idempotent and safe to run multiple times
- Estimated migration time: < 1 second
- Server automatically restarts after migration
- Migration validates `SECRET_KEY` environment variable before proceeding
- Comprehensive migration summary displayed in console

## [14.1] - 2025-11-01

### Features

- **Bulk Contact Import**: New `/api/contacts.import` endpoint for efficiently importing large numbers of contacts
  - Creates or updates multiple contacts in a single batch operation using PostgreSQL bulk upsert
  - Returns individual operation results (created/updated/error) for each contact
  - Optional bulk subscription to lists via `subscribe_to_lists` parameter
  - Significantly faster than individual upsert operations for large imports
  - Batch size of 100 contacts processed at a time in the UI
  - Supports partial success - some contacts can succeed while others fail validation

## [14.0] - 2025-10-31

### Database Schema Changes

- Added `channel_options` JSONB column to `message_history` table to store email/SMS/push delivery options (CC, BCC, FromName, ReplyTo...)

### Features

- **Internal Task Scheduler**: Tasks now execute automatically every 30 seconds
  - No external cron job required
  - Configurable via `TASK_SCHEDULER_ENABLED`, `TASK_SCHEDULER_INTERVAL`, `TASK_SCHEDULER_MAX_TASKS`
  - Starts automatically with the app, stops gracefully on shutdown
  - Faster task processing (30s vs 60s minimum with external cron)
- **Privacy Settings**: New optional configuration for telemetry and update checks
  - `TELEMETRY` environment variable (optional) - Send anonymous usage statistics
  - `CHECK_FOR_UPDATES` environment variable (optional) - Check for new versions
  - Both can be configured via setup wizard if not set as environment variables
  - For existing installations: migration v14 sets both to `true` by default (respects env vars if set)
  - Environment variables always take precedence over database settings
- Message history now stores email delivery options:
  - CC (carbon copy recipients)
  - BCC (blind carbon copy recipients)
  - FromName (sender display name override)
  - ReplyTo (reply-to address override)
- Message preview drawer displays email delivery options when present
- Only stores email options in this version (SMS/push to be added later)
- Modernized Docker Compose to use current standards: renamed `docker-compose.yml` to `compose.yaml`, removed deprecated `version` field, updated commands to use `docker compose` plugin syntax, and improved `.env` file integration

### UI Changes

- Removed cron setup instructions from setup wizard
- Removed cron status warning banner from workspace layout
- Simpler onboarding experience - no manual cron configuration needed
- Added preview mode to notification center
- **Setup Wizard Improvements**:
  - Added newsletter subscription option
  - PASETO keys configuration moved to collapsible "Advanced Settings" section
  - Added "Privacy Settings" section for telemetry and update check configuration
  - Improved restart handling: displays setup completion screen immediately while server restarts
  - User can review generated keys before manually redirecting to signin

### Deprecated (kept for backward compatibility)

- `/api/cron` HTTP endpoint (internal scheduler is now primary)
- `/api/cron.status` HTTP endpoint (still functional but not advertised)

### Fixes

- Fix: SMTP now supports unauthenticated/anonymous connections (e.g., local mail relays on port 25)
- Fix: Docker images now built with CGO disabled to prevent SIGILL crashes on older CPUs
- Fix: Decode HTML entities in URL attributes to ensure links with query parameters work correctly in MJML-compiled emails
- Fix: Normalize browser timezone names to canonical IANA format to prevent timezone mismatch errors
- Fix: Broadcast pause also pauses the associated task

### Migration Notes

- Added `ShouldRestartServer()` method to migration interface
- Migrations can now trigger automatic server restart when config reload is needed
- Existing messages will have `channel_options = NULL` (no backfill)
- Migration v14 adds default telemetry and update check settings for existing installations (both default to `true`)
- Migration is idempotent and safe to run multiple times
- Estimated migration time: < 1 second per workspace
- Server will automatically restart after migration to reload all configuration settings

## [13.7] - 2025-10-25

- New feature: transactional email API now supports `from_name` parameter to override the default sender name

## [13.6] - 2025-10-24

- Upgrade github.com/wneessen/go-mail from v0.7.1 to v0.7.2

## [13.5] - 2025-10-23

- Fix: SMTP transport now supports multiple CC and BCC recipients

## [13.4] - 2025-10-22

- Fix: segment filters now support multiple values for contains/not_contains operators
- Multiple values are combined with OR logic as indicated in the UI

## [13.3] - 2025-10-11

- Fix: custom field labels now display consistently in contacts table column headers and JSON viewer popups
- Contacts table columns now use custom field labels from workspace settings instead of generic defaults
- JSON custom fields now show custom labels in their popover titles

## [13.2] - 2025-10-10

- Add new filters to message history: filter by message ID, external ID, and list ID
- List ID filter supports searching messages sent to a specific list
- New feature: customize display names for contact custom fields in workspace settings

## [13.1] - 2025-10-09

- Fix SMTP form default `use_tls` not being included in form submissions

## [13.0] - 2025-10-09

- New feature: segmentation engine now supports relative dates (e.g., "in the last 30 days")
- Segments containing relative dates are automatically refreshed every day at 5am in the segment timezone
- Fix critical regression introduced in v11 that blocked broadcast sending

## [12.0] - 2025-10-08

- Move rate limit configuration from broadcast audience settings to email integration settings
- Rate limit is now a required field on email integrations (default: 25 emails/minute)
- Simplifies broadcast configuration and centralizes rate limiting at the integration level
- Migration v12 automatically sets default rate limit on all existing email integrations

## [11.0] - 2025-10-08

- New feature: setup wizard for initial configuration
- Many environment variables are now optional and can be configured through the setup wizard: `ROOT_EMAIL`, `API_ENDPOINT`, `PASETO_PRIVATE_KEY`, `PASETO_PUBLIC_KEY`, `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM_EMAIL`, `SMTP_FROM_NAME`
- Database environment variables remain required: `DB_HOST`, `DB_PORT`, `DB_USER`, `DB_PASSWORD`
- `SECRET_KEY` remains required (or `PASETO_PRIVATE_KEY` as backward compatibility fallback) to encrypt sensitive data in the database
- Configuration can be provided through setup wizard on first install and stored securely in database
- PASETO keys can be generated automatically and shown at the end of the setup wizard
- Environment variables always override database settings when present

## [10.0] - 2025-10-07

- New feature: automatic contact list status updates on bounce and complaint events
- Add `list_ids` TEXT[] column to `message_history` table to track which lists a message was sent to
- Add database trigger to automatically update `contact_lists` status to 'bounced' or 'complained' when hard bounces or complaints occur
- Distinguish between hard bounces (permanent failures) and soft bounces (temporary failures) - only hard bounces affect contact status
- Status hierarchy: complained > bounced > other statuses
- Backfill historical broadcast messages with list associations
- Render broadcast name in message logs
- escape special characters in MJML import/export

## [9.0] - 2025-10-06

- New feature: email attachments support for transactional emails
- Add `message_attachments` table for deduplication and storage of attachment content
- Add `attachments` JSONB column to `message_history` table
- Support for attachments across all ESP integrations (SMTP, SES, SparkPost, Postmark, Mailgun, Mailjet)
- Maximum 20 attachments per email, 3MB per file, 10MB total

## [8.0] - 2025-10-04

- New feature: real-time contact segmentation engine
- Add `db_created_at` and `db_updated_at` fields to contacts table for accurate database tracking
- Add `kind` field to contact timeline for granular event types (e.g., open_email, click_email)
- Make `created_at` and `updated_at` optional with database defaults to support historical data imports
- Ensure all timestamps stored in UTC timezone

## [7.1] - 2025-10-04

- Fix panic when broadcast rate limit is set to less than 60 emails per minute
- Improve rate limiting calculation to properly handle low rate limits

## [7.0] - 2025-10-02

- New feature: contact events timeline (messages, webhook events, profile mutations etc...). It's the backbone of the upcoming automations feature.

## [6.11] - 2025-09-30

- Implement per-broadcast rate limiting functionality
- Add support for broadcast-specific rate limits that override system defaults
- Make rate limit field required in broadcast form with default value of 25 emails/minute
- Add comprehensive test coverage for per-broadcast rate limiting

## [6.10] - 2025-09-29

- Upgrade github.com/wneessen/go-mail from v0.6.2 to v0.7.1

## [6.9] - 2025-09-28

- Add cron status monitoring endpoint `/api/cron.status`
- Add SettingRepository for managing application settings
- Add automatic cron health checking in frontend console
- Add visual banner with setup instructions when cron is not running
- Update TaskService to track last cron execution timestamp

## [6.8] - 2025-09-24

- Fix scheduled broadcast time handling to use string format instead of time.Time
- Remove broadcast service dependency from task service tests
- Update ParseScheduledDateTime tests to match implementation behavior

## [6.7] - 2025-09-19

- Add new workspace dashboard

## [6.6] - 2025-09-12

- Bulk update contacts functionality to console

## [6.5] - 2025-09-10

- Add delete contact functionality to console
- Redact email addresses in message history and webhook events when deleting a contact

## [6.4] - 2025-09-10

- Add test email functionality to broadcast variations
- Fix permissions for test emails to require read template and write contact permissions

## [6.3] - 2025-09-08

- Fix set permissions on root user
- Force all permissions to owners

## [6.2] - 2025-09-08

- Fix circuit breaker error message in broadcast pause reason
- Simplify broadcast circuit breaker notification email

## [6.1] - 2025-09-07

- hide menu items in console when user doesn't have access to the resource
- disabled create/update buttons in console when user doesn't have write permissions

## [6.0] - 2025-09-07

- Add permissions with roles per workspace

## [5.0] - 2025-09-06

- Add pause_reason column to the broadcasts table to store the reason for broadcast pause
- Pause broadcasts when circuit breaker is triggered
- Add system notification service to email circuit breaker events

## [4.0] - 2025-09-06

- Add migrations to the system and workspace databases
- Add permissions column to the user_workspaces table for future permission management
- Add UI previsions about broadcast rate limit per hour/day

## [3.14] - 2025-09-05

- Fix VARCHAR(255) constraint for status_info in message_history table

## [3.13] - 2025-09-03

- Fix z-index for file manager in template editor
- Improve broadcast UI with remaining test time, refresh button, and variations stats
- Improve transactional email API command modal with more examples and better documentation

## [3.12] - 2025-09-02

### Security

- Only root user can create new workspaces
- Added server-side validation to restrict workspace creation to the user specified in `ROOT_EMAIL` environment variable
- Create workspace UI elements are now hidden for non-root users in the console interface

## [v3.11] - 2025-09-01

### Fixed

- Hide deleted list in notification center when user has subscribed

## [v3.10] - 2025-09-01

### Added

- View a resend member invitations
- Access template test data in "Send test template" transactional email

## [v3.9] - 2025-08-31

### Added

- Mailgun integration now supports broadcast campaigns and newsletters, in addition to transactional emails

## [v3.8] - 2025-08-30

### Fixed

- Fixed issue: accept invitation

## [v3.7] - 2025-08-28

### Added

- New feature: custom endpoint URL in workspace settings to customize the tracking links and notification center URLs

## [v3.6] - 2025-08-28

### Fixed

- MJML raw-block is now editable

## [v3.5] - 2025-08-28

### Changed

- Dates format is only English

## [v3.4] - 2025-08-27

### Changed

- Anonymous users can't signin anymore, they need to be invited to a workspace

## [v3.3] - 2025-08-27

### Deprecated

- The SECRET_KEY env var is now deprecated, and uses the PASETO_PRIVATE_KEY value to simplify deployments

## [v3.2] - 2025-08-27

### Added

- Install Notifuse quickly for non-production workload using a Docker compose that embeds Postgres

## [v3.1] - 2025-08-25

### Added

- Launch of the new Notifuse V3
