#!/usr/bin/env bash
# Установка Base200 с dev-зеркала base200-mirror2.
#
#   ssh root@<vm> 'bash -s' < scripts/install-mirror2.sh
#   BASE200_PROFILE=standard bash scripts/install-mirror2.sh
#   bash scripts/install-mirror2.sh --verbose
#
# Зеркало можно переопределить: BASE200_MIRROR=http://<host>:8099/current
set -euo pipefail

MIRROR="${BASE200_MIRROR:-http://192.168.139.106:8099/current}"
MIRROR="${MIRROR%/}"

INSTALLER="$(mktemp /tmp/base200-installer.XXXXXX)"
trap 'rm -f "$INSTALLER"' EXIT

printf '[mirror2]_installer: %s\n' "$MIRROR/install.sh" >&2
curl -fsSL --max-time 60 "$MIRROR/install.sh" -o "$INSTALLER"
chmod 0755 "$INSTALLER"

# mirror2 отдаёт артефакты по http — это разрешено только для dev-зеркала.
export BASE200_MIRROR="$MIRROR"
export BASE200_ALLOW_HTTP_MIRROR=1

if [[ $EUID -eq 0 ]]; then
  exec bash "$INSTALLER" "$@"
fi

exec sudo -E env \
  BASE200_MIRROR="$MIRROR" \
  BASE200_ALLOW_HTTP_MIRROR=1 \
  bash "$INSTALLER" "$@"
