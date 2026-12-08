# Base200

CLI/API-инструмент и веб-панель для управления VPS/VDS как хостингом (Ubuntu 24+). Полностью автономный, без платных панелей и внешних серверов лицензий.

## Документы

- [Техническое задание и план разработки](docs/TZ.md) — требования, архитектура, API, разбиение на спринты, релиз 1.0.0.
- [OpenAPI-контракт](docs/openapi.yaml) — реализованные маршруты API, схемы и коды ошибок.
- [ADR 0003](docs/adr/0003-api-auth.md) — auth, RBAC и удалённый TLS.
- [ADR 0004](docs/adr/0004-monitoring.md) — мониторинг и OOM-детектор.
- [ADR 0005](docs/adr/0005-sites-and-presets.md) — сайты и nginx-пресеты.
- [ADR 0006](docs/adr/0006-php-versions.md) — версии PHP, модули и пулы.
- [ADR 0011](docs/adr/0011-backups.md) — бэкапы: tar.gz, степень сжатия, ротация по числу копий, скачивание и удаление архивов.
- [Справочник CLI](docs/cli.md) — все команды и форматы вывода.
- [Выпуск релиза](docs/release.md) — 6 бинарников, подпись `SHA256SUMS`, зеркало `base200-mirror2:8099` и GitHub Release.
- [ADR 0013](docs/adr/0013-webui-system-site.md) и [ADR 0014](docs/adr/0014-admin-db-resilience.md) — системный сайт и отказоустойчивость админки.
- [Возможности панели](docs/features.md) — матрица API/CLI/Web UI после S13.
- [Веб-панель Symfony](docs/webui.md) — системный сайт по умолчанию, структура, стиль, диагностика.
- [S13: скрипты релиза](scripts/release.sh) и [smoke-тест](scripts/smoke.sh).

## Статус разработки

| Спринт | Состояние | Что сдано |
|---|---|---|
| S1 Фундамент | ✅ | daemon, root-хелпер, CLI, SQLite; `curl \| bash` работает с опубликованного зеркала |
| S2 API-ядро | ✅ | argon2id, bearer-токены, RBAC, аудит, jobs, удалённый TLS |
| S3 Мониторинг | ✅ | метрики `/proc`, SSE, OOM-детектор, `base200 monitor/top/events` |
| S4 Сайты | ✅ | vhost'ы, системные пресеты CMS, `nginx -t` + откат |
| S5 PHP | ✅ | реестр 7.2–8.5, Job-установка, отдельные FPM-пулы, модули |
| S6 SFTP | ✅ | владение сайтами, `b2s-*` аккаунты, chroot, `sshd -t` |
| S7 Сервисы | ✅ | redis/memcached/postgresql, Job-установка, конфиги |
| S8 SSL | ✅ | certbot, HTTPS-профиль, deploy-hook, предупреждения |
| S9 Веб-фичи | ✅ | gzip/cache/IP/Auth/maintenance, ufw/fail2ban, cron, логи |
| S10 Бэкапы | ✅ | политики по пользователю, tar.gz с настраиваемой степенью сжатия, ротация по числу копий, скачивание и удаление архивов, восстановление, бэкап панели |
| S11 CLI | ✅ | единая команда `base200`: все Cobra-команды, `--output json/yaml` |
| S12 Web UI | ✅ | системная админка Symfony по умолчанию; CRUD БД, владельцы, токены, Basic Auth, редиректы, диагностика, смена пароля в профиле; проверено в Ubuntu 24.04 ВМ |
| S13 Харденинг и релиз | ✅ | fail-fast установщик, подпись артефактов, CI по тегу, smoke install/upgrade/rollback; версия `0.1.0` |
| S14 Доступ к файлам | ✅ | основной SFTP/SSH по логину аккаунта (`unix_login`, без префикса) и паролю панели; дополнительные FTP-пользователи со своим логином; удаление с завершением процессов; запрет удаления аккаунта с сайтами |

> **Этот README обновляется после каждого спринта:** при сдаче спринта сюда добавляются новые команды, изменения установки и актуальная строка статуса.

## Установка и обновление

