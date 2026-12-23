#!/bin/sh
# Tests one group of the module's packages with the race detector: database, the stores' package, whose tests are the
# longest; servers, the packages that start whole servers; others, every package of neither group. ci.yaml runs task
# test once per group, side by side, so the check waits for the slowest group and not for their sum.
set -eu
module="cobranch.dev"
database="${module}/internal/adapters/postgres"
servers="${module}/cmd/cobranch ${module}/internal/adapters/gitserver ${module}/internal/adapters/rest"
case "$1" in
  database) packages="${database}" ;;
  servers) packages="${servers}" ;;
  others)
    # The cluster adapters' tests, all in this group, start a throwaway API server from these binaries.
    sh .tekton/scripts/kube-assets.sh
    # The backup's restore test runs pg_dump and pg_restore against the tests' server.
    sh .tekton/scripts/pg-client.sh
    packages="$(go list ./...)"
    for grouped in ${database} ${servers}; do
      packages="$(echo "${packages}" | grep -v -x -F -e "${grouped}")"
    done
    ;;
  *) echo "unknown group $1: database, servers or others" >&2; exit 1 ;;
esac
# Four packages compile or run at once, whatever the node's CPUs, since their memory, which ci.yaml reserves, grows with
# it. Each runs 16 of its tests at once, more than there are CPUs: most wait on PostgreSQL.
# shellcheck disable=SC2086 # The packages are separate arguments.
exec go test -race -count=1 -p=4 -parallel=16 ${packages}
