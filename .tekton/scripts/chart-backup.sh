#!/bin/sh
# Runs the backup CronJob once on the throwaway cluster (the install writes backups to a directory on an emptyDir), so
# the image's pg_dump dumps the bundled database, and fails unless the backup finished.
set -eu
ns=cobranch
job=backup-ci
# Suspended, the CronJob starts no run of its own beside this one.
kubectl -n "$ns" patch cronjob cobranch-backup --type=merge -p '{"spec":{"suspend":true}}'
kubectl -n "$ns" create job "$job" --from=cronjob/cobranch-backup
for _ in $(seq 60); do
  state=$(kubectl -n "$ns" get job "$job" -o jsonpath='{.status.succeeded}/{.status.conditions[?(@.type=="Failed")].status}')
  case "$state" in
  1/*) break ;;
  */True)
    kubectl -n "$ns" logs "job/$job" --all-containers --prefix
    echo "The backup Job failed" >&2
    exit 1
    ;;
  /) sleep 5 ;;
  *)
    echo "The backup Job is in a state this script doesn't know: $state" >&2
    exit 1
    ;;
  esac
done
[ "${state%%/*}" = 1 ] || { echo "The backup Job didn't finish in 5 minutes" >&2; exit 1; }
logs=$(kubectl -n "$ns" logs "job/$job")
echo "$logs"
echo "$logs" | grep -q '"msg":"Backed up the installation"' || { echo "The backup Job wrote no backup" >&2; exit 1; }
