# Выпуск релиза

Канал распространения — `https://base200.ru` и/или GitHub Release. Исходники — `github.com/dmitrymenshikov/base200`. Сборка и публикация выполняются вручную по этой инструкции (локальный вариант — [`scripts/release.sh`](../scripts/release.sh)); по тегу `v*` те же шаги повторяет [`.github/workflows/release.yml`](../.github/workflows/release.yml).

Версия в [`VERSION`](../VERSION) пишется **без префикса `v`** (`0.1.0`). Тег в Git — **с префиксом** (`v0.1.0`). Один номер версионирует ядро и веб-панель: `install.sh` и `base200 update` читают `VERSION`, бинарники `<имя>-<arch>` и архив `base200-web-<arch>.tar.gz` с одного зеркала.

Целостность артефактов проверяется двумя способами: `SHA256SUMS` и подписью этого файла. Приватный ключ подписи хранится **вне репозитория** в `~/.base200/update-private.pem`; публичный ключ вшит в `cmd/base200/update_pubkey.go` и не требует распространения. Никогда не копируйте приватный ключ в репозиторий, в артефакты или в документацию.

Документ описывает полный цикл: версионирование, гейты готовности, сборку, публикацию, приёмку и отзыв релиза.

## Версионирование

Политика — SemVer (`MAJOR.MINOR.PATCH`). Один номер на ядро и веб-панель; `VERSION` без `v`, тег — с `v`. CI отклоняет релиз, если `VERSION` не совпадает с тегом.

| Повышение | Когда |
|---|---|
| `PATCH` | Исправления без изменения контракта: багфиксы ядра/панели, мелкие правки UI, безопасные миграции, обновление зависимостей. |
| `MINOR` | Обратно совместимые возможности: новые API-маршруты, команды CLI, разделы панели, новые пресеты и миграции, сохраняющие совместимость. |
| `MAJOR` | Несовместимые изменения: переход с `/api/v1` на `/api/v2`, удаление команд/флагов, изменение формата `config.toml`, требующее ручных действий администратора. |

До `1.0.0` минорная версия тоже может нести несовместимые изменения — обязательно фиксируйте их в `CHANGELOG.md`.

Номер повышается в том же коммите, который тегируется. Запись в `CHANGELOG.md` (по SemVer, с перечислением изменений и миграций) и документация приводятся в соответствие с кодом:

- `docs/openapi.yaml` — если изменился API;
- `docs/cli.md` — если изменились команды или флаги;
- `docs/webui.md`, `docs/features.md` — если изменилась панель;
- миграции ядра (`internal/store/schema_vN.sql` + `schemaVersion`) или панели (`web/migrations/Version*.php`) — если изменилась схема;
- `README.md` — текущая версия, команды установки и обновления;
- `CHANGELOG.md` — изменения и миграции этой версии;

## 0. Гейты: готовность к релизу

Тег `v*` создаётся только с ветки `main` после зелёного прогона всех проверок. Чек-лист ведёт инженер релиза; CI дублирует ключевые шаги и не даёт опубликовать артефакты с расходящимися `VERSION` и тегом.

- [ ] `gofmt -l cmd internal` — пусто; `go vet ./internal/... ./cmd/...`; `go test ./internal/... ./cmd/...`.
- [ ] `php bin/console lint:twig`, `lint:yaml`; миграции применяются на чистой БД.
- [ ] `scripts/smoke.sh` на чистой Ubuntu 24.04: install → сценарий из `docs/TZ.md` §2.2 → update → rollback.
- [ ] `VERSION`, `CHANGELOG.md`, OpenAPI, CLI-справочник и README обновлены и соответствуют коду.
- [ ] Нет известных блокирующих дефектов, срывающих сценарий §2.2.
- [ ] Приватный ключ подписи на месте (`~/.base200/update-private.pem` или Secrets `UPDATE_SIGNING_KEY`) и отсутствует в репозитории: `git ls-files | grep update-private` — пусто.

## 1. Подготовить

