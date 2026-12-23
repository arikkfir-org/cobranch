#!/bin/sh
# Refreshes the model catalog snapshot each release carries, internal/adapters/litellm/bundled.json, from LiteLLM's
# newest commit on main: run it from the repository's root, and commit what it changes.
set -eu
commit=$(git ls-remote https://github.com/BerriAI/litellm refs/heads/main | cut -f1)
case "$commit" in
[0-9a-f]*) ;;
*)
  echo "Couldn't read the newest commit of LiteLLM's main" >&2
  exit 1
  ;;
esac
out=internal/adapters/litellm/bundled.json
go run ./internal/adapters/litellm/snapshot "$commit" >"$out.new"
mv "$out.new" "$out"
echo "Wrote $out from LiteLLM's $commit"
