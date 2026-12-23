#!/bin/sh
# Packages the commit's chart at version 0.0.0-main.<n>.g<short SHA>, where n counts the commits of main up to REVISION,
# so that a newer commit of main always has the higher version, with REVISION's short SHA as its app version, so that
# its images default to those task publish pushes, and pushes it to REGISTRY as charts/cobranch. It runs beside task
# publish, not after it: an installation that follows main installs the newest of these charts (>=0.0.0-main.0, <0.0.0)
# within a minute of the merge, and its new pods wait for their images. Helm logs in with an access token of the
# pod's Workload Identity, from the GKE metadata server.
set -eu
# The clone is shallow: count main's commits up to REVISION in its whole history, fetching the commits alone: their
# trees and files took tens of seconds more.
git fetch --quiet --unshallow --filter=tree:0 "$REPO_URL" "$REVISION"
sha=$(printf '%s' "$REVISION" | cut -c1-7)
version="0.0.0-main.$(git rev-list --count "$REVISION").g$sha"
helm package chart/cobranch --version "$version" --app-version "$sha" --destination .ci/main
wget -qO- --header 'Metadata-Flavor: Google' \
  http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token |
  sed -n 's/.*"access_token" *: *"\([^"]*\)".*/\1/p' |
  helm registry login --username oauth2accesstoken --password-stdin "${REGISTRY%%/*}"
helm push ".ci/main/cobranch-$version.tgz" "oci://$REGISTRY/charts"