Нужна машина с Go 1.22+, PHP 8.4 + Composer, `openssl`, `rsync` и доступом к репозиторию. В OrbStack-ВМ добавьте `export GOTOOLCHAIN=local`.

```bash
cd /path/to/base200
VER="$(cat VERSION)"                 #например 0.1.0
TAG="v${VER}"                        #тег: v0.1.0
[[ -f ~/.base200/update-private.pem ]] || { echo 'нет ключа подписи'; exit 1; }
git tag -a "$TAG" -m "Base200 $VER" && git push origin "$TAG"
LDFLAGS="-X github.com/dmitrymenshikov/base200/internal/build.Version=${VER} \
 -X github.com/dmitrymenshikov/base200/internal/build.Commit=$(git rev-parse --short HEAD) \
 -X github.com/dmitrymenshikov/base200/internal/build.Date=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
```

## 2. Собрать 6 бинарников (3 программы × 2 архитектуры)

`modernc.org/sqlite` не требует CGO, поэтому кросс-компиляция работает с одной машины.

```bash
rm -rf dist/release && mkdir -p dist/release
for ARCH in amd64 arm64; do
  for BIN in base200 base200d base200helper; do
    CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" \
      go build -trimpath -ldflags "$LDFLAGS" \
      -o "dist/release/${BIN}-${ARCH}" "./cmd/${BIN}" || exit 1
  done
done
chmod 0755 dist/release/base200*
```

## 3. Собрать веб-пакет

Web UI ставится по умолчанию, поэтому архив с готовыми зависимостями обязателен. Секреты и состояние установки исключаются; архив собирается с фиксированным владельцем, чтобы `install.sh` распаковывал его с `--no-same-owner`.

```bash
cd web
COMPOSER_ALLOW_SUPERUSER=1 composer install --no-dev --no-scripts --no-interaction --prefer-dist
for ARCH in amd64 arm64; do
  tar --owner=0 --group=0 --numeric-owner \
      --exclude='.env.*' --exclude='var' --exclude='.git' \
      -czf "../dist/release/base200-web-${ARCH}.tar.gz" . || exit 1
done
cd ..
```

В архив должны попасть `bin/`, `config/`, `migrations/`, `public/`, `src/`, `templates/`, `composer.json`, `composer.lock`, `vendor/`.

## 4. Контрольные суммы и подпись

```bash
cd dist/release
sha256sum base200-amd64 base200-arm64 base200d-amd64 base200d-arm64 base200helper-amd64 base200helper-arm64 base200-web-amd64.tar.gz base200-web-arm64.tar.gz > SHA256SUMS
openssl dgst -sha256 -sign ~/.base200/update-private.pem \
  -out SHA256SUMS.sig SHA256SUMS
cp ../../install.sh ../../VERSION .
```

`SHA256SUMS` перечисляет обе архитектуры; `install.sh` и `base200 update` оставляют строки только для своей. Отсутствие `SHA256SUMS`/артефакта — предупреждение, не ошибка. Подпись проверяют оба пути: `install.sh` и `base200 update` валидируют `SHA256SUMS.sig` вшитым публичным ключом (`install.sh` — своей копией, `scripts/release.sh` сверяет её с `cmd/base200/update_pubkey.go` перед публикацией). Несовпадение подписи — ошибка; отсутствие `SHA256SUMS.sig` у https-зеркала — тоже ошибка, dev-обход — `--insecure-no-signature`.

## 5. Опубликовать на зеркале (атомарно)

Dev-зеркало — хост `base200-mirror2`, каталог `/opt/base200-mirror`, раздаётся `python3 -m http.server 8099` (для локального теста — `http://base200-mirror2:8099`; продакшн — `https://base200.ru` за TLS-прокси). Публикация идёт через staging с последующей атомарной заменой `current`:

