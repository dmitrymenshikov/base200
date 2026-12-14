# Base200

Автономная панель хостинга для Ubuntu 24+: сайты, PHP, базы данных, SSL, бэкапы и мониторинг на одном сервере. Одна команда установки, CLI `base200` и веб-панель на Symfony. Без облака, внешних сервисов и серверов лицензий.

Текущая версия — `0.1.0` ([`VERSION`](VERSION)).

## Возможности

- **Сайты:** nginx-vhost с пресетами Symfony, Laravel, WordPress, Drupal; применение через `nginx -t` с бэкапом и откатом.
- **PHP:** реестр 7.2–8.5 с EOL-метками, установка версий и модулей, отдельный FPM-пул на сайт.
- **Пользователи:** аккаунт панели = системный пользователь; SFTP/SSH ко всем его сайтам, владение файлами, дополнительные FTP-пользователи.
- **Базы и кэш:** MySQL, PostgreSQL, Redis, Memcached.
- **SSL:** выпуск, продление и отзыв через certbot, HTTP/2 и HSTS.
- **Бэкапы:** политики с расписанием, tar.gz со степенью сжатия 1–9, ротация по числу копий, восстановление с pre-restore снимком.
- **Мониторинг:** метрики `/proc` раз в секунду, SSE, OOM-детектор.
- **Сервер:** ufw/fail2ban, cron, логи, веб-фичи сайтов (gzip, кэш, IP-фильтр, Basic Auth, maintenance).
- **API:** локальный Unix-сокет без токена для CLI и панели, удалённый HTTPS с bearer-токенами, RBAC и аудитом.

## Требования

- Ubuntu 24.04 LTS и новее, x86-64 или ARM64.
- Чистый сервер, root-доступ, от 1 CPU и 1 GB RAM.
- Открыты 22, 80, 443 и порт панели (по умолчанию 8888, https с самоподписанным сертификатом).

## Установка с GitHub

Go и Composer на сервере не нужны: установщик берёт подписанные артефакты из GitHub Releases.

```bash
curl -fsSL https://github.com/dmitrymenshikov/base200/releases/latest/download/install.sh \
  | sudo env BASE200_MIRROR=https://github.com/dmitrymenshikov/base200/releases/latest/download bash
```

Нужна конкретная версия — замените `latest/download` на `download/v0.1.0`: `latest` отдаёт только последнюю, а откат (`base200 update --version`) работает лишь по адресу с тегом. Установленная так панель обновляется с того же канала (`base200 update`).

### Из исходников: без git и без клона

Если релиза ещё нет или нужна сборка из кода тега/ветки — на сервере достаточно Go 1.22+, веб-панель установщик соберёт через Composer:

```bash
sudo apt-get install -y golang-go
mkdir -p /tmp/base200-src
curl -fsSL https://github.com/dmitrymenshikov/base200/archive/refs/tags/v0.1.0.tar.gz \
  | sudo tar -xz -C /tmp/base200-src --strip-components=1
sudo bash /tmp/base200-src/scripts/from-source.sh
```

Ветка вместо тега — `archive/refs/heads/main.tar.gz`. Подписи у такого пути нет: доверие к коду строится на теге и репозитории. Канал обновлений в обоих случаях пишется в `updates_mirror`: при установке из релиза — адрес релиза, из архива — `https://base200.ru`.

Клон дерева, OrbStack, dev-зеркало и тесты — [docs/development.md](docs/development.md).

### Что ставится

По умолчанию — профиль «Стандартный»: PHP 8.4 (при недоступности `packages.sury.org` — 8.3 из дистрибутива), MySQL, веб-панель, phpMyAdmin и phpPgAdmin, certbot, ufw (установлен, но не включён), fail2ban. В интерактивном режиме можно выбрать «Пользовательский» и отметить версии PHP, СУБД, кэш и инструменты. Для автоматизации есть переменные `BASE200_PROFILE`, `BASE200_PHP_VERSIONS`, `BASE200_DATABASES`, `BASE200_CACHE`, `BASE200_TOOLS`, `BASE200_EXTRAS`; без TTY используется `standard`.

Установщик идемпотентен, понимает `--help` и `--mirror URL`, требует `root` и падает сразу, если ломается критичный шаг (apt, systemd, Composer, миграции).

## После установки

Панель — `https://<IP>:8888` (самоподписанный сертификат, браузер предупредит), логин `admin`. Пароль печатается в конце установки и дублируется в `/root/.base200-admin-password` (0600); смените его в профиле.

```bash
base200 status                     # ядро, демоны, БД
base200 site list                  # сайты и их пулы
base200 site create demo --domain demo.local --preset symfony7
base200 php versions               # реестр PHP и что установлено
base200 user create alice          # аккаунт панели + системный пользователь
base200 backup list                # архивы и политики
base200 monitor                    # метрики в терминале
base200 --help                     # все команды
```

`--output json|yaml` — машинный формат для скриптов, `NO_COLOR` отключает цвет.

## Обновление

```bash
base200 update --check    # installed/available, код выхода 10 — есть обновление
base200 update            # ядро + веб-панель, миграции, перезапуск
base200 update --version 0.1.0 --mirror https://github.com/dmitrymenshikov/base200/releases/download/v0.1.0
```

Канал обновления — `updates_mirror` в `/etc/base200/config.toml`, по умолчанию тот, с которого ставили. Каждый релиз подписан: `SHA256SUMS.sig` проверяется вшитым публичным ключом, откат — только явным `--version`. Удаление панели — `base200 uninstall` (`--keep-data` сохраняет данные).

## Документация

| Документ | О чём |
|---|---|
| [docs/cli.md](docs/cli.md) | все команды и флаги CLI |
| [docs/features.md](docs/features.md) | матрица возможностей API / CLI / Web UI |
| [docs/webui.md](docs/webui.md) | веб-панель: структура, стиль, диагностика |
| [docs/openapi.yaml](docs/openapi.yaml) | контракт API |
| [docs/TZ.md](docs/TZ.md) | техническое задание и архитектура |
| [docs/release.md](docs/release.md) | сборка, подпись и публикация релиза |
| [docs/development.md](docs/development.md) | сборка из дерева, тестовые ВМ, dev-зеркало |

## Обратная связь

Ошибки и предложения — в GitHub Issues. Об уязвимостях, пожалуйста, приватно через GitHub Security Advisories, а не публичным issue.
