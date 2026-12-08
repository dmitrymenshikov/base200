#!/usr/bin/env bash
# Local release: build 6 binaries + web archives, checksum, sign, publish to
# the dev mirror (base200-mirror2). Mirrors docs/release.md step by step.
# Run inside an Ubuntu VM with Go 1.22, PHP 8.4 + Composer and ssh/rsync.
set -euo pipefail

die() { printf '[erro] %s\n' "$*" >&2; exit 1; }
say() { printf '[release] %s\n' "$*"; }

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
VER="$(tr -d '[:space:]' < VERSION)"
MIRROR_HOST="${MIRROR_HOST:-base200-mirror2}"
MIRROR_DIR="${MIRROR_DIR:-/opt/base200-mirror}"
SSH_USER="${SSH_USER:-root}"
SIGN_KEY="${SIGN_KEY:-$HOME/.base200/update-private.pem}"
PUBLISH="${PUBLISH:-1}"
WEB_ONLY="${WEB_ONLY:-0}"

command -v go >/dev/null || die "go not found (run this script in the Ubuntu build VM)"
command -v php >/dev/null || die "php 8.4 not found"
command -v composer >/dev/null || die "composer not found"
command -v openssl >/dev/null || die "openssl not found"
[[ "$VER" =~ ^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]] || die "invalid VERSION: $VER"
[[ -f "$SIGN_KEY" ]] || die "signing key not found: $SIGN_KEY (keep it outside the repo)"

# install.sh carries its own copy of the public key. It must match the key
# compiled into `base200 update`, otherwise an install and an update verify
# releases against different keys.
key_lines() {
  sed -n '/BEGIN PUBLIC KEY/,/END PUBLIC KEY/p' "$1" |
    sed -e 's/^.*-----BEGIN PUBLIC KEY-----/-----BEGIN PUBLIC KEY-----/' \
        -e 's/-----END PUBLIC KEY-----.*/-----END PUBLIC KEY-----/'
}
if ! diff -q <(key_lines "$ROOT/install.sh") <(key_lines "$ROOT/cmd/base200/update_pubkey.go") >/dev/null; then
  die "public key in install.sh differs from cmd/base200/update_pubkey.go"
fi

export GOTOOLCHAIN=local
export CGO_ENABLED=0
say "version $VER, mirror ${SSH_USER}@${MIRROR_HOST}:${MIRROR_DIR}"

LDFLAGS="-X github.com/dmitrymenshikov/base200/internal/build.Version=${VER} \
 -X github.com/dmitrymenshikov/base200/internal/build.Commit=$(git rev-parse --short HEAD 2>/dev/null || echo unknown) \
 -X github.com/dmitrymenshikov/base200/internal/build.Date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"

OUT="$ROOT/dist/release"
rm -rf "$OUT" && mkdir -p "$OUT"     # idempotent: a rerun never mixes releases
if [[ "$WEB_ONLY" != "1" ]]; then
  for ARCH in amd64 arm64; do
    for BIN in base200 base200d base200helper; do
      GOOS=linux GOARCH="$ARCH" go build -trimpath -ldflags "$LDFLAGS" \
        -o "${OUT}/${BIN}-${ARCH}" "./cmd/${BIN}" || die "build ${BIN}-${ARCH} failed"
    done
  done
  chmod 0755 "$OUT"/base200*
fi

say "building web package"
(
  cd "$ROOT/web"
  COMPOSER_ALLOW_SUPERUSER=1 composer install --no-dev --no-scripts --no-interaction --prefer-dist
  for ARCH in amd64 arm64; do
    tar --owner=0 --group=0 --numeric-owner \
      --exclude='.env.*' --exclude='var' --exclude='.git' \
      -czf "${OUT}/base200-web-${ARCH}.tar.gz" .
  done
) || die "web package build failed"

(
  cd "$OUT"
  sha256sum base200-amd64 base200-arm64 base200d-amd64 base200d-arm64 base200helper-amd64 base200helper-arm64 base200-web-amd64.tar.gz base200-web-arm64.tar.gz > SHA256SUMS
  openssl dgst -sha256 -sign "$SIGN_KEY" -out SHA256SUMS.sig SHA256SUMS
  test -s SHA256SUMS.sig || die "empty signature"
  cp "$ROOT/install.sh" "$ROOT/VERSION" .
) || die "checksum/signature step failed"
say "artifacts ready in $OUT"

if [[ "$PUBLISH" != "1" ]]; then
  say "PUBLISH=0: skipping mirror upload"
  exit 0
fi

command -v rsync >/dev/null || die "rsync not found"
SSH="${SSH_USER}@${MIRROR_HOST}"
STAGE="${MIRROR_DIR}/.stage-v${VER}"
ssh "$SSH" "rm -rf '$STAGE' && mkdir -p '$STAGE'" || die "cannot prepare remote staging"
rsync -az --delete "$OUT/" "${SSH}:${STAGE}/" || die "upload failed"
ssh "$SSH" "bash -s -- '$STAGE' '$MIRROR_DIR'" <<'REMOTE' || die "atomic swap failed"
set -e
stage="$1"; root="$2"
old="$(cat "$root/current/VERSION" 2>/dev/null || true)"
if [[ -n "$old" && "$old" != "$(cat "$stage/VERSION")" ]]; then
  mkdir -p "$root/releases/v$old"
  cp -a "$root/current/." "$root/releases/v$old/"
fi
if [[ -d "$root/current" ]]; then mv "$root/current" "$root/.retired"; fi
mv "$stage" "$root/current"
rm -rf "$root/.retired"
REMOTE
say "published v${VER} to ${SSH}:${MIRROR_DIR}/current"