```bash
STAGE="/opt/base200-mirror/.stage-${VER}"
rm -rf "$STAGE" && mkdir -p "$STAGE"
cp install.sh VERSION SHA256SUMS SHA256SUMS.sig \
   base200-amd64 base200d-amd64 base200helper-amd64 base200-web-amd64.tar.gz \
   base200-arm64 base200d-arm64 base200helper-arm64 base200-web-arm64.tar.gz "$STAGE/"
chmod 0644 "$STAGE"/* && chmod 0755 "$STAGE/install.sh"
# предыдущая версия сохраняется для отката
if [[ -e /opt/base200-mirror/current/VERSION ]]; then
  OLD="$(cat /opt/base200-mirror/current/VERSION)"
  mkdir -p "/opt/base200-mirror/releases/v${OLD}"
  cp -a /opt/base200-mirror/current/. "/opt/base200-mirror/releases/v${OLD}/"
fi
mv /opt/base200-mirror/current "/opt/base200-mirror/.old-${VER}" 2>/dev/null || true
mv "$STAGE" /opt/base200-mirror/current
rm -rf "/opt/base200-mirror/.old-${VER}"
```

Права — `0644` (`install.sh` — `0755`). Проверка публикации:

```bash
curl -fsSL http://base200-mirror2:8099/current/VERSION
curl -fsSL http://base200-mirror2:8099/current/SHA256SUMS.sig -o /tmp/SHA256SUMS.sig
curl -fsSL http://base200-mirror2:8099/current/base200-web-amd64.tar.gz -o /tmp/web.tgz && tar -tzf /tmp/web.tgz | head
```

## 6. GitHub Release

Исходники — `github.com/dmitrymenshikov/base200`. К тегу `v${VER}` прикрепляются те же файлы, что и на зеркало: 6 бинарников, 2 веб-архива, `install.sh`, `VERSION`, `SHA256SUMS`, `SHA256SUMS.sig`. CI делает это автоматически, если в Secrets задан `UPDATE_SIGNING_KEY` (PEM приватного ключа).

Так GitHub Release работает как https-зеркало: `releases/latest/download/<asset>` отдаёт любой ассет по имени (302 на хост ассетов), `releases/download/v${VER}/<asset>` фиксирует версию. Поэтому отдельного установщика не нужно, и первичная установка не клонирует репозиторий:

```bash
curl -fsSL https://github.com/dmitrymenshikov/base200/releases/latest/download/install.sh \
  | sudo env BASE200_MIRROR=https://github.com/dmitrymenshikov/base200/releases/latest/download bash
```

`BASE200_MIRROR` обязателен: в `curl | bash` у скрипта нет `SCRIPT_DIR`, и без переменной установщик пошёл бы на дефолтный `base200.ru`. Установщик записывает этот адрес в `updates_mirror`, так что `base200 update` продолжает работать с GitHub; откат на старую версию идёт по адресу с тегом (`--mirror .../releases/download/v<OLD>`), потому что `latest` отдаёт только последнюю. Проверка после публикации — `base200 update --check` против того же адреса.

Ветка `main` и тег должны совпадать по версии: CI отклоняет релиз, если `VERSION` не равен тегу без `v`.

## 7. Приёмка: чистая установка и обновление

См. [`scripts/smoke.sh`](../scripts/smoke.sh) — идемпотентный сценарий на клоне `base200-clean`: install → smoke → update с `vPrev` на `vNext` → при ошибке откат на предыдущую версию из `releases/vPrev/`.

```bash
# полный сценарий (создание ВМ, install, update vPrev->vNext, rollback, уборка)
PREV_VERSION=0.0.9 CLEANUP=1 bash scripts/smoke.sh
# вручную: чистый install с mirror2
ssh root@base200-clean@orb 'BASE200_ALLOW_HTTP_MIRROR=1 BASE200_MIRROR=http://base200-mirror2:8099/current bash -c "curl -fsSL \$BASE200_MIRROR/install.sh | bash"'
# обновление: base200 update принимает https:// или локальный путь, но не http://
# на удалённом хосте — поэтому зеркало монтируется/копируется в ВМ как каталог
# (для dev-зеркала по http можно использовать --insecure-no-signature с loopback)
ssh root@base200-clean@orb 'base200 update --check --mirror /opt/base200-mirror && \
  base200 update --mirror /opt/base200-mirror'
ssh root@base200-clean@orb 'base200 version; base200 status; \
  systemctl is-active base200d base200helper nginx; \
  base200 site list; base200 php versions'
orb delete base200-clean
```

