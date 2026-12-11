#!/usr/bin/env bash
#
# Refresh pkg/disposable_emails/domains.txt from the CC0 "disposable-email-domains" blocklist.
#
#   scripts/refresh-disposable-domains.sh            fetch, show the diff, write the file
#   scripts/refresh-disposable-domains.sh --dry-run  fetch and show the diff, write nothing
#
# Meant for a monthly pull request: run it, read the diff it prints (domains added, domains
# removed), commit pkg/disposable_emails/domains.txt, and run `go test ./pkg/disposable_emails/`.
#
# Source:  https://github.com/disposable-email-domains/disposable-email-domains
#          (file disposable_email_blocklist.conf)
# Licence: CC0 1.0 Universal, a public domain dedication.
#
# The script refuses a download that looks wrong (empty, an HTML error page, far smaller than the
# current list, or listing a major mailbox provider: a listed provider would reject real players
# at every import and subscribe form). Nothing is written in that case.

set -euo pipefail

SOURCE_URL="${DISPOSABLE_DOMAINS_URL:-https://raw.githubusercontent.com/disposable-email-domains/disposable-email-domains/main/disposable_email_blocklist.conf}"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TARGET="${DISPOSABLE_DOMAINS_TARGET:-${REPO_ROOT}/pkg/disposable_emails/domains.txt}"

# The least a download may hold, and the most it may shrink the list by.
MIN_DOMAINS=3000
MAX_SHRINK_PERCENT=20

# Mailbox providers of real people. None may ever be on the list.
PROTECTED_DOMAINS="gmail.com googlemail.com outlook.com hotmail.com live.com msn.com yahoo.com yahoo.com.au icloud.com me.com aol.com proton.me protonmail.com bigpond.com bigpond.net.au optusnet.com.au telstra.com live.com.au hotmail.com.au outlook.com.au iinet.net.au tpg.com.au westnet.com.au"

DRY_RUN=0
case "${1:-}" in
  "") ;;
  --dry-run) DRY_RUN=1 ;;
  -h|--help)
    sed -n '2,20p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
    exit 0
    ;;
  *)
    echo "unknown argument: $1 (use --dry-run or no argument)" >&2
    exit 2
    ;;
esac

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT

echo "Fetching ${SOURCE_URL}"
curl --fail --silent --show-error --location --max-time 60 --output "${WORK}/raw.conf" "${SOURCE_URL}"

# Domains only: lower case, no blank lines or comments, sorted, unique.
LC_ALL=C tr -d '\r' < "${WORK}/raw.conf" \
  | LC_ALL=C sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' \
  | LC_ALL=C tr 'A-Z' 'a-z' \
  | LC_ALL=C grep -v -e '^$' -e '^#' \
  | LC_ALL=C sort -u > "${WORK}/new.txt"

# The current list, from the same data file.
LC_ALL=C grep -v -e '^$' -e '^#' "${TARGET}" | LC_ALL=C sort -u > "${WORK}/old.txt"

NEW_COUNT="$(wc -l < "${WORK}/new.txt" | tr -d ' ')"
OLD_COUNT="$(wc -l < "${WORK}/old.txt" | tr -d ' ')"

# Sanity checks: a bad download must not become a pull request.
if LC_ALL=C grep -q -i -e '<html' -e '<!doctype' "${WORK}/raw.conf"; then
  echo "refusing: the download is an HTML page, not the list" >&2
  exit 1
fi
if LC_ALL=C grep -q -v -E '^[a-z0-9]([a-z0-9._-]*[a-z0-9])?\.[a-z0-9-]+$' "${WORK}/new.txt"; then
  echo "refusing: a line is not a domain:" >&2
  LC_ALL=C grep -v -E '^[a-z0-9]([a-z0-9._-]*[a-z0-9])?\.[a-z0-9-]+$' "${WORK}/new.txt" | head -5 >&2
  exit 1
fi
if [ "${NEW_COUNT}" -lt "${MIN_DOMAINS}" ]; then
  echo "refusing: only ${NEW_COUNT} domains in the download (expected at least ${MIN_DOMAINS})" >&2
  exit 1
fi
if [ "${OLD_COUNT}" -gt 0 ] && [ $(( NEW_COUNT * 100 )) -lt $(( OLD_COUNT * (100 - MAX_SHRINK_PERCENT) )) ]; then
  echo "refusing: the list shrank from ${OLD_COUNT} to ${NEW_COUNT} domains (more than ${MAX_SHRINK_PERCENT}%)" >&2
  exit 1
fi
for provider in ${PROTECTED_DOMAINS}; do
  if LC_ALL=C grep -q -x -F "${provider}" "${WORK}/new.txt"; then
    echo "refusing: ${provider} is a real mailbox provider and is on the downloaded list" >&2
    exit 1
  fi
done

# What changed.
LC_ALL=C comm -13 "${WORK}/old.txt" "${WORK}/new.txt" > "${WORK}/added.txt"
LC_ALL=C comm -23 "${WORK}/old.txt" "${WORK}/new.txt" > "${WORK}/removed.txt"
ADDED="$(wc -l < "${WORK}/added.txt" | tr -d ' ')"
REMOVED="$(wc -l < "${WORK}/removed.txt" | tr -d ' ')"

echo
echo "Current list: ${OLD_COUNT} domains. Download: ${NEW_COUNT} domains. Added: ${ADDED}. Removed: ${REMOVED}."
if [ "${ADDED}" -gt 0 ]; then
  echo
  echo "Added:"
  sed 's/^/  + /' "${WORK}/added.txt"
fi
if [ "${REMOVED}" -gt 0 ]; then
  echo
  echo "Removed:"
  sed 's/^/  - /' "${WORK}/removed.txt"
fi

if [ "${ADDED}" -eq 0 ] && [ "${REMOVED}" -eq 0 ]; then
  echo
  echo "Nothing changed: ${TARGET#"${REPO_ROOT}"/} is up to date."
  exit 0
fi

if [ "${DRY_RUN}" -eq 1 ]; then
  echo
  echo "Dry run: nothing written."
  exit 0
fi

{
  echo "# Disposable email domains: throwaway mailbox services, one lower-case domain per line."
  echo "# Source:  https://github.com/disposable-email-domains/disposable-email-domains (file disposable_email_blocklist.conf)"
  echo "# Licence: CC0 1.0 Universal, a public domain dedication (https://github.com/disposable-email-domains/disposable-email-domains/blob/main/LICENSE.txt)"
  echo "# Fetched: $(date -u +%F)"
  echo "# Refresh: scripts/refresh-disposable-domains.sh (a monthly pull request; do not edit by hand)"
  echo "# Lines starting with # and blank lines are comments. Exact domains only: a subdomain is not matched by its parent."
  cat "${WORK}/new.txt"
} > "${WORK}/domains.txt"

mv "${WORK}/domains.txt" "${TARGET}"
echo
echo "Wrote ${TARGET#"${REPO_ROOT}"/}. Next: go test ./pkg/disposable_emails/ and commit it."
