#!/bin/sh
# Prints a Google access token for the run: trades the ID token Cobranch keeps in the pod of a job that names
# cloud.google (/cobranch-cloud/google) at Google's token service, for the provider the job names. The cache scripts
# and chart-push.sh call it: they speak to Cloud Storage and to the registry with curl and helm, which read no
# credential file.
set -eu
audience="$(sed -n 's/.*"audience" *: *"\([^"]*\)".*/\1/p' /cobranch-cloud/google/credentials.json)"
answer="$(curl -fsS https://sts.googleapis.com/v1/token \
  -d grant_type=urn:ietf:params:oauth:grant-type:token-exchange \
  -d requested_token_type=urn:ietf:params:oauth:token-type:access_token \
  -d subject_token_type=urn:ietf:params:oauth:token-type:jwt \
  -d scope=https://www.googleapis.com/auth/cloud-platform \
  --data-urlencode "audience=${audience}" \
  --data-urlencode subject_token@/cobranch-cloud/google/token)"
token="$(printf '%s' "$answer" | sed -n 's/.*"access_token" *: *"\([^"]*\)".*/\1/p')"
test -n "$token" || { echo "Google's token service answered no access token" >&2; exit 1; }
printf '%s\n' "$token"
