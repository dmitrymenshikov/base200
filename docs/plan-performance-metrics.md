# План: метрики скорости сайтов (перцентили, страницы, история 30 дней)

Статус-легенда: `[ ]` — не начато, `[~]` — в работе, `[x]` — сделано и проверено.

## Решения

- Формат `base200_usage` расширяется полями `$request_method $request_uri $upstream_response_time`
  (старые 4-польные строки в логе парсятся как раньше).
- Перцентили считаются по фиксированной гистограмме длительностей (50 мс, 100, 200, 500 мс,
  1 с, 2 с, 5 с, >5 с) — 8 счётчиков на бакет; плюс `max`, `upstream_us`.
- Разрез по страницам: путь = `$request_uri` без query, схлопнутые числовые/id-сегменты;
  агрегация по часам, top-K путей на сайт за час (K=100), остальные сворачиваются в `*`.
- Горизонт хранения — **30 дней** (глобальная константа; переключатель per-site — позже).
  Минуты хранятся 48 часов, часы и пути — 30 дней.
- Персистентность — SQLite ядра (`schema_v24.sql`); запись upsert'ом текущих бакетов раз в 30 с,
  при старте демона история загружается обратно в память, так что перезагрузка график не обнуляет.
- График — серверный SVG по образцу дашборда (`MetricsSnapshot::chart()`), без JS-библиотек.

## Часть A — реализуем сейчас

### A1. Формат nginx usage-лога v3 и самообновление конфига
- [x] `internal/siteusage`: константы пути `/etc/nginx/conf.d/base200-usage.conf` и текста формата.
- [x] `install.sh` пишет тот же формат (единый текст с константой).
- [x] Демон при старте сверяет `/etc/nginx/conf.d/base200-usage.conf` с эталоном; при расхождении
  пишет через helper (`WriteConfig`), `NginxTest` + `NginxReload`. Старые установки чинятся при `base200 update`.
- [x] Проверка: `gofmt`, сборка, ручной прогон/юнит на рендер конфига.

### A2. Коллектор: гистограммы, p95/max, upstream, разрез по страницам
- [x] `Buckets`: гистограмма `[8]int64`, `MaxMicros`, `UpstreamMicros`; `AvgMillis()`, `PercentileMillis(q)`, `MaxMillis()`, `UpstreamMillis()`.
- [x] Парсер строки v3 (7 полей), совместимость со старыми 4-польными строками.
- [x] Нормализация `$request_uri` (без query, numeric/uuid→`*`, лимит длины).
- [x] `paths[siteID][hour][path]`: top-K (100) на час, остальное в `*`; в памяти только текущий и прошлый час (история — из БД).
- [x] Окно `30d` в `Windows`; `Stats` отдаёт дополнительно `p95_ms`, `max_ms`, `upstream_avg_ms`.
- [x] Тесты: минимум — p95/гистограмма, нормализация путей, top-K свёртка, совместимость форматов.

### A3. Хранилище: миграция v24 и методы
- [x] `internal/store/schema_v24.sql`: `site_usage_buckets(site_id, resolution, bucket_start, requests, errors_4xx,
  errors_5xx, bytes, duration_us, max_us, upstream_us, hits)` + уникальный индекс;
  `site_path_usage(site_id, bucket_start, path, ... те же поля ...)` + PK `(site_id, bucket_start, path)`.
- [x] `internal/store/usage.go`: upsert бакетов (сайт и пути), выборка серий, агрегация top-путей
  (SUM/MAX + GROUP_CONCAT гистограмм), prune по порогам (минуты 48 ч, часы/пути 30 дней).
- [x] `schemaVersion = 24`, включить файл в `go:embed`.
- [x] Тест хранилища: запись → выборка → prune.

### A4. Персистентность в коллекторе
- [x] Интерфейс хранилища в `siteusage` (без импорта `store`), nil-safe для тестов.
- [x] Flush раз в 30 с: upsert текущих минутных/часовых бакетов сайтов и путей текущего часа
  (пути — delete+insert часа в транзакции, чтобы не копились вытесненные из top-K).
- [x] Загрузка истории при старте: 30 дней часов и последний час минут в память; prune памяти под 30 дней.
- [x] Фоновая чистка БД (раз в час) по горизонту 30 дней.
- [x] Wiring в `cmd/base200d/main.go`.

### A5. API и CLI
- [x] `GET /api/v1/sites/{id}/usage/series?window=1h|24h|7d|30d` — точки
  `{time, requests, errors_4xx, errors_5xx, bytes, avg_ms, p95_ms, max_ms, upstream_avg_ms}`, zero-fill пропусков.
- [x] `GET /api/v1/sites/{id}/usage/paths?window=...&limit=20` — top путей:
  `{path, requests, errors_5xx, avg_ms, p95_ms, max_ms, upstream_avg_ms}`.
- [x] `/api/v1/sites/usage` и `/api/v1/sites/{id}/usage` — добавить `p95_ms`, `max_ms`, `upstream_avg_ms`, окно `30d`.
- [x] Доступ: клиент видит только свои сайты (как в существующих обработчиках).
- [x] CLI `base200 site usage <site> [--window 1h|24h|7d|30d] [--paths] [--output json|table]`.
- [x] `docs/openapi.yaml` и `docs/cli.md` обновлены.

### A6. Веб-панель: карточка «Скорость загрузки» на странице сайта
- [x] `ResourceController::detail()`: `?usage_window=` (1h/24h/7d/30d, по умолчанию 24h), запросы series + paths.
- [x] `web/src/Resource/UsageChart.php`: серверный SVG (avg и p95, подписи времени, zero-fill).
- [x] `admin/site/detail.html.twig`: табы периода, сводка (запросы, avg, p95, max, 5xx), SVG-график,
  таблица «Самые медленные страницы» (limit 10); подпись-сноска про серверное время nginx.
- [x] Стили в `web/public/admin/admin.css`.
- [x] Проверка: `php bin/console lint:twig` (в ВМ), `gofmt`, `go test ./internal/...`, сборка.

### A7. Документация
- [x] `docs/webui.md`: блок метрик на странице сайта (если там описан detail), формат лога/горизонт.
- [x] Обновить `AGENTS.md`-факты при необходимости (версия схемы / путь usage-конфига) — только если затронуто.

## Часть B — бэклог (не сейчас, по согласованию)

- [x] B1. `base200 db dump|restore` в CLI; ограничить путь restore каталогом бэкапов.
- [ ] B2. `base200 site update --inactive|--active` (отключение сайта из CLI).
- [ ] B3. `base200 backup policy-add --db <id>` (бэкап баз из CLI).
- [ ] B4. Переключатель горизонта хранения метрик per-site.
- [ ] B5. Вывод текущей версии панели в интерфейсе (где-нибудь в шапке/сайдбаре/профиле; источник — версия сборки ядра).

MCP исключён из плана.
