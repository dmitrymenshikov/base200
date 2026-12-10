# Разработка

Пользователю этот документ не нужен: установка описана в [README](../README.md). Здесь — сборка из дерева, тестовые ВМ и dev-зеркало.

На macOS-хосте нет Go и PHP, поэтому сборка, тесты, Composer и установка идут внутри OrbStack-ВМ Ubuntu 24.04. Имя ВМ обязательно с префиксом `base200-`.

```bash
orb create ubuntu:24.04 base200-dev
orb run -m base200-dev -u root bash -c \
  'apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y golang-go git rsync ca-certificates curl'
```

`export GOTOOLCHAIN=local` — дистрибутивный Go 1.22 и больше ничего не докачивает.

## Цикл: скопировать, проверить, поставить

```bash
rsync -az --exclude .git ./ root@base200-dev@orb:/opt/base200/
ssh root@base200-dev@orb 'cd /opt/base200 && export GOTOOLCHAIN=local && \
  gofmt -w cmd internal && go test ./internal/... && \
  for p in base200 base200d base200helper; do go build -trimpath -o dist/$p ./cmd/$p; done && \
  cp dist/base200* . && bash ./install.sh'
```

Фокусный тест: `go test ./internal/store -run TestUserCRUD -v`. Всё это одной командой из клона делает `sudo bash scripts/from-source.sh` — он собирает бинарники и запускает установщик. Тестов на веб-панель нет, проверка — линтеры и миграции:

```bash
ssh root@base200-dev@orb 'cd /opt/base200/web && php bin/console lint:twig && \
  php bin/console lint:yaml config && APP_ENV=prod php bin/console doctrine:migrations:migrate --no-interaction && \
  php bin/console debug:router'
```

Сквозная проверка на установленной панели:

```bash
ssh root@base200-dev@orb 'base200 version; base200 status; \
  systemctl is-active base200d base200helper nginx php8.4-fpm; \
  base200 php versions; base200 site list; base200 audit --limit 5'
```

Если `packages.sury.org` недоступен и установщик взял PHP 8.3 из дистрибутива, замените `php8.4-fpm` на `php8.3-fpm`.

Пример сайта:

```bash
ssh root@base200-dev@orb 'base200 site create demo \
  --domain demo.local --preset symfony7 \
  --index-content "<?php echo \"OK \".PHP_VERSION;" && \
  curl -s -H "Host: demo.local" http://127.0.0.1/'
```

Должно вернуть `OK 8.4.x`; удалить — `base200 site delete demo`.

Удалённый API (необязательно):

```bash
ssh root@base200-dev@orb 'base200 config set api.remote true && \
  systemctl restart base200d && curl -sk https://127.0.0.1:8443/healthz'
```

`install.sh` идемпотентен: повторный запуск останавливает демоны перед удалением сокетов, чинит владельца каталогов, дописывает недостающие ключи в `config.toml` с backup и перезапускает сервисы, сохраняя данные.

## Dev-зеркало

Чистая установка проверяется не с публичного канала, а с локального зеркала в ВМ `base200-mirror2`: `python3 -m http.server 8099 --directory /opt/base200-mirror`, артефакты — в `/current`. Пересобрать и выложить одной командой с macOS-хоста (сборка идёт в Docker, Go и PHP на хосте не нужны):

```bash
bash scripts/dev-mirror.sh            # бинарники + веб-архив + SHA256SUMS, заливка на ВМ
ONLY=go  bash scripts/dev-mirror.sh   # только ядро
ONLY=web bash scripts/dev-mirror.sh   # только веб-панель
```

Установка на чистой ВМ:

```bash
curl -fsSL http://192.168.139.106:8099/install.sh | \
  sudo -E env BASE200_MIRROR=http://192.168.139.106:8099 BASE200_ALLOW_HTTP_MIRROR=1 bash
```

`BASE200_ALLOW_HTTP_MIRROR=1` обязателен: по умолчанию установщик требует https. IP dev-зеркала меняется при пересоздании ВМ — актуальный в `orb list`, поправить `MIRROR` в `/opt/base200-mirror/install.sh`. Если зеркало не отвечает: `orb start base200-mirror2`, лог — `orb -m base200-mirror2 sudo systemctl status base200-mirror-http`.

## Приёмка

Полный сценарий install → сайт → update → rollback на чистой ВМ:

```bash
PREV_VERSION=0.0.9 CLEANUP=1 bash scripts/smoke.sh
```

Релиз собирается и подписывается по [docs/release.md](release.md).

## Управление ВМ

```bash
orb stop base200-dev      # остановить, сохранить состояние
orb start base200-dev     # запустить снова
orb delete base200-dev    # удалить после приёмки
```

Тестовые ВМ после приёмки удаляются.
