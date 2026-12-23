#!/bin/sh
# Fills the Go caches that job warm saves, on main: the generators', the build's and the race tests' own, each where
# the job that restores it keeps it. Runs in the Go image, in the checkout.
set -u
# A step that fails still leaves what it compiled, and the jobs of the branch that broke main already said so:
# carry on, so that the caches are saved.
GOCACHE=/go-cache/generate go generate ./... || true
GOCACHE=/go-cache/build CGO_ENABLED=0 go build -trimpath -o /tmp/bin/ ./cmd/... || true
GOCACHE=/go-cache/race go test -race -count=1 -run '^$' -exec /bin/true ./... || true