В логе установки должна быть строка `проверяем контрольные суммы`. `smoke.sh` сам stag'ит артефакты mirror2 в `/tmp/base200-mirror-*` внутри ВМ и проверяет откат.

## 8. После публикации

- [ ] Свежая проверка: `curl -fsSL https://base200.ru/current/VERSION` (или mirror2) возвращает новую версию; `SHA256SUMS.sig` скачивается, бинарники и веб-архив доступны для обеих архитектур.
- [ ] GitHub Release: к тегу прикреплены все 11 файлов (6 бинарников, 2 веб-архива, `install.sh`, `VERSION`, `SHA256SUMS`, `SHA256SUMS.sig`), описание ссылается на `CHANGELOG.md`.
- [ ] README и `CHANGELOG.md` соответствуют релизу: версия, команды установки и обновления работают с опубликованными артефактами.
- [ ] Проверить, что предыдущая версия лежит в `releases/v<OLD>`, и отметить веху/спринт закрытой в `docs/TZ.md` (§8.3).
- [ ] Сохранить лог сборки/подписи и артефакты для расследования инцидентов.

## 9. Отзыв плохого релиза

Если дефект найден до публикации — удалите staging-каталог и остановитесь: `current` не трогаем. Уже запушенный тег отзываем (`git tag -d v<VER>`, `git push origin :refs/tags/v<VER>`) и удаляем GitHub Release.

Если релиз уже на зеркале, атомарно возвращаем `current` на предыдущую версию, сохраняя плохую копию:

```bash
BAD="$(cat /opt/base200-mirror/current/VERSION)"
OLD="0.0.9"                       # пример: предыдущая версия из releases/v0.0.9
mkdir -p "/opt/base200-mirror/releases/v${BAD}"
cp -a /opt/base200-mirror/current/. "/opt/base200-mirror/releases/v${BAD}/"
cp -a "/opt/base200-mirror/releases/v${OLD}" /opt/base200-mirror/.restore
mv /opt/base200-mirror/.restore /opt/base200-mirror/current
```

Проверьте `VERSION`, `SHA256SUMS` и подпись на зеркале. Клиенты с уже установленным плохим релизом возвращаются явно:

```bash
base200 update --check --mirror /opt/base200-mirror
base200 update --version "$OLD" --mirror /opt/base200-mirror
```

Без `--version` команда видит установленную версию старше доступной и ничего не сделает (`up-to-date`); даунгрейд разрешён только явным `--version`. Подпись восстанавливаемого релиза остаётся действительной — переподписывать `SHA256SUMS` не нужно.

Плохую версию не переиспользуют: исправление выходит как следующий `PATCH` с новым тегом, а в GitHub Release к отозванному тегу добавляют предупреждение (или удаляют релиз). Инцидент и причины записываются в `CHANGELOG.md`; если проверка отсутствовала — добавьте её в гейты (§0).

## Локальная установка и обновление без публикации

```bash
# из дерева: бинарники и install.sh лежат рядом, веб собирается из web/ через Composer
ssh root@base200-dev@orb 'cd /opt/base200 && bash ./install.sh'
# из каталога-зеркала: рядом с install.sh лежат VERSION, <бинарник>-<arch>,
# base200-web-<arch>.tar.gz и (для проверки подписи) SHA256SUMS.sig
bash /opt/base200-mirror/current/install.sh
BASE200_MIRROR=/opt/base200-mirror/current bash install.sh    # то же, но без SCRIPT_DIR
base200 update --mirror /opt/base200-mirror/current
base200 update --check --mirror http://127.0.0.1:8099 --insecure-no-signature
```

`updates.mirror` по умолчанию `https://base200.ru`, переопределяется в `/etc/base200/config.toml` или флагом `--mirror`. Отдельных web-команд нет: `base200 update` обновляет ядро и панель одной операцией.