Текущая версия — `0.1.0` (см. `VERSION`). Публичный канал — `https://base200.ru`, но там пока ничего не опубликовано. Для разработки поднята ВМ `mirror2`: `python3 -m http.server 8099 --directory /opt/base200-mirror`, IP — `192.168.139.106`. Актуальные артефакты `0.1.0` лежат в `/current`, а по адресу `http://192.168.139.106:8099/install.sh` — dev-копия установщика с дефолтным `BASE200_MIRROR=http://192.168.139.106:8099/current` и разрешённым http. Она эмулирует установку одной командой, как с настоящим доменом, без публикации скрипта на `base200.ru`.

```bash
curl -fsSL https://base200.ru/install.sh | bash                  # публичный канал (пока не опубликован)
base200 update --check                                           # installed/available
base200 update                                                   # ядро + веб, миграции
base200 reboot --yes                                             # мягкая перезагрузка сервера
```

Кнопка «Перезагрузить сервер» на дашборде делает то же самое через локальный API (с подтверждением): хелпер включает нужные модули в автозапуск, затем systemd мягко перезагружает систему. После загрузки страница сама проверит, что модули активны; то же можно сделать командой `base200 status` или `GET /api/v1/system/boot-check`.

### Быстрая установка на чистую ВМ (mirror2 → clean2)

Одна команда внутри ВМ `base200-clean2`:

```bash
curl -fsSL http://192.168.139.106:8099/install.sh | bash
```

То же самое с macOS (установка идёт внутри ВМ):

```bash
ssh root@base200-clean2@orb 'curl -fsSL http://192.168.139.106:8099/install.sh | bash'
```

Проверка:

```bash
ssh root@base200-clean2@orb 'base200 version; base200 status; \
  systemctl is-active base200d base200helper nginx; \
  base200 site list; base200 php versions'
```

IP dev-специфичный: если ВМ `mirror2` пересоздавалась, возьмите новый из `orb list` и поправьте `MIRROR` в dev-копии `/opt/base200-mirror/install.sh` на mirror2 (там же включён `BASE200_ALLOW_HTTP_MIRROR`). Без TTY установщик использует профиль `standard`. Пароль администратора печатается в конце и дублируется в `/root/.base200-admin-password`. Для установки из исходников внутри ВМ см. раздел ниже.

`sudo` нужен только тогда, когда вы вошли обычным пользователем. Если вы уже `root` (как в описанной ниже OrbStack-ВМ), `sudo` можно убрать — скрипт всё равно требует `EUID=0` и сам это проверит. После установки команды `base200` тоже рассчитаны на `root` (или на пользователя, добавленного в группу `base200`): конфиг `/etc/base200/config.toml` имеет режим `0640 root:base200`, а локальный API-сокет — `0660`.

Набор файлов зеркала: `install.sh`, `VERSION`, `SHA256SUMS`, `SHA256SUMS.sig`, бинарники `<имя>-amd64`/`<имя>-arm64` и `base200-web-<arch>.tar.gz`. `install.sh` берёт версию из `VERSION`, проверяет `SHA256SUMS`, подпись `SHA256SUMS.sig` вшитым в скрипт ключом и распаковывает веб с `--no-same-owner`; `base200 update` проверяет тот же `SHA256SUMS.sig` ключом из `cmd/base200/update_pubkey.go` (release.sh сверяет обе копии ключа). При отсутствии сумм/артефакта печатается предупреждение, несовпадение подписи — ошибка; отсутствие подписи у https-зеркала — тоже ошибка (dev: `--insecure-no-signature`). В dev-режиме веб собирается из локального `web/` через Composer.

