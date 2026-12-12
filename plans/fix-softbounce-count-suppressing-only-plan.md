# Fix: the soft-bounce count counts only suppressing soft verdicts

Codex review of #35: `CountConsecutiveSoftBounces` counts every stored bounce event of an
address since its last delivery, including the hard sender-side and content rejections the
classifier (`internal/domain/bounce_reason.go`) deliberately marks non-suppressing. With the
default rule (five soft bounces over 30 days), three content rejections followed by two
genuine soft bounces suppressed a valid address.

## Rule chosen

A stored bounce counts toward the suppression threshold only when its class suppresses the
contact (`BounceCountsTowardSuppression` of the stored reason — the same text the ingest
classified). A sender-side or content rejection neither counts **nor breaks the streak**: the
count's "consecutive" stays "since the last successful delivery", the only reset a player's
address knows. Deferral carriers (`err_will_retry`) likewise do not count. A suppressing hard
bounce counted before and still counts, harmlessly — it suppresses outright on arrival
through `MarkEmailsAsBounced`.

## Changes

| Implementation file | Test file(s) | What the tests pin |
| --- | --- | --- |
| `internal/domain/bounce_reason.go` — `BounceCountsTowardSuppression`, `InboundWebhookEvent.BounceStoredReason` | `internal/domain/bounce_reason_test.go` — `TestBounceCountsTowardSuppression`, `TestBounceStoredReason_MatchesTheMessage` | recipient-side/unknown reasons count; sender-side, content and deferral reasons do not; the event's reason text is the text the message stores |
| `internal/repository/inbound_webhook_event_postgres.go` — per-event SQL (recipient_email, bounce_type, bounce_category, bounce_diagnostic), the count summed in Go through the classifier | `internal/repository/inbound_webhook_event_postgres_test.go` — row-shape updates, `TestCountConsecutiveSoftBounces_CountsOnlySuppressingBounces` | the query still joins on the email sent to the address and keeps the message-level exclusion; mixed rows of content/sender-side rejections and soft bounces count only the soft bounces |
| `internal/domain/inbound_webhook_event.go` — interface doc comment only | — | — |
| `tests/integration/soft_bounce_count_test.go` — new | `tests/integration` PG17 suite, `TestSoftBounceCount_CountsSuppressingBouncesOnly` | 3 content rejects + 2 soft → not suppressed; 3 sender-side rejects + 2 soft → not suppressed; 5 genuine soft → suppressed (unchanged); 4 soft + 1 content reject + 1 soft → suppressed (the streak runs through the rejection). Fails on the pre-fix code (counts 5, suppressed) |

No migration: no schema change, the reason text is already stored on the events.

## Final step

Run the layers and the named suites:

- `go test ./internal/...`
- `INTEGRATION_TESTS=true go test -tags integration,licdev ./tests/integration/ -run 'TestSoftBounceCount_CountsSuppressingBouncesOnly|TestCountConsecutiveSoftBounces_HonoursTheRuleWindow|TestMessageStatus_BounceSuppressionIsTheWritersSay|TestEmailSuppressionWritersAgree|TestAutomationSenderRejectRetry|TestAutomationContentRejectRetry'`
