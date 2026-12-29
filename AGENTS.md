# AGENTS.md — Base200

Автономная панель хостинга для Ubuntu 24+: Go 1.22 (`cmd/`, `internal/`) + Symfony 7.4 / PHP 8.4 (`web/`). Одна версия на всё (`VERSION`, сейчас `0.4.11`).

## Где искать истину

- `openapi.yaml` — контракт API; остальное — код (`cmd/`, `internal/`, `web/`).
- README публичный и минимальный: меняя команды или установку, обнови его; дев-детали (OrbStack, dev-зеркало) в README не возвращаем.
- `.DS_Store`, `app-example/` — неотслеживаемый мусор; `base200/` — статичный лендинг `base200.ru` (пока вне git), `compare/` — макет сравнения. Рабочее приложение — `web/`, а не `app-example/`.

## Хост vs ВМ (главная ловушка)

- На macOS-хосте нет Go и PHP: сборка, тесты, Composer и установка идут внутри OrbStack-ВМ Ubuntu 24.04 с именем `base200-*` (локальный способ проверки панели); `export GOTOOLCHAIN=local`.
- Нет `Makefile` и конфигов линтера/форматтера. Проверка вручную:

  ```bash
  rsync -az --exclude .git ./ root@base200-dev@orb:/opt/base200/
  ssh root@base200-dev@orb 'cd /opt/base200 && export GOTOOLCHAIN=local && \
    gofmt -w cmd internal && go test ./internal/... && \
    for p in base200 base200d base200helper; do go build -trimpath -o dist/$p ./cmd/$p; done && \
    cp dist/base200* . && bash ./install.sh'
  ```

- Фокусный тест: `go test ./internal/store -run TestUserCRUD -v`. PHP-тестов нет; проверка web: `php bin/console lint:twig`, `doctrine:migrations:migrate`, `debug:router`.
- `install.sh` требует `EUID=0`; `base200` работает от root или группы `base200` (конфиг `0640`, сокет `0660`).

## Архитектура, которую не видно по именам

- Три бинарника: `base200` (единственная пользовательская команда, `/usr/local/bin`), `base200d` (демон от `base200`), `base200helper` (root, `/usr/lib/base200`, RPC по Unix-сокету с `SO_PEERCRED`; произвольный exec запрещён). Новые CLI-команды — Cobra в `cmd/base200/*.go`; они ходят в API через `internal/api.Client`, а не в БД напрямую.
- Один API-слой: локальный `/run/base200/api.sock` — доверие без токена; удалённый HTTPS `:8443` включается `api.remote` (bearer, RBAC, аудит). Веб-панель использует только локальный сокет (`web/src/Core/CoreApi.php`) и никогда не подключается к БД сайтов.
- SQLite ядра `/var/lib/base200/base200.db` (modernc.org/sqlite, без CGO); сессии/2FA панели — отдельный `/var/lib/base200/panel.db`.
- Панель — системный сайт `/usr/share/base200/web`, пул `base200-panel`, vhost `panel.domain`; не запись в `sites`. Нет `base200 web *` и `--with-web`; `base200 update` обновляет ядро и веб одной операцией.
- Новый раздел панели = запись в `web/src/Resource/ResourceRegistry.php` + `web/config/domains/<domain>_services.yaml`, общие Twig-шаблоны; отдельный контроллер не нужен.

## Релизные заметки (CHANGELOG)

- Раздел версии в `CHANGELOG.md` пишется для пользователя панели: что изменилось в работе, без внутренних деталей реализации (`os.Stat`, root-helper, пути `/etc/...`, имена функций и т.п.).
- Хорошо: «Исправлена ошибка установки SSL-сертификата для панели управления».
- Плохо: «Панель переключает nginx-vhost на сертификат, проверка наличия файлов идёт через root-helper, а не os.Stat от имени демона».

## Изменения данных и сидов

- Миграции ядра встраиваются: добавить `internal/store/schema_vN.sql`, включить его в `//go:embed` и увеличить `schemaVersion`; применяются при `Open()` через `PRAGMA user_version`.
- Системные пресеты и реестр PHP сидируются из бинарника при старте демона (`sites.SeedPresets`, `phpversions.Seed`): менять надо код, не БД. Откат/обновление: `base200 preset restore-defaults`, `base200 php versions --refresh` (endoflife.date).
- Миграции панели — `web/migrations/Version*.php` (Doctrine); применяет установщик и `base200 update` (`APP_ENV=prod php bin/console doctrine:migrations:migrate`).

## Эксплуатационные нюансы

- Цвет отключается `NO_COLOR`; для скриптов `--output json|yaml`.
- SSL/HTTP-01: webroot — `/var/www/base200-acme` (`internal/paths.AcmeWebroot`). Каталог обязан быть вне `/var/lib/base200` (`0750 base200:base200`, www-data не имеет права входа — любой challenge отвечает 403 при формально верном vhost). `return 301` в vhost допустим только внутри `location /`: server-level `return` выполняется в фазе server-rewrite до выбора location и съедает `/.well-known/acme-challenge/`. Домен панели выпускается тем же webroot: блок на :80 пишет ядро (`base200-panel-acme.conf`), 443-блок (`base200-panel-tls.conf`) появляется после выпуска.
- Дефолт PHP 8.4; при `503` от `ppa:ondrej/php` установщик откатывается на 8.3. `process_control_timeout=10` в FPM и фоновый job `php.fpm.reload` защищают панель от 502 при применении сайта — не делай reload FPM внутри HTTP-запроса.
- Зеркало `https://release.base200.ru`: `VERSION` без `v`, бинарники `<имя>-<arch>`, `base200-web-<arch>.tar.gz`, `SHA256SUMS`; отсутствие сумм/артефакта — предупреждение, не ошибка; GPG пока нет. Релиз — тег `v<VER>` (совпадает с `VERSION`) в `main`: `.github/workflows/release.yml` собирает 6 бинарников (`CGO_ENABLED=0`, `-ldflags -X internal/build.{Version,Commit,Date}`), два веб-архива, `SHA256SUMS`, подписывает секретом `BASE200_SECRET` и публикует GitHub Release.
- Неинтерактивная установка: `BASE200_PROFILE=standard|custom`, `BASE200_PHP_VERSIONS`, `BASE200_DATABASES`, `BASE200_CACHE`, `BASE200_TOOLS`, `BASE200_EXTRAS`, `BASE200_MIRROR` / `--mirror`; без TTY — `standard`.
- Smoke-проверка: `base200 version; base200 status; systemctl is-active base200d base200helper nginx php8.4-fpm; base200 site list; base200 php versions`. Тестовый сайт: `base200 site create demo --domain demo.local --preset symfony7 --index-content '<?php echo "OK";'`, затем `curl -s -H 'Host: demo.local' http://127.0.0.1/`; удалить `base200 site delete demo`. Тестовые ВМ удалять (`orb delete base200-*`).