`install.sh` понимает `--help`, `--mirror URL` (`https://...` или абсолютный путь; `http://localhost:PORT` — только локальный тест) и `--insecure-no-signature` (dev-сборка без ключа). Панель ставится по умолчанию на порт `BASE200_PANEL_PORT` (8080), адрес — `BASE200_PANEL_IP` или первый IP хоста. В пользовательском варианте (`BASE200_PROFILE=custom` или выбор «Пользовательский») порт — отдельный шаг: 8080, 80, 8000 или любой номер вручную; значение проверяется как число 1–65535 и не должно совпадать с портом SSH (22), включённого удалённого API или портами выбранных сервисов (3306/5432/6379/11211). В разделе «Сервисы» занятые порты, включая порт панели, показываются в подсказке поля и не принимаются при сохранении. Установщик fail-fast: критичные apt/systemctl/Composer/миграции прерывают установку; при недоступности `packages.sury.org` он ставит PHP 8.3 из дистрибутива и делает его фактическим `php_default`. Существующий `config.toml` дополняется недостающими ключами с backup. Сгенерированный пароль администратора выводится в конце установки и дублируется в `/root/.base200-admin-password` (0600).

Вариант установки выбирается интерактивно (в `curl | bash` вопросы читаются из `/dev/tty`):

- **Стандартный** — PHP 8.4 (при недоступности 8.3), MySQL, веб-панель, phpMyAdmin/phpPgAdmin, ufw (установлен, но не включён) и fail2ban, certbot.
- **Пользовательский** — пошаговые чек-листы: версии PHP, СУБД, кэш/брокер, веб-инструменты, дополнительные компоненты.

Для неблокирующих установок вариант и выбор задаются переменными окружения: `BASE200_PROFILE=standard|custom`, `BASE200_PHP_VERSIONS="8.4 8.3"`, `BASE200_DATABASES="mysql postgresql"`, `BASE200_CACHE="redis"`, `BASE200_TOOLS="pma pgadmin"`, `BASE200_EXTRAS="security certbot"`; значения проверяются по whitelist. Без TTY используется `standard`.

`base200 status` в терминале печатает короткую строку «работает/не работает» с зелёным/красным статусом; `base200 status --output json` сохраняет машинный формат. Подробности — [docs/cli.md](docs/cli.md) и [docs/release.md](docs/release.md).

## Как поднять виртуалку в OrbStack и установить панель (dev-режим, текущий этап)

Выполняется **на macOS**, где установлен и запущен OrbStack. Go на хосте не нужен — сборка и тесты идут внутри ВМ.

### 1. Создать и запустить ВМ

```bash
orb create ubuntu:24.04 base200-dev
orb start base200-dev
orb list
```

Имя ВМ обязательно с префиксом `base200-`. Если машина `base200-dev` уже есть — просто `orb start base200-dev`.

### 2. Поставить инструменты внутри ВМ

```bash
orb run -m base200-dev -u root bash -c \
  'apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y golang-go git rsync ca-certificates curl'
orb run -m base200-dev -u root go version
```

### 3. Скопировать исходники в ВМ

```bash
ssh root@base200-dev@orb 'mkdir -p /opt/base200'
cd /Users/dmitrymenshikov/Work/hustle/vps-panel2   # путь к вашему клону
rsync -az --exclude .git ./ root@base200-dev@orb:/opt/base200/
```

### 4. Собрать бинарники в ВМ

```bash
ssh root@base200-dev@orb 'cd /opt/base200 && export GOTOOLCHAIN=local && \
  for p in base200 base200d base200helper; do go build -trimpath -o dist/$p ./cmd/$p; done && \
  cp dist/base200* .'
```

Первая сборка скачивает модули Go — нужна сеть. `GOTOOLCHAIN=local` запрещает самовольную загрузку другой версии Go.

### 5. Установить панель

```bash
ssh root@base200-dev@orb 'cd /opt/base200 && bash ./install.sh'
```

Установщик:
- создаёт пользователя/группу `base200`, каталоги `/etc/base200`, `/var/lib/base200`, `/var/log/base200`, `/run/base200`;
- ставит `nginx` (если его нет) и PHP 8.4 из `packages.sury.org` (официальный преемник frozen-PPA `ondrej/php`). При недоступности репозитория он ставит PHP 8.3 из дистрибутива и использует его как `php_default`;
- копирует единственную пользовательскую команду `base200` в `/usr/local/bin`, а внутренние `base200d`/`base200helper` — в `/usr/lib/base200` (вне PATH);
- регистрирует systemd-юниты `base200d.service` (User=base200) и `base200helper.service` (root);
- создаёт первого администратора `admin`; случайный пароль выводится в терминал в конце установки и дублируется в `/root/.base200-admin-password` (0600).

