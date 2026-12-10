#!/usr/bin/env bash
# Install Base200 from a source checkout: build the three binaries, then run the
# regular installer from a staging directory. The web panel is not packaged
# here — install.sh builds it from web/ with Composer, as in the dev flow.
#
#   sudo bash scripts/from-source.sh [install.sh args...]
#
# Extra env is passed through to install.sh: BASE200_PROFILE, BASE200_MIRROR,
# BASE200_PANEL_PORT and the rest of the non-interactive knobs.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
die() { printf '[erro] %s\n' "$*" >&2; exit 1; }
say() { printf '[source] %s\n' "$*"; }

[[ ${EUID} -eq 0 ]] || die "запускать от root: sudo bash scripts/from-source.sh"
command -v go >/dev/null 2>&1 || die "не найден go: apt-get install -y golang-go"
command -v curl >/dev/null 2>&1 || die "не найден curl: apt-get install -y curl"
[[ -f "$ROOT/VERSION" ]] || die "не найден $ROOT/VERSION — это не дерево исходников"
[[ -f "$ROOT/web/composer.json" ]] || die "не найден $ROOT/web/composer.json"

# Never let the toolchain fetch another Go: Ubuntu 24.04 ships 1.22, which is
# what go.mod asks for.
export GOTOOLCHAIN=local
export CGO_ENABLED=0

VER="$(tr -d '[:space:]' <"$ROOT/VERSION")"
COMMIT="$(cd "$ROOT" && git rev-parse --short HEAD 2>/dev/null || echo unknown)"
LDFLAGS="-X github.com/dmitrymenshikov/base200/internal/build.Version=${VER} \
 -X github.com/dmitrymenshikov/base200/internal/build.Commit=${COMMIT} \
 -X github.com/dmitrymenshikov/base200/internal/build.Date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"

# install.sh looks for binaries and web/ next to itself, so stage a copy there
# instead of dropping build artifacts into the checkout.
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
cp "$ROOT/install.sh" "$ROOT/VERSION" "$STAGE/"
ln -s "$ROOT/web" "$STAGE/web"

say "собираем base200, base200d, base200helper (${VER}, ${COMMIT})"
for bin in base200 base200d base200helper; do
  (cd "$ROOT" && go build -trimpath -ldflags "$LDFLAGS" -o "$STAGE/$bin" "./cmd/$bin") ||
    die "сборка $bin не удалась"
done
for bin in base200 base200d base200helper; do
  "$STAGE/$bin" version >/dev/null 2>&1 || die "$bin не запускается после сборки"
done

say "запускаем установщик"
bash "$STAGE/install.sh" "$@"
