# CLI: справочник команд

Все команды работают через локальный API по Unix-сокету. Общие флаги:

- `--config <path>` — путь к `config.toml` (по умолчанию `/etc/base200/config.toml`);
- `--output table|json|yaml` — формат вывода для списков (где поддерживается);
- `base200 completion bash|zsh|fish` — автодополнение.

## Система

| Команда | Назначение |
|---|---|
| `base200 version` | версия сборки |
| `base200 status` | статус daemon, helper, БД |
| `base200 config get [key]` / `set <key> <value>` | конфигурация |
| `base200 update [--check] [--mirror M] [--version X]` | обновление ядра **и веб-панели** одной операцией: подпись → бинарники → веб → миграции → reload |
| `base200 reboot [--yes]` | мягкая перезагрузка сервера: хелпер включает в автозапуск нужные модули, затем `systemctl reboot`. Без `--yes` задаётся подтверждение |
| `base200 uninstall [--yes] [--keep-data]` | полное удаление: службы, бинарники, веб-панель, nginx/php-fpm, все записи (сайты, БД, пользователи, бэкапы), файлы сайтов и данные панели. Без `--yes` задаётся подтверждение; `--keep-data` сохраняет данные; `--delete-data` сохранён как устаревший синоним |
| `base200 job list` / `job status <id>` | список и детали фоновых заданий (установка сервисов, бэкапы, применение сайтов) |
| `base200 audit [--limit N]` | журнал аудита |
| `base200 monitor [--once] [--interval N]` / `top` / `events` | мониторинг, OOM-события |

### `base200 update`: флаги и коды выхода

- `--mirror M` — переопределить `updates.mirror`: `https://...` или абсолютный путь каталога (локальное dev-зеркало). Для loopback `http://127.0.0.1:PORT` дополнительно требуется `--insecure-no-signature`; `http://` на удалённом хосте отвергается.
- `--check` — только сравнить installed/available, ничего не меняя. Код выхода **10** означает «доступно обновление» (удобно в скриптах), **0** — уже актуальна; остальные ошибки — **1**.
- `--version X` — установить явно указанную версию, в том числе выполнить downgrade (например, откат на `vPrev` после неудачного обновления). Требует доступности артефактов этой версии на зеркале.
- `--insecure-no-signature` — только для локального dev-зеркала: пропустить проверку `SHA256SUMS.sig`, но оставить проверку `SHA256SUMS`.

Обновление проверяет подпись и контрольные суммы, заменяет бинарники и веб-пакет (сохраняя `.env.local`), применяет миграции и перезапускает сервисы. Долгие операции на сервере видны через `base200 job list` / `base200 job status <id>`. Детали публикации артефактов — [docs/release.md](release.md).

### `base200 reboot`: мягкая перезагрузка

Хелпер по фиксированному списку включает в автозапуск `base200d`, `base200helper`, `nginx`, `ssh`, `fail2ban`, `cron`, пул PHP по умолчанию и все установленные через панель версии PHP/сервисы, затем планирует `systemctl reboot`. Произвольные команды через сокет хелпера недоступны. Действие пишется в аудит как `system.reboot`. После загрузки проверить модули можно через `GET /api/v1/system/boot-check` (страница ожидания в панели делает это автоматически).

## Пользователи и доступ

| Команда | Назначение |
|---|---|
| `base200 user list/create/passwd/enable/disable/delete` | управление аккаунтами. `create [--unix-login <login>]` дополнительно создаёт системного пользователя (по умолчанию логин = логин панели) и SFTP/SSH-доступ; в ответе указаны системный пользователь и пароль |
| `base200 user assign <user> <site>` / `unassign` | владение сайтами |
| `base200 sftp list/create/enable/disable/delete` | дополнительные FTP-пользователи: свой логин (`--username`, без обязательного префикса), необязательный сайт-метка, пароль/ключ, chroot в домашний каталог владельца |

## Сайты, PHP, SSL

| Команда | Назначение |
|---|---|
| `base200 site list/create/apply/delete` | виртуальные хосты |
| `base200 site update <name\|id> --active\|--inactive` | включить/отключить сайт (vhost nginx публикуется или снимается) |
| `base200 site usage <name\|id> [--window 1h\|24h\|7d\|30d] [--min-requests N] [--limit N]` | скорость ответа сайта (avg/p95/max) и самые медленные страницы; `--output json` отдаёт серию и таблицу целиком |
| `base200 site create <name> --domain ... --preset ... --php ... --owner ID --php-setting k=v` | создание сайта; владелец один, файлы и группа принадлежат его системному аккаунту (без `--owner` — первый активный администратор) |
| `base200 preset list/duplicate/delete/restore-defaults` | nginx-пресеты |
| `base200 php versions [--refresh]`, `install/default/enable/disable`, `modules`, `module install/enable/disable/remove` | версии и модули PHP |
| `base200 ssl list/issue/renew/revoke/deploy-hook` | сертификаты certbot |

## Сервисы, безопасность, бэкапы

| Команда | Назначение |
|---|---|
| `base200 service list/install/remove/start/stop/restart/config` | Redis, Memcached, PostgreSQL |
| `base200 feature list/set <site> --enable/--disable` | веб-фичи сайта |
| `base200 security banned`, `security ufw <action> [port]` | fail2ban и файрвол |
| `base200 cron list/add/edit/delete` | расписание команд (edit меняет расписание, команду и enabled) |
| `base200 backup policy-add/policies/run/list/restore/delete/panel` | бэкапы сайтов и панели; `policy-add` принимает `--site` и `--db` (повторяемые, базы PostgreSQL/MySQL выгружаются SQL-дампом), `--retention` (число копий) и `--compression` (уровень gzip 1–9); `delete <id>` удаляет архив с диска |


## Базы данных и доступ (S12)

| Команда | Назначение |
|---|---|
| `base200 db create NAME [--engine postgresql|mysql] [--owner ID]` | создать БД (Redis — только сервис кэша, логических БД нет) |
| `base200 db list` | список баз (ID, имя, движок, владелец, статус) |
| `base200 db dump <name\|id>` | SQL-дамп в `/var/lib/base200/backups` (выводит путь к файлу; `--output json` — `{database, path}`) |
| `base200 db restore <name\|id> <dump.sql>` | залить SQL-дамп в БД; принимаются только `.sql`-файлы из `/var/lib/base200/backups` (остальные пути отклоняются с `bad_request`) |
| `base200 db user-add DB_ID --username USER --password PASS` | создать пользователя БД (пароль показывается один раз) |
| `base200 db user-list DB_ID` | пользователи БД |
| `base200 db delete ID` | удалить БД |
| `base200 token list USER_ID` / `token issue USER_ID [--name N] [--ttl H]` | управление bearer-токенами |
| `base200 basic-auth list SITE_ID` / `add SITE_ID --user U --password P` | пользователи Basic Auth сайта |
| `base200 redirect list SITE_ID` / `add SITE_ID --from /path --to URL [--code 301]` / `delete ID` | правила редиректов |

## Веб-панель

Веб-панель — системный сайт Symfony, который ставится по умолчанию и обновляется вместе с ядром командой `base200 update`. Отдельных команд `base200 web install|update|status` нет. См. [docs/webui.md](webui.md).
