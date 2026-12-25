# Changelog

Формат — [Keep a Changelog](https://keepachangelog.com/ru/1.1.0/), версионирование — [SemVer](https://semver.org/lang/ru/). Версия в `VERSION` пишется без `v`, тег — с `v`.

## [0.1.0] — 2026-12-10

Первый публичный релиз: ядро, CLI и веб-панель, установка одной командой на Ubuntu 24.04.

### Добавлено

- Ядро: `base200d` (пользователь `base200`) и `base200helper` (root) с RPC по Unix-сокету и проверкой `SO_PEERCRED`.
- API: локальный `/run/base200/api.sock` без токена, удалённый HTTPS с bearer-токенами, RBAC, аудитом, CORS и IP-allowlist.
- CLI `base200`: единая точка входа для всех операций, `--output json|yaml`, `NO_COLOR`.
- Сайты: nginx-vhost, системные пресеты Symfony/Laravel/WordPress/Drupal, применение через `nginx -t` с откатом.
- PHP: реестр 7.2–8.5 с EOL-метками, установка версий и модулей, отдельный FPM-пул на сайт.
- Пользователи: аккаунт панели как системный пользователь, SFTP/SSH, владение сайтами, дополнительные FTP-пользователи.
- Сервисы: MySQL, PostgreSQL, Redis, Memcached — установка через Job с отображением стадии.
- SSL: certbot, HTTP/2, HSTS, deploy-hook.
- Бэкапы: политики с расписанием, tar.gz со степенью сжатия 1–9, ротация по числу копий, восстановление с pre-restore снимком, снимок панели.
- Мониторинг: метрики `/proc` раз в секунду, SSE, OOM-детектор, `monitor`/`top`/`events`.
- Веб-фичи сайтов, ufw/fail2ban, cron, логи.
- Веб-панель Symfony как системный сайт, сессии и настройки в отдельном `panel.db`.
- Установщик: профили «Стандартный»/«Пользовательский», неинтерактивные переменные, fail-fast, идемпотентный повторный запуск.
- Релиз: 6 бинарников (3 программы × amd64/arm64), веб-архивы, `SHA256SUMS` с подписью `SHA256SUMS.sig`, `base200 update` с проверкой подписи и откатом по `--version`.
- Удаление: `base200 uninstall` убирает службы, бинарники, веб-панель, nginx/php-fpm, записи и файлы; `--keep-data` сохраняет данные.

[0.1.0]: https://github.com/dmitrymenshikov/base200/releases/tag/v0.1.0
