#!/bin/sh
# Installs PostgreSQL's client tools (pg_dump, pg_restore) of the tests' server's major version from PostgreSQL's own
# Debian repository, for the backup's restore test (internal/adapters/backup): Debian's own are older than the server,
# and pg_dump refuses a newer server. The repository's key is checked against the fingerprint pinned here.
set -eu
version=18.7-1.pgdg13+5
fingerprint=B97B0AFCAA1A47F044F244A07FCC7D46ACCC4CF8
keyring=/usr/share/keyrings/pgdg.gpg
curl -fsSL https://www.postgresql.org/media/keys/ACCC4CF8.asc | gpg --dearmor >"${keyring}"
found="$(gpg --show-keys --with-colons "${keyring}" | awk -F: '$1 == "fpr" { print $10; exit }')"
if [ "${found}" != "${fingerprint}" ]; then
  echo "PostgreSQL's repository key has fingerprint ${found}, not ${fingerprint}" >&2
  exit 1
fi
# shellcheck source=/dev/null # the image's own
. /etc/os-release
echo "deb [signed-by=${keyring}] https://apt.postgresql.org/pub/repos/apt ${VERSION_CODENAME}-pgdg main" \
  >/etc/apt/sources.list.d/pgdg.list
apt-get update -qq
DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends "postgresql-client-18=${version}" >/dev/null
