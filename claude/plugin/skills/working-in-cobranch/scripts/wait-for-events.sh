#!/usr/bin/env bash
# Waits for the events its caller named on one branch of a Cobranch repository, and ends when one happens: it prints a
# line for each, then where the next wait starts from. A session runs it in the background, so the wait costs no turn
# and its end gives the session one. It reads the repository's events from the REST API and keeps nothing: its caller
# holds the place, and names it with --from. The skill working-in-cobranch, "Waiting for events", says how to use it.
set -euo pipefail

usage() {
  cat >&2 <<'EOF'
usage: wait-for-events.sh <org>/<repo> <branch> [--from <time or cursor>] [--on "<names>"] [--skip <id>[,<id>...]]

  --from  Where the wait starts: a time, as date -u +%Y-%m-%dT%H:%M:%SZ prints it, or the cursor an earlier wait
          printed. Now when left out.
  --on    What ends the wait, of: failed review message merged unqueued delivery stalled push ready.
          The first seven when left out.
  --skip  Your own: the IDs of the messages and reviews you posted, and the commits you pushed, since --from.

COBRANCH_TOKEN, when set, is the token the reads carry. COBRANCH_URL names another installation than https://cobranch.app.
EOF
  exit 2
}

test "$#" -ge 2 || usage
repoPath="$1" branch="$2"
shift 2
from="" wakeNames="failed review message merged unqueued delivery stalled" skippedIDs=""
while test "$#" -gt 0; do
  test "$#" -ge 2 || usage
  case "$1" in
    --from) from="$2" ;;
    --on) wakeNames="$2" ;;
    --skip) skippedIDs="$skippedIDs,$2" ;;
    *) usage ;;
  esac
  shift 2
done
case "$repoPath" in
  */*/* | /* | */ | *[!A-Za-z0-9._/-]*) usage ;;
  */*) ;;
  *) usage ;;
esac
for tool in curl jq; do
  command -v "$tool" >/dev/null || { echo "wait-for-events.sh needs $tool, which isn't installed" >&2; exit 1; }
done

kindsQuery=""
for name in $wakeNames; do
  case "$name" in
    failed) kindsQuery="$kindsQuery&kind=run.ended" ;;
    review) kindsQuery="$kindsQuery&kind=review.submitted" ;;
    message) kindsQuery="$kindsQuery&kind=message.posted" ;;
    merged) kindsQuery="$kindsQuery&kind=branch.merged" ;;
    unqueued) kindsQuery="$kindsQuery&kind=auto_merge.changed" ;;
    delivery) kindsQuery="$kindsQuery&kind=delivery.ended" ;;
    stalled) kindsQuery="$kindsQuery&kind=run.stalled&kind=delivery.stalled&kind=task.stalled" ;;
    push) kindsQuery="$kindsQuery&kind=push" ;;
    ready) kindsQuery="$kindsQuery&kind=branch.status_changed" ;;
    *) echo "--on: $name is none of failed review message merged unqueued delivery stalled push ready" >&2; exit 2 ;;
  esac
done
test -n "$kindsQuery" || usage

feedURL="${COBRANCH_URL:-https://cobranch.app}/api/v1/orgs/${repoPath%%/*}/repos/${repoPath#*/}/webhook-events"
feedURL="$feedURL?limit=100&waitSeconds=15&branch=$(jq -rn --arg v "$branch" '$v | @uri')$kindsQuery"
# The place the next wait starts from, as --from takes it: what the caller gave until a read answers a cursor.
position="$from"
case "$from" in
  "") startQuery="" ;;
  [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T*) startQuery="&since=$(jq -rn --arg v "$from" '$v | @uri')" ;;
  *[!0-9a-f.-]*) echo "--from: $from is neither a time nor a cursor" >&2; exit 2 ;;
  *) startQuery="&cursor=$from" ;;
esac

pageFile="$(mktemp)" statusFile="$(mktemp)"
readPID="" status=""
trap 'rm -f "$pageFile" "$statusFile"' EXIT

# again says where the next wait starts, as the last line of every ending.
again() {
  if test -n "$position"; then
    echo "Wait again with --from $position"
  else
    echo "Wait again without --from"
  fi
}

# stopped ends a wait that a signal cut, such as the timeout of the tool that ran it: no event happened.
stopped() {
  test -z "$readPID" || kill "$readPID" 2>/dev/null || true # the read already ended
  echo "Stopped before any event it waits for."
  again
  exit 4
}
trap stopped TERM INT HUP

# readEvents reads the feed from startQuery into pageFile and sets status to the answer's, 000 when no answer came. It
# runs in this shell, not in a substitution, and waits for a read in the background, so that a signal ends the wait at
# once. The token travels in a config that only curl reads, never on its command line.
readEvents() {
  if test -n "${COBRANCH_TOKEN:-}"; then
    curl -sS --max-time 45 -o "$pageFile" -w '%{http_code}' --config <(printf 'header = "Authorization: Bearer %s"\n' "$COBRANCH_TOKEN") "$feedURL$startQuery" >"$statusFile" &
  else
    curl -sS --max-time 45 -o "$pageFile" -w '%{http_code}' "$feedURL$startQuery" >"$statusFile" &
  fi
  readPID="$!"
  if wait "$readPID"; then
    status="$(cat "$statusFile")"
  else
    status=000 # the network failed: the caller counts it
  fi
  readPID=""
}