### 6. Проверить установку

```bash
ssh root@base200-dev@orb 'base200 version; base200 status; \
  systemctl is-active base200d base200helper nginx php8.4-fpm; \
  base200 php versions; base200 site list; base200 audit --limit 5'
```

Если `packages.sury.org` недоступен и установлен fallback-вариант PHP 8.3, в этой проверке замените `php8.4-fpm` на `php8.3-fpm`.

Ожидаемо: `base200d`, `base200helper`, `nginx` активны; в реестре PHP 9 версий, 8.4 отмечена как установленная и дефолтная. Если `packages.sury.org` недоступен, установщик откатится на дистрибутивный PHP — тогда дефолтной станет установленная версия 8.3 (это видно в `base200 php versions`).

### 7. Пример сайта (проверить сквозной сценарий)

```bash
ssh root@base200-dev@orb 'base200 site create demo \
  --domain demo.local --preset symfony7 \
  --index-content "<?php echo \"OK \".PHP_VERSION;" && \
  curl -s -H "Host: demo.local" http://127.0.0.1/'
```

Должно вернуть `OK 8.4.x`. Удалить тестовый сайт: `base200 site delete demo`.

### 8. Необязательно: включить удалённый API

```bash
ssh root@base200-dev@orb 'base200 config set api.remote true && \
  systemctl restart base200d && \
  curl -sk https://127.0.0.1:8443/healthz'
```

Логин по TLS:

```bash
ssh root@base200-dev@orb 'PW=$(cat /root/.base200-admin-password); \
  curl -sk -X POST https://127.0.0.1:8443/api/v1/auth/login \
  -H "Content-Type: application/json" \
  -d "{\"username\":\"admin\",\"password\":\"$PW\"}"'
```

### 9. Пересборка после изменений и тесты

```bash
rsync -az --exclude .git ./ root@base200-dev@orb:/opt/base200/
ssh root@base200-dev@orb 'cd /opt/base200 && export GOTOOLCHAIN=local && \
  gofmt -w cmd internal && go test ./internal/... && \
  for p in base200 base200d base200helper; do go build -trimpath -o dist/$p ./cmd/$p; done && \
  cp dist/base200* . && bash ./install.sh'
```

Установщик идемпотентен: повторный запуск останавливает демоны перед удалением старых сокетов, чинит владельца каталогов, добавляет недостающие ключи в `config.toml` (с backup) и перезапускает сервисы, сохраняя данные. Полная проверка установки и обновления — `scripts/smoke.sh`.

### 10. Управление ВМ

```bash
orb stop base200-dev      # остановить, сохранить состояние
orb start base200-dev     # запустить снова
orb delete base200-dev    # удалить, когда тесты закончены
```

Все тестовые ВМ должны начинаться с `base200-` и удаляться после приёмки.

### 11. Dev-зеркало: пересобрать одной командой

Чистая установка идёт не с публичного `base200.ru`, а с локального зеркала в ВМ `base200-mirror2` (`http://192.168.139.106:8099`). После правок в коде пересоберите артефакты и выложите их на зеркало одной командой с macOS-хоста — Go и PHP на хосте не нужны, сборка идёт в Docker:

```bash
bash scripts/dev-mirror.sh            # бинарники + веб-архив + SHA256SUMS, заливка на ВМ, проверка http
ONLY=go  bash scripts/dev-mirror.sh   # только ядро (base200, base200d, base200helper)
ONLY=web bash scripts/dev-mirror.sh   # только веб-панель
```

Скрипт собирает `linux/arm64`-артефакты из текущего дерева, кладёт их в `/opt/base200-mirror/current` на ВМ и обновляет симлинки в корне зеркала. Установка на чистой ВМ:

```bash
curl -fsSL http://192.168.139.106:8099/install.sh | \
  sudo -E env BASE200_MIRROR=http://192.168.139.106:8099 BASE200_ALLOW_HTTP_MIRROR=1 bash
```

