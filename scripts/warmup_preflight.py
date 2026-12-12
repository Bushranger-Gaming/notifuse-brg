#!/usr/bin/env python3
"""The check before a sender domain's warm-up is switched on, and after every release that touches it.

The warm-up judges a day by what the providers reported (the workspace's delivery events). A domain
nobody reports on is held for ever, so this fails (exit 1) when a domain that sent mail in the last
three days has no delivery event, or none about its mail of the last day.

    NOTIFUSE_API_KEY=... python3 scripts/warmup_preflight.py https://crm.example.com <workspace_id> [domain ...]

With no domain named it checks every domain whose warm-up is on. It prints counts only, never an
address. It cannot see whether deferrals are passed on when there are none: compare the column
"deferred" with the provider's own count of the same days.
"""
import datetime as dt
import json
import os
import sys
import urllib.parse
import urllib.request

LATEST = dt.timedelta(hours=24)   # a provider's slowest report came after 6.7 hours


def moment(text):
    return dt.datetime.fromisoformat(text[:19] + "+00:00")


def check(view):
    """(ok, what is wrong) for one entry of senderDomains.list."""
    seen = view.get("feedback")
    if seen is None:
        return False, "the server could not read the delivery events"
    if not seen["sent"]:
        return True, "sent nothing in three days: nothing to check yet"
    if view.get("feedback_missing"):
        return False, "sent mail and not one delivery event arrived"
    if view.get("feedback_source") == "message_history":
        return True, "read from our own failed sends (message_history), as someone chose"
    if not seen["reported"]:
        return False, "read from %s, which nothing fills" % view.get("feedback_source")
    sent, told = moment(seen["last_sent_at"]), moment(seen["last_event_at"])
    if sent - told > LATEST:
        return False, "delivery events stopped on %s, mail went out until %s" % tuple(
            at.strftime("%d %b %H:%M UTC") for at in (told, sent))
    return True, "ok"


def main(argv):
    if len(argv) < 3 or not os.environ.get("NOTIFUSE_API_KEY"):
        print(__doc__, file=sys.stderr)
        return 2
    base, workspace, named = argv[1].rstrip("/"), argv[2], [d.lower() for d in argv[3:]]
    request = urllib.request.Request(
        base + "/api/senderDomains.list?" + urllib.parse.urlencode({"workspace_id": workspace}),
        headers={"Authorization": "Bearer " + os.environ["NOTIFUSE_API_KEY"], "User-Agent": "warmup-preflight"})
    with urllib.request.urlopen(request, timeout=60) as answer:
        views = {v["domain"]: v for v in json.load(answer)["sender_domains"]}
    wanted = named or sorted(name for name, v in views.items() if v.get("warmup_enabled"))
    if not wanted:
        print("no domain's warm-up is on; name the domains to check")
        return 1
    failed = 0
    print("%-32s %7s %9s %9s %8s %8s  %s" % ("domain", "sent", "reported", "delivered", "bounced", "deferred", "verdict"))
    for name in wanted:
        view = views.get(name)
        ok, why = check(view) if view else (False, "not a sender domain of this workspace")
        seen = (view or {}).get("feedback") or {}
        failed += not ok
        print("%-32s %7s %9s %9s %8s %8s  %s" % (name, *(seen.get(k, "-") for k in ("sent", "reported", "delivered", "bounced", "deferred")),
                                                 why if ok else "FAIL: " + why))
    print("preflight: %s" % ("%d of %d failed" % (failed, len(wanted)) if failed else "all %d ok" % len(wanted)))
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