# refused ends a wait whose read Cobranch refused, with what the answer says.
refused() {
  echo "Cobranch answered $1: $(jq -r '.detail // .title // empty' "$pageFile" 2>/dev/null || true)" >&2 # an answer that isn't a problem says nothing more
  echo "$2" >&2
  again
  exit 1
}

failureCount=0
while true; do
  readEvents
  case "$status" in
    200)
      failureCount=0
      truncated="$(jq -r '.truncated' "$pageFile")"
      position="$(jq -r '.cursor' "$pageFile")" # digits, hexadecimal, dots and hyphens: safe in a URL as it is
      startQuery="&cursor=$position"
      case "$truncated" in
        false) ;;
        true)
          echo "Events were cut short: more than a day passed since where this wait started. Read the branch with the tools for what you missed."
          again
          exit 3 ;;
        *) echo "could not read Cobranch's answer" >&2; exit 1 ;;
      esac
      lines="$(jq -r --arg branch "$branch" --arg names "$wakeNames" --arg skipped "$skippedIDs" '
        def short: (. // "")[0:7];
        ($skipped | split(",") | map(select(. != ""))) as $own
        | .events[] | (.actor.name // "Someone") as $who
        | if .kind == "push" then
            (.push.refs[]? | select(.name == "refs/heads/" + $branch) | .new) as $sha
            | select($own | all(. as $id | $sha | startswith($id) | not))
            | ["push", (if $sha | test("^0+$") then "\($who) deleted the branch." else "\($who) pushed \($sha | short)." end)]
          elif .kind == "run.ended" then
            select(.run.state == "failed") | ["failed", "Run #\(.run.number) (\(.run.job.name // "a job")) failed at \(.run.sha | short)."]
          elif .kind == "review.submitted" then
            select(.review.id as $id | $own | index($id) | not)
            | ["review", "\($who) submitted review \(.review.id) of \(.review.sha | short): \(.review.state // "neutral" | gsub("_"; " "))."]
          elif .kind == "message.posted" then
            select(.actor.kind == "user" and (.message.id as $id | $own | index($id) | not))
            | ["message", "\($who) posted message \(.message.id) in thread \(.thread.id)."]
          elif .kind == "branch.merged" then ["merged", "\($who) merged it at \(.branch.head | short)."]
          elif .kind == "branch.status_changed" then select(.branch.status == "ready") | ["ready", "It is Ready to merge."]
          elif .kind == "auto_merge.changed" then
            if .action == "unqueued" then ["unqueued", "It left the merge queue: it is no longer Ready. Its auto-merge is still on."]
            elif .action == "off" and (.autoMerge.reason | IN("ejected", "refused", "holder_cannot_merge")) then
              ["unqueued", "It left the merge queue without merging, and its auto-merge is off (\(.autoMerge.reason | gsub("_"; " ")))\(if .autoMerge.message then ": " + .autoMerge.message else "" end)."]
            else empty end
          elif .kind == "delivery.ended" then
            (if any(.delivery.branches[]?; .name == $branch) then ", which carries this branch’s merge," else "" end) as $carries
            | (if .delivery.kind == "teardown" then "Teardown" elif .delivery.dryRun then "Dry delivery" else "Delivery" end) as $what
            | if .delivery.state == "failed" then ["delivery", "\($what) #\(.delivery.number) to \($who)\($carries) failed."]
              elif .delivery.state == "succeeded" and .delivery.kind == "deliver" and (.delivery.dryRun | not) then
                ["delivery", "Delivery #\(.delivery.number) of \(.delivery.sha | short) to \($who)\($carries) succeeded."]
              else empty end
          elif .action == "stalled" then
            ["stalled", (if .kind == "run.stalled" then "Run #\(.run.number) (\(.run.job.name // "a job")) can’t start yet: \(.run.reason // "Cobranch couldn’t start it")."
              elif .kind == "delivery.stalled" then "Delivery #\(.delivery.number) can’t start yet: \(.delivery.reason // "Cobranch couldn’t start it")."
              else "Task #\(.task.number) of \($who) can’t start yet: \(.task.reason // "Cobranch couldn’t start it")." end)]
          else empty end
        | select(.[0] as $name | $names | split(" ") | index($name)) | .[1]' "$pageFile")"
      if test -n "$lines"; then
        echo "$lines"
        again
        exit 0
      fi ;;
    000 | 408 | 429 | 5??)
      failureCount=$((failureCount + 1))
      if test "$failureCount" -ge 20; then
        echo "Gave up after $failureCount reads in a row failed, the last with $status." >&2
        again
        exit 1
      fi
      sleep 15 &
      wait "$!" ;;
    401) refused 401 "The token is unknown, expired or revoked. Tell your person, as the skill says under \"Waiting for events\"." ;;
    404) refused 404 "No token reached Cobranch, or it may not read $repoPath. Tell your person, as the skill says under \"Waiting for events\"." ;;
    *) refused "$status" "Read the branch with the tools before you conclude anything." ;;
  esac
done
