#!/usr/bin/env bash
# Smoke test on a clone of the clean Ubuntu VM: clean install (and, when
# PREV_VERSION is set, upgrade vPrev -> vNext plus rollback). Idempotent:
# an existing VM is reused and a previous installation is removed first.
set -euo pipefail

die() { printf '[erro] %s\n' "$*" >&2; exit 1; }
say() { printf '[smoke] %s\n' "$*"; }

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VER="$(tr -d '[:space:]' < "$ROOT/VERSION")"
VM="${VM:-base200-clean}"
MIRROR="${MIRROR:-http://base200-mirror2:8099}"
PREV="${PREV_VERSION:-${1:-}}"
CLEANUP="${CLEANUP:-0}"              # CLEANUP=1 removes the VM at the end

command -v orb >/dev/null || die "orb (OrbStack CLI) not found; run this script on macOS"
for i in $(seq 1 30); do
  curl -fsSL --max-time 5 "${MIRROR%/}/VERSION" >/dev/null 2>&1 && break
  (( i == 30 )) && die "mirror unreachable: $MIRROR"
  sleep 1
done

vm() { orb run -m "$VM" -u root bash -c "$1"; }
assert_version() {
  local want="$1" got
  got="$(vm 'base200 version 2>/dev/null' | tr -d '\r' | head -n1)"
  [[ "$got" == *"$want"* ]] || die "expected version $want, got '$got'"
}
install_from() {
  local url="$1"
  vm "curl -fsSL --max-time 120 '$url' -o /tmp/base200-install.sh && \
      env BASE200_PROFILE=standard bash /tmp/base200-install.sh"
}
# base200 update accepts https mirrors or a local directory with plain file
# names. Mirror2 serves plain http, so stage its artifacts inside the VM.
prepare_local_mirror() {
  local url="$1" dest="$2" arch
  case "$(orb run -m "$VM" -u root uname -m | tr -d '\r')" in
    x86_64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) die "unsupported VM architecture" ;;
  esac
  vm "set -e; rm -rf '$dest'; mkdir -p '$dest'; cd '$dest'; \
      curl -fsSL '$url/VERSION' -o VERSION; \
      curl -fsSL '$url/SHA256SUMS' -o SHA256SUMS; \
      { curl -fsSL '$url/SHA256SUMS.sig' -o SHA256SUMS.sig || true; }; \
      for b in base200 base200d base200helper; do \
        curl -fsSL '$url/'$b'-$arch' -o '$b'; \
      done; \
      curl -fsSL '$url/base200-web-'$arch'.tar.gz' -o web.tar.gz"
}

if orb list | awk '{print $1}' | grep -qx "$VM"; then
  say "reusing VM $VM"
else
  say "creating VM $VM"
  orb create ubuntu:24.04 "$VM" || die "orb create failed"
fi
orb start "$VM" >/dev/null 2>&1 || true
for i in $(seq 1 60); do
  vm 'true' >/dev/null 2>&1 && break
  (( i == 60 )) && die "VM $VM did not become ready"
  sleep 1
done

# Idempotency: purge a previous test installation before the clean install.
if vm 'command -v base200 >/dev/null 2>&1' >/dev/null 2>&1; then
  say "removing previous installation"
  vm 'base200 uninstall --yes --delete-data >/dev/null 2>&1 || base200 uninstall --yes >/dev/null 2>&1 || true'
fi

if [[ -n "$PREV" ]]; then
  say "installing previous version v${PREV}"
  install_from "${MIRROR%/}/releases/v${PREV}/install.sh"
  assert_version "$PREV"
  say "upgrading to ${VER}"
  prepare_local_mirror "${MIRROR%/}" /tmp/base200-mirror-next
  vm "base200 update --check --mirror /tmp/base200-mirror-next || [[ \$? -eq 10 ]]"
  vm 'base200 update --mirror /tmp/base200-mirror-next'
  assert_version "$VER"
else
  say "clean install ${VER}"
  install_from "${MIRROR%/}/install.sh"
  assert_version "$VER"
fi

vm 'base200 status >/dev/null && systemctl is-active base200d base200helper nginx >/dev/null' || \
  die "services are not healthy"
vm 'base200 site create smoke --domain smoke.local --preset symfony7 \
    --index-content "<?php echo \"OK\";"' >/dev/null || die "test site creation failed"
BODY="$(vm 'curl -fsS -H "Host: smoke.local" http://127.0.0.1/' | tr -d '\r')"
[[ "$BODY" == *OK* ]] || die "unexpected site response: '$BODY'"
vm 'base200 site delete smoke' >/dev/null || true

if [[ -n "$PREV" ]]; then
  say "rollback to v${PREV}"
  prepare_local_mirror "${MIRROR%/}/releases/v${PREV}" /tmp/base200-mirror-prev
  vm 'base200 update --mirror /tmp/base200-mirror-prev'
  assert_version "$PREV"
fi

if [[ "$CLEANUP" == "1" ]]; then
  say "removing VM $VM"
  orb delete "$VM" >/dev/null || die "orb delete failed"
else
  say "done; VM $VM kept (CLEANUP=1 to remove)"
fi
