#!/usr/bin/env bash
# Dev-зеркало base200-mirror2: собрать артефакты в Docker на macOS-хосте и
# выложить их на ВМ, которая отдаёт их по http://<ip>:8099.
#
#   bash scripts/dev-mirror.sh              # собрать всё и выложить
#   ONLY=web bash scripts/dev-mirror.sh     # только веб-архив
#   ONLY=go bash scripts/dev-mirror.sh      # только бинарники
#
# Зеркало на ВМ: /opt/base200-mirror/current (симлинки в корне — install.sh,
# VERSION, SHA256SUMS, base200*-arm64), systemd-юнит base200-mirror-http.
set -euo pipefail

die() { printf '[erro] %s\n' "$*" >&2; exit 1; }
say() { printf '[mirror] %s\n' "$*"; }

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

VM="${VM:-base200-mirror2}"
MIRROR_IP="${MIRROR_IP:-192.168.139.106}"
MIRROR_PORT="${MIRROR_PORT:-8099}"
MIRROR_DIR="${MIRROR_DIR:-/opt/base200-mirror}"
ONLY="${ONLY:-all}"
ARCH=arm64
OUT="$ROOT/dist/dev-mirror"
VER="$(tr -d '[:space:]' < VERSION)"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
LDFLAGS="-X github.com/dmitrymenshikov/base200/internal/build.Version=${VER} \
 -X github.com/dmitrymenshikov/base200/internal/build.Commit=${COMMIT} \
 -X github.com/dmitrymenshikov/base200/internal/build.Date=${DATE}"

command -v docker >/dev/null || die "docker не найден (нужен OrbStack)"
command -v orb >/dev/null || die "orb не найден"

[[ "$VER" =~ ^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]] || die "invalid VERSION: $VER"
say "версия $VER, коммит $COMMIT, ВМ $VM, зеркало http://${MIRROR_IP}:${MIRROR_PORT}"

mkdir -p "$OUT"

if [[ "$ONLY" == "all" || "$ONLY" == "go" ]]; then
  say "сборка бинарников ($ARCH)"
  docker run --rm --user "$(id -u):$(id -g)" -v "$ROOT":/src -w /src \
    -e HOME=/tmp -e CGO_ENABLED=0 -e GOTOOLCHAIN=local -e GOOS=linux -e GOARCH="$ARCH" \
    -e GOCACHE=/tmp/gocache -e GOMODCACHE=/tmp/gomod -e GOPATH=/tmp/gopath \
    golang:1.22 bash -c "set -e; for b in base200 base200d base200helper; do \
      go build -trimpath -ldflags '$LDFLAGS' -o dist/dev-mirror/\$b-$ARCH ./cmd/\$b; done" \
    || die "сборка бинарников не удалась"
fi

if [[ "$ONLY" == "all" || "$ONLY" == "web" ]]; then
  say "сборка веб-архива (composer install --no-dev)"
  STAGE="$OUT/webstage"
  rm -rf "$STAGE" && cp -a "$ROOT/web" "$STAGE"
  docker run --rm --user "$(id -u):$(id -g)" -v "$STAGE":/app -w /app \
    -e HOME=/tmp -e COMPOSER_ALLOW_SUPERUSER=1 -e COMPOSER_HOME=/tmp/composer \
    composer:2 composer install --no-dev --no-scripts --no-interaction --no-progress \
      --prefer-dist --ignore-platform-reqs \
    || die "composer install не удался"
  # AppleDouble (._*) ломает распаковку на Linux: не тащим их в архив.
  COPYFILE_DISABLE=1 tar --no-xattrs --owner=0 --group=0 --numeric-owner \
    --exclude='.env.*' --exclude='var' --exclude='.git' \
    --exclude='._*' --exclude='.DS_Store' \
    -czf "$OUT/base200-web-$ARCH.tar.gz" -C "$STAGE" . \
    || die "упаковка веб-архива не удалась"
fi

( cd "$OUT" && sha256sum base200-$ARCH base200d-$ARCH base200helper-$ARCH \
    base200-web-$ARCH.tar.gz > SHA256SUMS ) || die "checksums failed"
cp "$ROOT/install.sh" "$ROOT/VERSION" "$OUT/"

say "загрузка на $VM:$MIRROR_DIR/current"
tar -cf - -C "$OUT" SHA256SUMS VERSION install.sh \
  "base200-$ARCH" "base200d-$ARCH" "base200helper-$ARCH" "base200-web-$ARCH.tar.gz" \
  | orb -m "$VM" sudo bash -c "set -e; mkdir -p '$MIRROR_DIR/current'; tar -xf - -C '$MIRROR_DIR/current'; chmod -R a+rX '$MIRROR_DIR'" \
  || die "загрузка не удалась"

say "проверка http"
for f in install.sh VERSION SHA256SUMS "base200-web-$ARCH.tar.gz"; do
  code="$(curl -fsS -o /dev/null -w '%{http_code}' --max-time 20 "http://${MIRROR_IP}:${MIRROR_PORT}/$f")" \
    || die "http://${MIRROR_IP}:${MIRROR_PORT}/$f недоступен"
  printf '[mirror] %s -> %s\n' "$f" "$code"
done

cat <<EOF

Готово. Установка на целевой ВМ:

  curl -fsSL http://${MIRROR_IP}:${MIRROR_PORT}/install.sh | \\
    sudo -E env BASE200_MIRROR=http://${MIRROR_IP}:${MIRROR_PORT} BASE200_ALLOW_HTTP_MIRROR=1 bash

или из репозитория: ssh root@<vm> 'bash -s' < scripts/install-mirror2.sh
EOF