`BASE200_ALLOW_HTTP_MIRROR=1` обязателен: установщик по умолчанию требует https. Если зеркало не отвечает — `orb start base200-mirror2`, затем `orb -m base200-mirror2 sudo systemctl status base200-mirror-http`.

## Кратко об архитектуре

- **Ядро:** `base200d` (пользователь `base200`) + `base200helper` (root) с узким RPC по Unix-сокету и проверкой `SO_PEERCRED`. Произвольный exec через хелпер запрещён.
- **API:** единый слой для всех клиентов. Локальный Unix-сокет `/run/base200/api.sock` — доверенные административные вызовы без токена; удалённый HTTPS `:8443` — bearer-токены, RBAC (admin/user), аудит, CORS и IP-allowlist.
- **Пользователь = системный аккаунт:** `base200 user create <name>` создаёт UNIX-пользователя с логином аккаунта (по умолчанию совпадает с логином панели, можно задать `unix_login` при создании), его SFTP/SSH-доступ и делает его владельцем файлов закреплённых сайтов. Все сайты клиента лежат в `/var/www/users/<логин>/sites/<slug>`, поэтому один логин даёт доступ ко всем его сайтам; php-fpm пул сайта работает от этого аккаунта. Пароль панели — он же пароль SFTP/SSH. Дополнительные FTP-пользователи создаются в разделе «SFTP» и необязательны.
- **Единая точка входа в терминале:** `base200` — все CLI-команды для скриптов и аварийного доступа. Отдельных `base200ctl` / `base200tui` нет; daemon и helper — внутренние сервисы в `/usr/lib/base200`, вне PATH.
- **Клиенты 0.1.0:** CLI `base200` и веб-панель Symfony (системный сайт, ставится по умолчанию).
- **Веб-панель:** системный сайт, который нельзя админить из панели; ставится по умолчанию, обновляется вместе с ядром командой `base200 update`. Сессии и UI-настройки — в отдельном SQLite `panel.db`, независимом от БД сайтов.
- **Сайты:** vhost'ы с системными пресетами Symfony/Laravel/WordPress/Drupal; системные и используемые шаблоны защищены от удаления, общие шаблоны клиент только клонирует; применение через `nginx -t` + бэкап + reload + откат.
- **PHP:** реестр 7.2–8.5 с EOL-метками, установка/удаление версий и модулей из панели, отдельный php-fpm pool и настройки на сайт.
- **Бэкапы:** `base200 backup` — политики с расписанием, tar.gz с настраиваемой степенью сжатия gzip (1–9), число копий с физической ротацией старых архивов, скачивание и удаление готовых архивов, восстановление с pre-restore снимком и снимок панели.
- **Безопасность:** веб-фичи сайта, ufw/fail2ban, cron и логи через `base200 feature/security/cron`.
- **SSL:** `base200 ssl` — выпуск/продление/отзыв через certbot, HTTP/2+HSTS, deploy-hook.
- **Сервисы:** `base200 service` — Redis, Memcached, PostgreSQL, MySQL (установка через Job с отображением стадии, конфиг и systemd-статус).
- **Пользователи:** владение сайтами через `user assign/unassign`; системный логин аккаунта — это его SFTP/SSH-доступ ко всем своим сайтам (shell включается галочкой «Доступ по SSH» в карточке, пароль синхронизируется с UNIX, поддерживается публичный ключ). Дополнительные FTP-пользователи — раздел «SFTP»: свой логин, необязательная метка сайта, пароль/ключ, владелец может управлять ими сам. Удаление аккаунта сначала завершает его процессы (`userdel` иначе падает с «currently used by process»), а аккаунт с сайтами удалить нельзя — сначала передайте или удалите сайты.
- **Мониторинг:** метрики `/proc` раз в секунду, кольцевой буфер, SSE, OOM-детектор. Команды: `base200 monitor`, `base200 top`, `base200 events`.
- **S13 сделан:** харденинг установщика, подпись релизных артефактов, CI по тегу и smoke-тесты установки/обновления. Почтовый и DNS-серверы не входят.

См. [полный документ](docs/TZ.md) для деталей и открытых вопросов.
