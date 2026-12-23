#!/bin/sh
# Packages the commit's chart at version 0.0.0-main.<n>.g<short SHA>, where n counts the commits of main up to the
# run's commit, so that a newer commit of main always has the higher version, with the short SHA as its app version, so
# that its images default to those the delivery to production publishes, and pushes it to REGISTRY as charts/cobranch.
# An installation that follows main installs the newest of these charts (>=0.0.0-main.0, <0.0.0), and its new pods wait
# for their images. Job chart runs it, on main alone; helm logs in as the run's Google identity (google-token.sh). A
# delivery will publish the chart once it can (ENG-621).
set -eu
export GIT_CONFIG_COUNT=2 GIT_CONFIG_KEY_0=http.extraHeader GIT_CONFIG_VALUE_0="Authorization: Bearer ${COBRANCH_TOKEN}" \
  GIT_CONFIG_KEY_1=safe.directory GIT_CONFIG_VALUE_1=/workspace
# The checkout is shallow: count main's commits up to the run's in its whole history, fetching the commits alone.
git fetch --quiet --unshallow --filter=tree:0 "$COBRANCH_GIT_URL" "$COBRANCH_SHA"
sha=$(printf '%s' "$COBRANCH_SHA" | cut -c1-7)
version="0.0.0-main.$(git rev-list --count "$COBRANCH_SHA").g$sha"
helm package chart/cobranch --version "$version" --app-version "$sha" --destination /tmp/chart
sh ci/google-token.sh | helm registry login --username oauth2accesstoken --password-stdin "${REGISTRY%%/*}"
helm push "/tmp/chart/cobranch-$version.tgz" "oci://$REGISTRY/charts"
