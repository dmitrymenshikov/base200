#!/usr/bin/env bash
# Base200 installer. The public path is `curl https://base200.ru/install.sh | bash`;
# until artifacts are published the script stays self-contained and works from a
# copied file (development mode).
set -euo pipefail

# The release version is read from VERSION (local file or mirror); an explicit
# BASE200_VERSION is only an emergency override for a custom build.
BASE200_VER="${BASE200_VERSION:-}"
MIRROR="${BASE200_MIRROR:-https://release.base200.ru}"
BIN_DIR="${BASE200_BIN_DIR:-/usr/local/bin}"
# Only `base200` is a user-facing command; daemon and helper are services.
LIB_DIR="/usr/lib/base200"
# In `curl ... | bash` mode BASH_SOURCE is not a file: there is no local
# directory to look for binaries/checksums, so leave SCRIPT_DIR empty.
SCRIPT_DIR=""
if [[ -n "${BASH_SOURCE[0]:-}" && -f "${BASH_SOURCE[0]}" ]]; then
  SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi
BINARIES=(base200 base200d base200helper)
# Release signing public key. The matching private key stays offline; every
# published SHA256SUMS is signed with it. This copy must match the key compiled
# into `base200 update` (cmd/base200/update_pubkey.go) — scripts/release.sh
# compares both before publishing.
BASE200_RELEASE_PUBKEY='-----BEGIN PUBLIC KEY-----
MIICIjANBgkqhkiG9w0BAQEFAAOCAg8AMIICCgKCAgEA87kLdUbel5k29WGXMwE8
PmjlKkus0QEGvOPrHtjSf1ZQNONNYkr+dPkGl8bken9RuTDFm8jYyqS5vkCyBetQ
3ZyynMjoKxNjT3QKfkZubFPKJzvfPP5u6o/i/1ZjC+D2R1uIp4jwWGeb9iGohZZM
Iwd8Y/to2+wbIxbEj9Vf5r5LwhnuohLjvVYRf2EWDdpSo1e+I0lWRrMzvuwvrYyU
9RZnswtVFeQTShGMUatBsQ00oGiam/rl2IOE1aDR2RNzB5dS4y8aQPoISG0psFXi
wlP3JehPh37vPbfWFCXL+G++yFx/IH6pd7lejRtPJibrfD3Yfu3Xx7ChC/MzbJbt
Ruc6S6tYmzIWxXj9NZpMZZEBSzArvsMPPcOB8mIHdI4CLdiQ6yQXHyDHocwgyb/W
A3izymrugeS2lNGDfolCTPg7qsewDglT63eI+L/lKebSOy6n0VR4esv1MdjZ2eTG
DVkC2wTLyrKNlhMG57MhkHsKJBGNAFnZOe6DrMzeIdRm93xujAXCKU61bOjassQk
CEnJsl1l0E2COO745Msrr44l01ovKpnLRrqMFl0CN2nio8Yziau4kre5niFZxwl3
8RJzJiI446jX0FLlLqxAtzfIrq/cz4kNXQs9f2YbFyTCGAL3psFK9jcXEX427FGh
Ria7ftmRWkTCxrgVVgIhl1cCAwEAAQ==
-----END PUBLIC KEY-----'
INSECURE_NO_SIGNATURE="${BASE200_INSECURE_NO_SIGNATURE:-}"
PANEL_PORT="${BASE200_PANEL_PORT:-8888}"
# HTTP-01 webroot: certbot пишет сюда challenge-файлы, nginx отдаёт их от имени
# www-data. Значение обязано совпадать с internal/paths.AcmeWebroot — расхождение
# ловит тест internal/paths (каталог в /var/lib/base200 отдавал бы 403).
ACME_WEBROOT="/var/www/base200-acme"
PANEL_IP="${BASE200_PANEL_IP:-$(hostname -I 2>/dev/null | awk '{print $1}')}"
[[ -n "$PANEL_IP" ]] || PANEL_IP="127.0.0.1"
# Cleanup state is global so EXIT/INT/TERM can always undo it.
WORKDIR=''
ENV_LOCAL_TMP=''
SPIN_PID=''
UI_OLDSTTY=''
local_file() { [[ -n "$SCRIPT_DIR" && -f "${SCRIPT_DIR}/$1" ]]; }
# copy_mirror NAME DEST copies a file from a directory mirror. Absolute paths
# are the local-install path (BASE200_MIRROR=/opt/base200-mirror); curl cannot
# fetch those, which used to make the documented bootstrap fail.
copy_mirror() {
  [[ "$MIRROR" == /* && -f "${MIRROR%/}/$1" ]] || return 1
  cp "${MIRROR%/}/$1" "$2"
}

validate_panel_port() {
  local raw="$1"
  [[ "$raw" =~ ^[0-9]+$ ]] || die "порт панели должен быть числом: '$raw'"
  local port=$((10#$raw))
  (( port >= 1 && port <= 65535 )) || die "порт панели вне диапазона 1–65535: '$raw'"
  PANEL_PORT=$port
}

validate_mirror() {
  case "$MIRROR" in
    https://*) ;;
    /*)
      [[ -d "$MIRROR" ]] || die "mirror directory not found: $MIRROR"
      ;;
    http://127.0.0.1:*|http://localhost:*)
      printf '[warn] http-зеркало разрешено только для локальной разработки: %s\n' "$MIRROR" >&2
      ;;
    http://*)
      [[ -n "${BASE200_ALLOW_HTTP_MIRROR:-}" ]] || \
        die "http-зеркало запрещено; используйте https://, абсолютный путь или BASE200_ALLOW_HTTP_MIRROR=1 для dev (got: $MIRROR)"
      printf '[warn] http-зеркало разрешено только для локальной разработки: %s\n' "$MIRROR" >&2
      ;;
    *)
      die "invalid --mirror: use https://URL or an absolute /path (got: $MIRROR)"
      ;;
  esac
}

# --- Colors and output ------------------------------------------------------
# UI text always goes to $UI_FD (a real terminal when there is one); command
# output goes to a log file unless --verbose is requested. This keeps the
# screen stable: only the explanation and the main content block are redrawn.
UI_FD=1
SCREEN=0
VERBOSE=0
LOG_FILE=""
C_RESET=''; C_BOLD=''; C_DIM=''; C_BLUE=''
C_CYAN=''; C_GREEN=''; C_YELLOW=''; C_RED=''
out() { printf "$@" >&$UI_FD; }
die() { printf '[erro] %s\n' "$*" >&2; exit 1; }
validate_mirror
validate_panel_port "$PANEL_PORT"

print_logo() {
  # Generated with FIGlet (font "Banner3" from patorjk/figlet.js).
  # Pure ASCII: no ambiguous-width glyphs, so the letters never shift.
  local lines=(
    '########     ###     ######  ########  #######    #####     #####'
    '##     ##   ## ##   ##    ## ##       ##     ##  ##   ##   ##   ##'
    '##     ##  ##   ##  ##       ##              ## ##     ## ##     ##'
    '########  ##     ##  ######  ######    #######  ##     ## ##     ##'
    '##     ## #########       ## ##       ##        ##     ## ##     ##'
    '##     ## ##     ## ##    ## ##       ##         ##   ##   ##   ##'
    '########  ##     ##  ######  ######## #########   #####     #####'
  )
  # Lighter blues: the previous dark-navy shades vanished on dark themes.
  local shades=(27 33 39 45 51 63 75)
  local i
  for i in "${!lines[@]}"; do
    if [[ -n "$C_RESET" ]]; then
      out '%b\n' "\033[38;5;${shades[$i]}m${lines[$i]}\033[0m"
    else
      out '%s\n' "${lines[$i]}"
    fi
  done
  out '%b  автономная панель хостинга%b\n' "$C_DIM" "$C_RESET"
  out '\n'
}

# --- Arguments --------------------------------------------------------------
# The Web UI is a built-in system site and is installed by default: there is no
# separate installation option for it by design.
while [[ $# -gt 0 ]]; do
  case "$1" in
    --mirror)
      [[ $# -ge 2 ]] || die "--mirror requires a URL"
      MIRROR="$2"
      shift 2
      ;;
    -v|--verbose)
      VERBOSE=1
      shift
      ;;
    --insecure-no-signature)
      INSECURE_NO_SIGNATURE=1
      shift
      ;;
    -h|--help)
      cat <<'EOF'
Использование: bash install.sh [--mirror URL]  (от root; sudo только если вы не root)

  --mirror URL  Зеркало бинарников (по умолчанию https://release.base200.ru; можно
                задать BASE200_MIRROR). Допустимы https://... или абсолютный
                путь каталога; http://localhost:PORT — только для dev. Не
                используется, если бинарники лежат рядом с install.sh.
  --insecure-no-signature
                Не требовать SHA256SUMS.sig у https-зеркала (только для dev:
                локальная сборка без ключа подписи).
  -v, --verbose Показывать полный лог команд (по умолчанию лог уходит в файл).
  -h, --help    Показать эту справку.

Веб-панель ставится по умолчанию как защищённый системный сайт на порту
BASE200_PANEL_PORT (8888), адрес из BASE200_PANEL_IP или первого IP хоста.
После запуска ядра панель отвечает на этом порту только по https с
самоподписанным сертификатом (браузер предупредит), отдельный порт 443 она не
занимает. В пользовательском варианте порт выбирается отдельным шагом: 8888,
80, 8000 или любой номер вручную. Порт 22 (SSH), порт включённого удалённого
API и порты выбранных сервисов считаются занятыми — такой выбор прерывает
установку.

Без TTY вариант берётся из BASE200_PROFILE (standard|custom), а конкретные
компоненты — из BASE200_PHP_VERSIONS, BASE200_DATABASES, BASE200_CACHE,
BASE200_TOOLS и BASE200_EXTRAS. Значения проверяются по whitelist.

До публикации артефактов на release.base200.ru: соберите base200, base200d и
base200helper в Ubuntu-ВМ, положите рядом с install.sh и запустите bash ./install.sh
EOF
      exit 0
      ;;
    *)
      die "unknown argument: $1 (see --help)"
      ;;
  esac
done

[[ $EUID -eq 0 ]] || die "run as root: bash install.sh (or sudo bash install.sh if you are not root)"
# --mirror may have overridden BASE200_MIRROR above.
validate_mirror

# --- Interactive checklist helpers ----------------------------------------
# In `curl ... | bash` mode stdin is the script itself, so prompts read from
# /dev/tty. Without a terminal we silently use the standard profile (or the
# BASE200_* variables), which keeps scripted installs working.
INTERACTIVE=0
if exec 3</dev/tty 2>/dev/null; then
  INTERACTIVE=1
elif [[ -t 0 || -t 1 ]]; then
  exec 3<&0
  INTERACTIVE=1
else
  # No terminal: prompts are skipped, fd 3 still needs to be valid for reads.
  exec 3<&0
fi

# --- Stable screen ----------------------------------------------------------
# The logo is printed once. Below it there is a fixed explanation area and a
# fixed content area; every update restores the cursor to the top of that area
# and erases it, so lines never accumulate or "jump".
if exec 9>/dev/tty 2>/dev/null; then
  UI_FD=9
fi
if [[ $INTERACTIVE -eq 1 && -z "${NO_COLOR:-}" ]]; then
  C_RESET=$'\033[0m'; C_BOLD=$'\033[1m'; C_DIM=$'\033[38;5;245m'
  # Bright variants stay legible on dark terminal themes.
  C_BLUE=$'\033[94m'; C_CYAN=$'\033[96m'; C_GREEN=$'\033[92m'
  C_YELLOW=$'\033[93m'; C_RED=$'\033[91m'
fi
if [[ $UI_FD -eq 9 && $VERBOSE -eq 0 ]]; then
  SCREEN=1
  LOG_FILE="$(mktemp /tmp/base200-install.XXXXXX)"
  exec >"$LOG_FILE" 2>&1
fi

# Always restore the terminal, stop a background spinner, and drop temporary
# files - including when the user interrupts the installer.
restore_tty() {
  if [[ -n "$UI_OLDSTTY" ]]; then
    stty "$UI_OLDSTTY" </dev/tty 2>/dev/null || true
    UI_OLDSTTY=''
  fi
}
cleanup() {
  local rc=$?
  trap - EXIT INT TERM
  restore_tty
  if [[ -n "$SPIN_PID" ]]; then
    kill "$SPIN_PID" 2>/dev/null || true
    wait "$SPIN_PID" 2>/dev/null || true
    SPIN_PID=''
  fi
  [[ -n "$WORKDIR" ]] && rm -rf "$WORKDIR"
  [[ -n "${ENV_LOCAL_TMP:-}" ]] && rm -f "$ENV_LOCAL_TMP"
  if [[ -n "$LOG_FILE" ]]; then
    if [[ $rc -ne 0 ]]; then
      # Keep the log on failure: a silent PHP fallback or a dpkg lock is
      # otherwise impossible to diagnose.
      printf '[erro] Подробный лог установки: %s\n' "$LOG_FILE" >&2
    else
      rm -f "$LOG_FILE"
    fi
  fi
  exit "$rc"
}
trap cleanup EXIT
trap 'die "установка прервана по сигналу INT/TERM"' INT TERM

EXPLAIN=()
CONTENT=()
CONTENT_MODE='stage'
STAGE=''
EXPLAIN_H=4
# The logo occupies 9 rows; keep the whole screen inside a 24-row terminal.
_screen_size="$(stty size 2>/dev/null </dev/tty || echo '24 80')"
_screen_rows="${_screen_size%% *}"
[[ "$_screen_rows" =~ ^[0-9]+$ ]] || _screen_rows=24
CONTENT_H=$((_screen_rows - 10 - EXPLAIN_H))
(( CONTENT_H < 8 )) && CONTENT_H=8
(( CONTENT_H > 14 )) && CONTENT_H=14
SPIN_FRAMES=('⠋' '⠙' '⠹' '⠸' '⠼' '⠴' '⠦' '⠧' '⠇' '⠏')

# Installation progress: step() counts stages once the choice phase is over.
INSTALL_PHASE=0
PROGRESS=0
PROGRESS_TOTAL=0
PROGRESS_BAR=''
progress_update() {
  PROGRESS=$((PROGRESS + 1))
  local width=24 i filled=0 pct=0
  if (( PROGRESS_TOTAL > 0 )); then
    filled=$((PROGRESS * width / PROGRESS_TOTAL))
    pct=$((PROGRESS * 100 / PROGRESS_TOTAL))
  fi
  PROGRESS_BAR=''
  for ((i = 0; i < filled; i++)); do PROGRESS_BAR+='='; done
  for ((i = filled; i < width; i++)); do PROGRESS_BAR+='-'; done
  PROGRESS_BAR="[${PROGRESS_BAR}] ${PROGRESS}/${PROGRESS_TOTAL} (${pct}%)"
}

# Relative positioning is used on purpose: ESC7/ESC8 breaks as soon as the
# terminal scrolls, which left old copies of the prompt on the screen.
DRAWN=0
ui_init() { DRAWN=0; }
DRAWN_LINES=$((EXPLAIN_H + CONTENT_H))

ui_render() {
  [[ $SCREEN -eq 1 ]] || return 0
  if (( DRAWN > 0 )); then out '\033[%dA' "$DRAWN"; fi
  out '\033[J'
  local i used=0
  for ((i = 0; i < EXPLAIN_H; i++)); do
    if (( i < ${#EXPLAIN[@]} )); then out '%s\n' "${EXPLAIN[$i]}"; else out '\n'; fi
  done
  if [[ $CONTENT_MODE == 'stage' ]]; then
    out '%b%s%b\n' "$C_BOLD$C_BLUE" "$STAGE" "$C_RESET"
    used=1
    if [[ -n "$PROGRESS_BAR" ]]; then
      out '%b%s%b\n' "$C_BLUE" "$PROGRESS_BAR" "$C_RESET"
      used=2
    fi
  else
    for ((i = 0; i < ${#CONTENT[@]}; i++)); do out '%s\n' "${CONTENT[$i]}"; done
    used=${#CONTENT[@]}
  fi
  for ((i = used; i < CONTENT_H; i++)); do out '\n'; done
  DRAWN=$DRAWN_LINES
}

ui_note() {
  local color="$1" prefix="$2"; shift 2
  local line="${color}${prefix}${C_RESET} $*"
  if [[ $SCREEN -eq 1 ]]; then
    EXPLAIN+=("$line")
    ((${#EXPLAIN[@]} > EXPLAIN_H)) && EXPLAIN=("${EXPLAIN[@]: -EXPLAIN_H}")
    ui_render
  else
    out '%s\n' "$line"
  fi
}
say()  { ui_note "$C_CYAN"  '[base200]' "$@"; }
ok()   { ui_note "$C_GREEN" '[ ok ]' "$@"; }
warn() { ui_note "$C_YELLOW" '[warn]' "$@"; }
err()  { ui_note "$C_RED" '[erro]' "$@"; }
step() {
  if [[ $INSTALL_PHASE -eq 1 && $PROGRESS_TOTAL -gt 0 ]]; then progress_update; fi
  if [[ $SCREEN -eq 1 ]]; then
    STAGE="$1"
    CONTENT_MODE='stage'
    CONTENT=()
    ui_render
  else
    out '\n%b▸  %s%b\n' "$C_BOLD$C_BLUE" "$1" "$C_RESET"
    [[ -n "$PROGRESS_BAR" ]] && out '%s\n' "$PROGRESS_BAR"
  fi
}
die() {
  if [[ $SCREEN -eq 1 ]]; then
    EXPLAIN=("${C_RED}Ошибка: $*${C_RESET}")
    STAGE='Установка прервана'
    CONTENT_MODE='stage'
    CONTENT=()
    ui_render
    if [[ -n "$LOG_FILE" && -s "$LOG_FILE" ]]; then
      out '\n%bПодробности (последние строки лога):%b\n' "$C_DIM" "$C_RESET"
      tail -n 12 "$LOG_FILE" >&$UI_FD
    fi
  else
    printf '[erro] %s\n' "$*" >&2
  fi
  exit 1
}

# Long-running commands run with a rotating throbber on the stage line.
spin_cmd() {
  if [[ $SCREEN -eq 1 ]]; then
    "$@" &
    local pid=$! i=0 rc=0
    SPIN_PID="$pid"
    while kill -0 "$pid" 2>/dev/null; do
      # Save the cursor (it sits below the printed block), jump to the stage
      # line, draw the frame, then restore - no absolute positions involved.
      out '\0337'
      out '\033[%dA\r\033[K%b%s%b %s' "$CONTENT_H" \
          "$C_BOLD$C_BLUE" "$STAGE" "$C_RESET" "${SPIN_FRAMES[$((i % ${#SPIN_FRAMES[@]}))]}"
      out '\0338'
      i=$((i + 1))
      /bin/sleep 0.1
    done
    wait "$pid" || rc=$?
    SPIN_PID=''
    out '\0337'
    out '\033[%dA\r\033[K%b%s%b' "$CONTENT_H" "$C_BOLD$C_BLUE" "$STAGE" "$C_RESET"
    out '\0338'
    return "$rc"
  fi
  "$@"
}
apt-get()  { spin_cmd /usr/bin/apt-get "$@"; }
systemctl() { spin_cmd /usr/bin/systemctl "$@"; }
curl()     { spin_cmd /usr/bin/curl "$@"; }
tar()      { spin_cmd /usr/bin/tar "$@"; }
composer() { spin_cmd /usr/local/bin/composer "$@"; }
sleep()    { spin_cmd /bin/sleep "$@"; }

has() { [[ " $1 " == *" $2 "* ]]; }

# Terminal UI: arrow keys move the cursor, Space toggles a checkbox (or picks
# one option in single mode), Enter confirms. Digits are a shortcut.
# Everything is redrawn in place: we move up exactly as many rows as we printed
# and erase them, so the prompt never duplicates or "jumps".
ui_pick() {
  local title="$1" defaults="$2" single="$3"; shift 3
  local -a options=("$@")
  local count=${#options[@]}
  local -a selected=()
  local i key label desc
  for key in $defaults; do
    for ((i = 0; i < count; i++)); do
      if [[ "${options[$i]%%|*}" == "$key" ]]; then
        selected+=("$key")
        break
      fi
    done
  done
  local cursor=0
  if ((${#selected[@]})); then
    for ((i = 0; i < count; i++)); do
      if [[ "${options[$i]%%|*}" == "${selected[0]}" ]]; then cursor=$i; break; fi
    done
  fi

  # Only plain ASCII for the pointer: glyphs like "▸"/"↑" have an ambiguous
  # width in many terminals and shift the rows sideways. Lines are also cut
  # to the terminal width so none of them wraps (a wrapped row would break
  # the "move up N rows" redraw and leave a duplicate behind).
  local cols=80 size
  size="$(stty size </dev/tty 2>/dev/null || true)"
  [[ "$size" =~ ^[0-9]+[[:space:]]+([0-9]+)$ ]] && cols=${BASH_REMATCH[1]}
  (( cols >= 40 )) || cols=80
  local labelw=$((cols - 34))
  (( labelw < 8 )) && labelw=8
  (( labelw > 18 )) && labelw=18
  local descmax=$((cols - 12 - labelw))
  (( descmax < 8 )) && descmax=8

  ui_draw() {
    EXPLAIN=("${C_BOLD}${C_BLUE}${title}${C_RESET}")
    CONTENT=()
    local mark pointer shown
    for ((i = 0; i < count; i++)); do
      IFS='|' read -r key label desc <<<"${options[$i]}"
      mark=' '
      has "${selected[*]}" "$key" && mark='x'
      pointer='  '
      (( i == cursor )) && pointer="${C_BLUE}>${C_RESET}"
      shown="${desc:0:$descmax}"
      CONTENT+=("  ${pointer} ${C_BLUE}[${mark}]${C_RESET} $(printf '%-*s' "$labelw" "$label") ${shown}")
    done
    shown='Стрелки вверх/вниз двигают, пробел выбирает, Enter подтверждает'
    shown="${shown:0:$((cols - 2))}"
    CONTENT+=("  ${C_DIM}${shown}${C_RESET}")
    CONTENT_MODE='pick'
    if [[ $SCREEN -eq 1 ]]; then
      ui_render
    else
      out '%s\n' "${EXPLAIN[@]}"
      out '%s\n' "${CONTENT[@]}"
    fi
  }
  ui_redraw() {
    # Rebuild the content lines: ui_render alone would only repaint the old
    # selection, so arrow keys would move the cursor without visible effect.
    ui_draw
  }

  UI_OLDSTTY="$(stty -g 2>/dev/null </dev/tty || true)"
  [[ -n "$UI_OLDSTTY" ]] && stty -echo -icanon min 1 time 0 </dev/tty 2>/dev/null || true
  ui_draw

  local ch seq n key label desc
  while true; do
    IFS= read -rsn1 -u 3 ch || break
    case "$ch" in
      ''|$'\n'|$'\r') break ;;
      ' ')
        IFS='|' read -r key label desc <<<"${options[$cursor]}"
        if [[ $single -eq 1 ]]; then
          selected=("$key")
        elif has "${selected[*]}" "$key"; then
          local -a next=()
          for n in "${selected[@]}"; do [[ "$n" != "$key" ]] && next+=("$n"); done
          selected=("${next[@]}")
        else
          selected+=("$key")
        fi
        ui_redraw
        ;;
      $'\e')
        # Read the escape sequence one byte at a time: with "min 1" a single
        # read -n2 may return too early and lose the second byte.
        IFS= read -rsn1 -u 3 seq || seq=''
        # Most terminals send ESC [ A/B, some send ESC O A/B.
        if [[ "$seq" == '[' || "$seq" == 'O' ]]; then
          IFS= read -rsn1 -u 3 seq || seq=''
          case "$seq" in
            A|B)
              [[ "$seq" == 'A' ]] && cursor=$(( (cursor - 1 + count) % count )) \
                                 || cursor=$(( (cursor + 1) % count ))
              # In single-choice mode the arrow already picks the option:
              # the user should not have to press Space after it.
              if [[ $single -eq 1 ]]; then
                IFS='|' read -r key label desc <<<"${options[$cursor]}"
                selected=("$key")
              fi
              ui_redraw
              ;;
          esac
        fi
        ;;
      [1-9])
        n=$((10#$ch - 1))
        if (( n < count )); then
          cursor=$n
          IFS='|' read -r key label desc <<<"${options[$cursor]}"
          if [[ $single -eq 1 ]]; then
            selected=("$key")
          elif has "${selected[*]}" "$key"; then
            local -a next=()
            for n in "${selected[@]}"; do [[ "$n" != "$key" ]] && next+=("$n"); done
            selected=("${next[@]}")
          else
            selected+=("$key")
          fi
          ui_redraw
        fi
        ;;
    esac
  done
  restore_tty
  REPLY="${selected[*]}"
}

ask_choice() {
  local title="$1" default="$2"; shift 2
  ui_pick "$title" "$default" 1 "$@"
}

# Plain text prompt for the rare "other value" choice. It uses the same
# stable screen area as the pickers and reads from /dev/tty (fd 3).
ask_text() {
  local title="$1" hint="$2"
  EXPLAIN=("${C_BOLD}${C_BLUE}${title}${C_RESET}")
  CONTENT=("  ${C_DIM}${hint}${C_RESET}" '')
  CONTENT_MODE='text'
  ui_render
  REPLY=''
  IFS= read -r -u 3 REPLY || REPLY=''
  REPLY="${REPLY//[$'\r\n']/}"
}

ask_panel_port() {
  local -a options=(
    '8888|8888|порт по умолчанию (рекомендуется)'
    '80|80|обычный HTTP — порт должен быть свободен'
    '8000|8000|альтернативный порт'
    'other|Другой|ввести номер порта вручную'
  )
  # Keep an explicit BASE200_PANEL_PORT selectable instead of silently
  # replacing it with the built-in default.
  case "$PANEL_PORT" in
    8888|80|8000) ;;
    *) options=("${PANEL_PORT}|${PANEL_PORT}|значение BASE200_PANEL_PORT" "${options[@]}") ;;
  esac
  ask_choice "На каком порту открывать веб-панель?" "$PANEL_PORT" "${options[@]}"
  if [[ "$REPLY" == other ]]; then
    ask_text "Порт веб-панели" 'Введите число от 1 до 65535:'
  fi
  validate_panel_port "$REPLY"
}

# Checklist with the same arrow-key controls as the single-choice prompt.
ask_checklist() {
  local title="$1" defaults="$2"; shift 2
  ui_pick "$title" "$defaults" 0 "$@"
}

print_logo
ui_init

# --- Installation profile --------------------------------------------------
declare -a PHP_VERSIONS=()
declare -a DATABASES=()
declare -a CACHE_SERVICES=()
declare -a TOOLS=()
declare -a EXTRAS=()

validate_choice_list() {
  local label="$1" allowed="$2"; shift 2
  local value
  for value in "$@"; do
    has "$allowed" "$value" || \
      die "недопустимое значение ${label}: '${value}' (разрешено: ${allowed})"
  done
}

apply_profile() {
  case "$1" in
    standard)
      PHP_VERSIONS=(8.4); DATABASES=(mysql); CACHE_SERVICES=()
      TOOLS=(pma pgadmin); EXTRAS=(security certbot)
      ;;
    custom)
      PHP_VERSIONS=(); DATABASES=(); CACHE_SERVICES=()
      TOOLS=(); EXTRAS=()
      ;;
    *) die "unknown installation profile: $1" ;;
  esac
  # Environment variables allow unattended, reproducible installs.
  [[ -z "${BASE200_PHP_VERSIONS:-}" ]] || read -r -a PHP_VERSIONS <<<"$BASE200_PHP_VERSIONS"
  [[ -z "${BASE200_DATABASES:-}" ]] || read -r -a DATABASES <<<"$BASE200_DATABASES"
  [[ -z "${BASE200_CACHE:-}" ]] || read -r -a CACHE_SERVICES <<<"$BASE200_CACHE"
  [[ -z "${BASE200_TOOLS:-}" ]] || read -r -a TOOLS <<<"$BASE200_TOOLS"
  [[ -z "${BASE200_EXTRAS:-}" ]] || read -r -a EXTRAS <<<"$BASE200_EXTRAS"
  # Unattended values are user input too: never pass them to apt unchecked.
  validate_choice_list 'BASE200_PHP_VERSIONS' '8.2 8.3 8.4 8.5' "${PHP_VERSIONS[@]}"
  validate_choice_list 'BASE200_DATABASES' 'mysql postgresql' "${DATABASES[@]}"
  validate_choice_list 'BASE200_CACHE' 'redis memcached' "${CACHE_SERVICES[@]}"
  validate_choice_list 'BASE200_TOOLS' 'pma pgadmin' "${TOOLS[@]}"
  validate_choice_list 'BASE200_EXTRAS' 'security certbot' "${EXTRAS[@]}"
  # In interactive custom mode PHP versions are chosen in step 1 below.
  if [[ "$PROFILE" != "custom" || $INTERACTIVE -eq 0 ]]; then
    ((${#PHP_VERSIONS[@]})) || die "нужна хотя бы одна версия PHP (BASE200_PHP_VERSIONS)"
  fi
}

PROFILE="${BASE200_PROFILE:-}"
if [[ -z "$PROFILE" ]]; then
  if [[ $INTERACTIVE -eq 1 ]]; then
    ask_choice "Выберите вариант установки" 1 \
      '1|Стандартный|PHP 8.4 + MySQL, панель, phpMyAdmin, SSL' \
      '2|Пользовательский|пошаговый выбор PHP, СУБД, кэша и инструментов'
    [[ "$REPLY" == "2" ]] && PROFILE=custom || PROFILE=standard
  else
    PROFILE=standard
  fi
fi
apply_profile "$PROFILE"

if [[ "$PROFILE" == "custom" && $INTERACTIVE -eq 1 ]]; then
  step "Шаг 1 из 6 — порт веб-панели"
  ask_panel_port

  step "Шаг 2 из 6 — версии PHP"
  ask_checklist "Какие версии PHP установить?" "${PHP_VERSIONS[*]:-8.4}" \
    '8.4|PHP 8.4|рекомендуемая, используется панелью по умолчанию' \
    '8.3|PHP 8.3|стабильная версия' \
    '8.2|PHP 8.2|стабильная версия'
  read -r -a PHP_VERSIONS <<<"$REPLY"
  ((${#PHP_VERSIONS[@]})) || PHP_VERSIONS=(8.4)

  step "Шаг 3 из 6 — системы управления БД"
  ask_checklist "Какие СУБД установить?" "${DATABASES[*]:-mysql}" \
    'mysql|MySQL|популярная СУБД, phpMyAdmin' \
    'postgresql|PostgreSQL|phpPgAdmin, расширенные возможности'
  read -r -a DATABASES <<<"$REPLY"

  step "Шаг 4 из 6 — кэш и брокер сообщений"
  ask_checklist "Дополнительные сервисы (кэш/очереди)?" "${CACHE_SERVICES[*]:-}" \
    'redis|Redis|кэш и брокер сообщений' \
    'memcached|Memcached|простой кэш в памяти'
  read -r -a CACHE_SERVICES <<<"$REPLY"

  step "Шаг 5 из 6 — веб-инструменты"
  ask_checklist "Веб-инструменты (доступ только после входа в панель)?" "${TOOLS[*]:-pma pgadmin}" \
    'pma|phpMyAdmin|обзор и управление MySQL' \
    'pgadmin|phpPgAdmin|обзор и управление PostgreSQL'
  read -r -a TOOLS <<<"$REPLY"

  step "Шаг 6 из 6 — дополнительные компоненты"
  ask_checklist "Что ещё включить?" "${EXTRAS[*]:-security certbot}" \
    'security|Фаервол и fail2ban|защита SSH и API' \
    'certbot|Let’s Encrypt|автоматические SSL-сертификаты'
  read -r -a EXTRAS <<<"$REPLY"
fi

# Preferred panel PHP; replaced with the first version actually installed
# after the PHP step (8.4 -> 8.3 fallback when the PPA is unavailable).
PANEL_PHP="${PHP_VERSIONS[0]}"
# Choice phase is over: the explanation area now holds the confirmation lines
# and the content area shows the current installation stage.
EXPLAIN=()
CONTENT=()
CONTENT_MODE='stage'
STAGE='Подготовка к установке'
# Selection steps above are not counted. Seven unconditional install stages
# plus one each for selected web tools and selected databases/caches.
INSTALL_PHASE=1
PROGRESS_TOTAL=7
if ((${#TOOLS[@]})); then PROGRESS_TOTAL=$((PROGRESS_TOTAL + 1)); fi
if ((${#DATABASES[@]} || ${#CACHE_SERVICES[@]})); then
  PROGRESS_TOTAL=$((PROGRESS_TOTAL + 1))
fi
for ((i = 0; i < 24; i++)); do PROGRESS_BAR+='-'; done
PROGRESS_BAR="[${PROGRESS_BAR}] 0/${PROGRESS_TOTAL} (0%)"
ok "Вариант: $PROFILE"
ok "Порт панели: $PANEL_PORT"
ok "PHP: ${PHP_VERSIONS[*]}"
ok "СУБД: ${DATABASES[*]:-нет}"
ok "Кэш: ${CACHE_SERVICES[*]:-нет}"

# Fail fast before touching the system: the panel and the selected services
# must not compete for the same port. SSH is always reserved; the remote API
# only when the existing core config enables it.
declare -A RESERVED_PORTS=([22]='SSH')
if grep -qE '^api_remote[[:space:]]*=[[:space:]]*true' /etc/base200/config.toml 2>/dev/null; then
  API_PORT="$(grep -E '^api_port[[:space:]]*=' /etc/base200/config.toml | head -n1 | cut -d= -f2- | tr -d ' \"' || true)"
  [[ -n "$API_PORT" ]] || API_PORT=8443
  RESERVED_PORTS[$API_PORT]='удалённый API'
fi
for svc in "${DATABASES[@]}" "${CACHE_SERVICES[@]}"; do
  case "$svc" in
    mysql)      RESERVED_PORTS[3306]='MySQL' ;;
    postgresql) RESERVED_PORTS[5432]='PostgreSQL' ;;
    redis)      RESERVED_PORTS[6379]='Redis' ;;
    memcached)  RESERVED_PORTS[11211]='Memcached' ;;
  esac
done
if [[ -n "${RESERVED_PORTS[$PANEL_PORT]:-}" ]]; then
  die "порт панели $PANEL_PORT уже занят: ${RESERVED_PORTS[$PANEL_PORT]}. Выберите другой порт на шаге 1 пользовательского профиля или через BASE200_PANEL_PORT"
fi

# --- OS checks -------------------------------------------------------------
[[ -f /etc/os-release ]] || die "/etc/os-release not found"
# shellcheck disable=SC1091
. /etc/os-release
[[ "${ID:-}" == "ubuntu" ]] || die "only Ubuntu is supported (got ${ID:-unknown})"
version_ge() {
  printf '%s\n%s\n' "$1" "$2" | sort -V | head -n1 | grep -qx "$2"
}
version_ge "${VERSION_ID:-0}" "24.04" || die "Ubuntu 24.04+ required (got ${VERSION_ID:-unknown})"

case "$(uname -m)" in
  x86_64) ARCH=amd64 ;;
  arm64|aarch64) ARCH=arm64 ;;
  *) die "unsupported architecture $(uname -m)" ;;
esac
WEB_ARCHIVE="base200-web-${ARCH}.tar.gz"

# verify_release_signature SUMS SIG — 0 ok, 1 no signature file, 2 mismatch,
# 3 openssl unavailable. The mirror is not trusted: SHA256SUMS alone proves
# nothing when the binaries and the sums arrive from the same host.
verify_release_signature() {
  local sums="$1" sig="$2" key="${WORKDIR}/release-pub.pem"
  [[ -f "$sums" && -f "$sig" ]] || return 1
  if ! command -v openssl >/dev/null 2>&1; then
    # Minimal cloud images ship without openssl; installing it is cheaper than
    # giving up the signature check.
    if command -v apt-get >/dev/null 2>&1; then
      DEBIAN_FRONTEND=noninteractive apt-get update -qq >/dev/null 2>&1 || true
      DEBIAN_FRONTEND=noninteractive apt-get install -y -qq openssl >/dev/null 2>&1 || true
    fi
  fi
  command -v openssl >/dev/null 2>&1 || return 3
  printf '%s\n' "$BASE200_RELEASE_PUBKEY" >"$key" || return 3
  openssl dgst -sha256 -verify "$key" -signature "$sig" "$sums" >/dev/null 2>&1 || return 2
  return 0
}

# --- Version and download area ---------------------------------------------
# Never hardcode the release: the mirror and local dev builds both carry a
# single VERSION file that is authoritative for install.sh and base200 update.
WORKDIR="$(mktemp -d)"
if [[ -z "$BASE200_VER" ]]; then
  if local_file VERSION; then
    BASE200_VER="$(tr -d '[:space:]' <"${SCRIPT_DIR}/VERSION")"
  elif [[ "$MIRROR" == /* && -f "${MIRROR%/}/VERSION" ]]; then
    BASE200_VER="$(tr -d '[:space:]' <"${MIRROR%/}/VERSION")"
  elif command -v curl >/dev/null 2>&1 && \
       curl -fsSL --max-time 20 "${MIRROR%/}/VERSION" -o "${WORKDIR}/VERSION"; then
    BASE200_VER="$(tr -d '[:space:]' <"${WORKDIR}/VERSION")"
  else
    die "VERSION not found next to install.sh or at ${MIRROR} (set BASE200_VERSION for a custom build)"
  fi
fi
[[ "$BASE200_VER" =~ ^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$ ]] || \
  die "invalid VERSION '${BASE200_VER}' (expected X.Y.Z, no leading v)"
step "Проверка системы: Ubuntu ${VERSION_ID} · ${ARCH} (${BASE200_VER})"

# --- Obtain binaries -------------------------------------------------------
step "Загрузка и проверка бинарников"
missing=0
downloaded=0
for bin in "${BINARIES[@]}"; do
  if local_file "$bin"; then
    cp "${SCRIPT_DIR}/${bin}" "${WORKDIR}/${bin}"
  elif copy_mirror "${bin}-${ARCH}" "${WORKDIR}/${bin}"; then
    : # directory mirror: a local copy, not a network download
  else
    url="${MIRROR%/}/${bin}-${ARCH}"
    if command -v curl >/dev/null 2>&1 && curl -fsSL --max-time 120 "$url" -o "${WORKDIR}/${bin}"; then
      downloaded=1
    else
      missing=1
    fi
  fi
done
if local_file "SHA256SUMS"; then
  cp "${SCRIPT_DIR}/SHA256SUMS" "${WORKDIR}/SHA256SUMS"
elif copy_mirror "SHA256SUMS" "${WORKDIR}/SHA256SUMS"; then
  :
elif [[ $downloaded -eq 1 ]] && command -v curl >/dev/null 2>&1 && \
     curl -fsSL --max-time 60 "${MIRROR%/}/SHA256SUMS" -o "${WORKDIR}/SHA256SUMS"; then
  :
else
  rm -f "${WORKDIR}/SHA256SUMS"
fi
if [[ ! -f "${WORKDIR}/SHA256SUMS" && $downloaded -eq 1 ]]; then
  die "SHA256SUMS недоступен на ${MIRROR}: для сетевой установки контрольные суммы обязательны"
fi
# Local files next to install.sh are trusted only when the directory itself is
# root-owned and cannot be modified by another local user (a /tmp copy is a
# classic binary-planting vector).
if [[ $downloaded -eq 0 && -n "$SCRIPT_DIR" && -z "$INSECURE_NO_SIGNATURE" ]]; then
  if [[ "$(stat -c '%u %a' "$SCRIPT_DIR" 2>/dev/null)" != "0 "* ]] || \
     [[ $(( 8#$(stat -c '%a' "$SCRIPT_DIR") & 8#022 )) -ne 0 ]]; then
    die "локальные файлы в ${SCRIPT_DIR} не внушают доверия (каталог должен принадлежать root и не быть доступен на запись group/other); используйте подписанное https-зеркало или --insecure-no-signature для dev"
  fi
fi
if [[ -f "${WORKDIR}/SHA256SUMS" ]]; then
  # Keep the signed bytes before the architecture filtering below rewrites the
  # file: the signature covers the published SHA256SUMS, not our local subset.
  cp "${WORKDIR}/SHA256SUMS" "${WORKDIR}/SHA256SUMS.orig"
  # Release SHA256SUMS lists both architectures (base200-amd64, ...-arm64)
  # and the web archive. Keep only the entries for the current architecture,
  # strip the binary suffix for verification, and keep the web archive name.
  if awk -v arch="${ARCH}" -v web="${WEB_ARCHIVE}" '$2 ~ ("-" arch "$") || $2 == web { found = 1 } END { exit !found }' \
       "${WORKDIR}/SHA256SUMS"; then
    awk -v arch="${ARCH}" -v web="${WEB_ARCHIVE}" '
      $2 ~ ("-" arch "$") {
        name = $2; sub("-" arch "$", "", name); print $1 "  " name; next
      }
      $2 == web { print $1 "  " $2 }
    ' "${WORKDIR}/SHA256SUMS" > "${WORKDIR}/SHA256SUMS.local"
  else
    cp "${WORKDIR}/SHA256SUMS" "${WORKDIR}/SHA256SUMS.local"
  fi
  mv "${WORKDIR}/SHA256SUMS.local" "${WORKDIR}/SHA256SUMS"
  say "проверяем контрольные суммы"
  grep -v "  ${WEB_ARCHIVE}$" "${WORKDIR}/SHA256SUMS" > "${WORKDIR}/SHA256SUMS.bin" || true
  if [[ -s "${WORKDIR}/SHA256SUMS.bin" ]]; then
    (cd "$WORKDIR" && sha256sum -c SHA256SUMS.bin) || die "binary checksum verification failed"
  fi
fi
# --- Signature -------------------------------------------------------------
# An https mirror must serve a signed SHA256SUMS: otherwise a compromised host
# hands over its own binaries together with its own checksums. Local files and
# the dev http-mirror may stay unsigned.
if [[ -f "${WORKDIR}/SHA256SUMS" ]]; then
  if local_file SHA256SUMS.sig; then
    cp "${SCRIPT_DIR}/SHA256SUMS.sig" "${WORKDIR}/SHA256SUMS.sig"
  elif copy_mirror "SHA256SUMS.sig" "${WORKDIR}/SHA256SUMS.sig"; then
    :
  elif [[ $downloaded -eq 1 ]] && command -v curl >/dev/null 2>&1; then
    curl -fsSL --max-time 60 "${MIRROR%/}/SHA256SUMS.sig" -o "${WORKDIR}/SHA256SUMS.sig" 2>/dev/null ||
      rm -f "${WORKDIR}/SHA256SUMS.sig"
  fi
  say "проверяем подпись релиза"
  signed_sums="${WORKDIR}/SHA256SUMS.orig"
  [[ -f "$signed_sums" ]] || signed_sums="${WORKDIR}/SHA256SUMS"
  sig_rc=0
  verify_release_signature "$signed_sums" "${WORKDIR}/SHA256SUMS.sig" || sig_rc=$?
  case "$sig_rc" in
    0) : ;;
    2) die "подпись SHA256SUMS не совпадает с ключом релиза: ${MIRROR} отдаёт чужой или повреждённый релиз" ;;
    3) die "для проверки подписи нужен openssl (apt-get install -y openssl); только для dev: --insecure-no-signature" ;;
    *)
      if [[ $downloaded -eq 1 && "$MIRROR" == https://* && -z "$INSECURE_NO_SIGNATURE" ]]; then
        die "SHA256SUMS.sig отсутствует на ${MIRROR}: для https-зеркала подпись обязательна (--insecure-no-signature — только для dev)"
      fi
      warn "SHA256SUMS.sig не найден — подпись релиза не проверена"
      ;;
  esac
fi
if [[ $missing -ne 0 ]]; then
  die "binaries not found next to install.sh and mirror ${MIRROR} is unavailable.
Publish them as <binary>-amd64 / <binary>-arm64 at ${MIRROR}, or for development:
build base200, base200d and base200helper inside an Ubuntu VM,
copy them next to install.sh, then run: bash ./install.sh"
fi
for bin in "${BINARIES[@]}"; do
  chmod 0755 "${WORKDIR}/${bin}"
  "${WORKDIR}/${bin}" version >/dev/null 2>&1 || die "${bin} failed its version check"
done

# --- User, group and directories ------------------------------------------
step "Подготовка каталогов и веб-сервера"
getent group base200 >/dev/null || groupadd --system base200
getent group sftpusers >/dev/null || groupadd --system sftpusers
if ! id -u base200 >/dev/null 2>&1; then
  useradd --system --gid base200 --home-dir /var/lib/base200 \
    --shell /usr/sbin/nologin --no-create-home base200
fi
install -d -o root   -g base200 -m 0750 /etc/base200
install -d -o base200 -g base200 -m 0750 /var/lib/base200
# Root-only scratch area for `base200 update` staging and backups. Keeping it
# outside the base200-owned state directory prevents a compromised panel UID
# from swapping artifacts between checksum verification and installation.
install -d -o root -g root -m 0700 /var/lib/base200-updates
install -d -o base200 -g base200 -m 0750 /var/log/base200
install -d -o base200 -g base200 -m 0750 /run/base200
# /run is tmpfs: recreate the directory with the right owner at every boot,
# otherwise the root-owned helper creates it first and base200d cannot bind
# its API socket after a VM restart.
cat >/usr/lib/tmpfiles.d/base200.conf <<'EOF'
d /run/base200 0750 base200 base200 -
EOF
# Idempotent reinstall: fix ownership left by earlier runs (e.g. root-owned
# logs/db from a failed install). Sockets are only removed after the owning
# daemons are stopped, otherwise a live process keeps an unlinked socket.
chown -R base200:base200 /var/lib/base200 /var/log/base200
if [[ -d /run/systemd/system ]]; then
  systemctl stop base200d.service base200helper.service 2>/dev/null || true
fi
rm -f /run/base200/api.sock /run/base200/helper.sock
chown base200:base200 /run/base200
# Apply the tmpfiles drop-in now instead of waiting for the next boot.
systemd-tmpfiles --create /usr/lib/tmpfiles.d/base200.conf || \
  die "systemd-tmpfiles could not recreate /run/base200"
chown base200:base200 /run/base200

# --- Web server and SSH ----------------------------------------------------
if [[ ! -x /usr/sbin/sshd ]]; then
  say "устанавливаем openssh-server"
  DEBIAN_FRONTEND=noninteractive apt-get update -qq || die "apt-get update failed"
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq openssh-server || \
    die "не удалось установить openssh-server"
fi
if ! command -v nginx >/dev/null 2>&1; then
  say "устанавливаем nginx"
  DEBIAN_FRONTEND=noninteractive apt-get update -qq || die "apt-get update failed"
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq nginx || die "не удалось установить nginx"
fi
install -d -o root -g root -m 0755 /etc/nginx/conf.d
install -d -o root -g root -m 0755 /etc/ssh/sshd_config.d
install -d -o root -g root -m 0755 /run/sshd
# Per-site request accounting. nginx writes one line per request with the host,
# status, size and duration; base200d tails this file to build the "Сайты"
# block in diagnostics. The file lives under /var/log/base200 (readable by the
# service user) instead of /var/log/nginx (root:adm) on purpose.
cat >/etc/nginx/conf.d/base200-usage.conf <<'EOF'
# Managed by Base200. Request accounting for the diagnostics screen.
log_format base200_usage '$host $status $body_bytes_sent $request_time $request_method $request_uri $upstream_response_time';
access_log /var/log/base200/nginx-usage.log base200_usage;
EOF
cat >/etc/logrotate.d/base200-usage <<'EOF'
/var/log/base200/nginx-usage.log {
    weekly
    rotate 8
    missingok
    notifempty
    compress
    delaycompress
    create 0644 root root
    sharedscripts
    postrotate
        [ -x /usr/sbin/nginx ] && /usr/sbin/nginx -s reopen >/dev/null 2>&1 || true
    endscript
}
EOF
chmod 0644 /etc/nginx/conf.d/base200-usage.conf /etc/logrotate.d/base200-usage
touch /var/log/base200/nginx-usage.log
chmod 0644 /var/log/base200/nginx-usage.log
if has "${EXTRAS[*]}" security; then
  if ! command -v fail2ban-client >/dev/null 2>&1 || ! command -v ufw >/dev/null 2>&1; then
    say "устанавливаем ufw и fail2ban"
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq ufw fail2ban || \
      die "не удалось установить ufw/fail2ban"
  fi
  install -d -o root -g root -m 0755 /etc/fail2ban/filter.d /etc/fail2ban/jail.d
  # base200d writes JSON slog lines to base200-daemon.log. A failed login is
  # an "api request" with status 401/403 and the client IP in "remote".
  cat >/etc/fail2ban/filter.d/base200-auth.conf <<'EOF'
[Definition]
datepattern = ^\{"time":"%%Y-%%m-%%dT%%H:%%M:%%S
failregex = ^.*"msg":"api request".*"path":"/api/v1/auth/login".*"status":(?:401|403).*"remote":"<HOST>".*$
            ^.*"msg":"api request".*"status":401.*"remote":"<HOST>".*$
ignoreregex =
EOF
  cat >/etc/fail2ban/jail.d/base200.conf <<'EOF'
[base200-auth]
enabled = true
port = 8443
filter = base200-auth
logpath = /var/log/base200/base200-daemon.log
maxretry = 5
bantime = 3600
EOF
  systemctl enable --now fail2ban.service || die "fail2ban не запустился"
  if ufw status 2>/dev/null | grep -q '^Status: active'; then
    ok "ufw включён"
  else
    warn "ufw установлен, но НЕ включён: разрешите SSH и выполните 'ufw enable' вручную"
  fi
fi
if ! grep -q '^Include /etc/ssh/sshd_config.d/' /etc/ssh/sshd_config 2>/dev/null; then
  sed -i '1i Include /etc/ssh/sshd_config.d/*.conf' /etc/ssh/sshd_config
fi
install -d -o base200 -g base200 -m 0750 /var/lib/base200/snapshots

if has "${EXTRAS[*]}" certbot; then
  if ! command -v certbot >/dev/null 2>&1; then
    say "устанавливаем certbot"
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq certbot || die "не удалось установить certbot"
  fi
  ok "Let’s Encrypt (certbot) доступен"
fi
# Webroot для HTTP-01 создаёт сам root-хелпер перед вызовом certbot
# (internal/paths.AcmeWebroot): один владелец пути вместо дубля в установщике.
install -d -o base200 -g base200 -m 0750 /var/lib/base200/backups
# Новые архивы — обычный tar.gz. zstd нужен только для восстановления старых
# архивов .tar.zst, оставшихся от предыдущих версий.
if ! command -v zstd >/dev/null 2>&1; then
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq zstd || die "не удалось установить zstd"
fi

# --- PHP (selected versions from packages.sury.org, 8.3 fallback) -----------
step "Установка PHP: ${PHP_VERSIONS[*]}"
APT_OPTS=(-y -qq -o DPkg::Lock::Timeout=180)
REPO_READY=0
declare -a INSTALLED_PHP=()
php_installed() {
  local ver="$1"
  # `php -v` follows the CLI alternative and may still point at 8.3 after a
  # newer version was installed, so check the per-version binaries instead.
  [[ -x "/usr/sbin/php-fpm${ver}" || -x "/usr/bin/php${ver}" ]]
}
php_repo_setup() {
  # ppa:ondrej/php is frozen and points at packages.sury.org. Configure the
  # maintained repository directly: no add-apt-repository, no keyserver, no
  # Launchpad 503 that silently degrades the install to PHP 8.3.
  if compgen -G "/etc/apt/sources.list.d/php.sources" >/dev/null ||
     compgen -G "/etc/apt/sources.list.d/php.list" >/dev/null; then
    return 0
  fi
  say "подключаем репозиторий PHP packages.sury.org"
  DEBIAN_FRONTEND=noninteractive apt-get install "${APT_OPTS[@]}" ca-certificates curl gnupg || return 1
  local keyring_dir keyring
  keyring_dir="$(mktemp -d)" || return 1
  keyring="${keyring_dir}/debsuryorg-archive-keyring.deb"
  curl -fsSL --retry 3 --max-time 60 --proto '=https' \
    https://packages.sury.org/debsuryorg-archive-keyring.deb -o "$keyring" || { rm -rf "$keyring_dir"; return 1; }
  DEBIAN_FRONTEND=noninteractive dpkg -i "$keyring" >/dev/null 2>&1 || { rm -rf "$keyring_dir"; return 1; }
  rm -rf "$keyring_dir"
  local codename
  codename="$(. /etc/os-release && printf '%s' "${VERSION_CODENAME:-noble}")"
  cat >/etc/apt/sources.list.d/php.sources <<EOF
Types: deb
URIs: https://packages.sury.org/php/
Suites: ${codename}
Components: main
Signed-By: /usr/share/keyrings/debsuryorg-archive-keyring.gpg
EOF
  # Migrate installations that still carry the frozen PPA. Both files may
  # coexist and pin the same packages, which makes apt ask for confirmation.
  rm -f /etc/apt/sources.list.d/ondrej-ubuntu-php-*.sources \
        /etc/apt/sources.list.d/ondrej-ubuntu-php-*.list
  DEBIAN_FRONTEND=noninteractive apt-get update -qq -o DPkg::Lock::Timeout=180
}
php_install_packages() {
  local ver="$1" attempt
  # CLI alone is not enough: the panel and sites need php-fpm too. A fresh VM
  # races unattended-upgrades for the dpkg lock, so retry instead of falling
  # back to another PHP version.
  for attempt in 1 2 3; do
    if DEBIAN_FRONTEND=noninteractive apt-get install "${APT_OPTS[@]}" \
        php${ver}-fpm php${ver}-cli php${ver}-mysql php${ver}-xml php${ver}-sqlite3 \
        php${ver}-mbstring php${ver}-curl php${ver}-zip; then
      php_installed "$ver" && return 0
    fi
    [[ $attempt -lt 3 ]] || break
    sleep $((attempt * 5))
    DEBIAN_FRONTEND=noninteractive apt-get update -qq -o DPkg::Lock::Timeout=180 >/dev/null 2>&1 || true
  done
  return 1
}
for ver in "${PHP_VERSIONS[@]}"; do
  if php_installed "$ver"; then
    ok "PHP ${ver} уже установлен"
    INSTALLED_PHP+=("$ver")
    continue
  fi
  if [[ $REPO_READY -eq 0 ]]; then
    if ! php_repo_setup; then
      warn "репозиторий packages.sury.org недоступен — пробуем дистрибутивные пакеты"
    fi
    REPO_READY=1
  fi
  say "устанавливаем PHP ${ver}"
  if php_install_packages "$ver"; then
    ok "PHP ${ver} установлен"
    INSTALLED_PHP+=("$ver")
  else
    warn "PHP ${ver} недоступен в репозиториях — пробуем другую версию"
  fi
done
if (( ${#INSTALLED_PHP[@]} == 0 )); then
  # Requested 8.4 is not available: install the distribution's 8.3 for real.
  say "ни одна запрошенная версия не установилась — fallback на PHP 8.3 из Ubuntu"
  DEBIAN_FRONTEND=noninteractive apt-get update -qq || die "apt-get update failed"
  if php_install_packages 8.3; then
    INSTALLED_PHP=(8.3)
    ok "PHP 8.3 установлен (fallback)"
  fi
fi
(( ${#INSTALLED_PHP[@]} )) || die "не удалось установить ни одну версию PHP"

# PANEL_PHP must name a version that is actually present, not just requested.
chosen=''
for candidate in "${PHP_VERSIONS[@]}" 8.4 8.3; do
  for ver in "${INSTALLED_PHP[@]}"; do
    if [[ "$ver" == "$candidate" ]]; then chosen="$ver"; break 2; fi
  done
done
[[ -n "$chosen" ]] || chosen="${INSTALLED_PHP[0]}"
if [[ "$PANEL_PHP" != "$chosen" ]]; then
  warn "панель будет использовать PHP ${chosen} вместо запрошенного ${PANEL_PHP}"
  PANEL_PHP="$chosen"
fi
# Make `php` over SSH point at the panel/default version. Per-version binaries
# (php8.3, php8.5) stay available for sites that need them.
if [[ -x "/usr/bin/php${PANEL_PHP}" ]]; then
  update-alternatives --set php "/usr/bin/php${PANEL_PHP}" >/dev/null 2>&1 || true
fi

# pdo_sqlite is mandatory: sessions and UI settings live in panel.db.
if ! php${PANEL_PHP} -m 2>/dev/null | grep -qi '^pdo_sqlite$'; then
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq php${PANEL_PHP}-sqlite3 || \
    die "не удалось установить php${PANEL_PHP}-sqlite3"
fi
if has "${DATABASES[*]}" postgresql || has "${TOOLS[*]}" pgadmin; then
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq php${PANEL_PHP}-pgsql || \
    die "не удалось установить php${PANEL_PHP}-pgsql"
fi
# Applying a site reloads php-fpm. Without a grace period the master kills
# workers that are still serving the panel, producing random 502 responses.
for ver in "${INSTALLED_PHP[@]}"; do
  conf="/etc/php/${ver}/fpm/php-fpm.conf"
  [[ -f "$conf" ]] || continue
  if grep -qE '^;?[[:space:]]*process_control_timeout[[:space:]]*=' "$conf"; then
    sed -i -E 's/^;?[[:space:]]*process_control_timeout[[:space:]]*=.*/process_control_timeout = 10/' "$conf"
  else
    sed -i '/^\[global\]/a process_control_timeout = 10' "$conf"
  fi
done

# --- Binaries --------------------------------------------------------------
install -d -o root -g root -m 0755 "$LIB_DIR"
for bin in "${BINARIES[@]}"; do
  dest="${BIN_DIR}/${bin}"
  [[ "$bin" == "base200d" || "$bin" == "base200helper" ]] && dest="${LIB_DIR}/${bin}"
  install -o root -g root -m 0755 "${WORKDIR}/${bin}" "$dest"
done
# Removed when the single `base200` entry point was introduced.
rm -f "${BIN_DIR}/base200ctl" "${BIN_DIR}/base200d" "${BIN_DIR}/base200helper"

# --- Configuration ---------------------------------------------------------
CONFIG_FILE=/etc/base200/config.toml
config_defaults() {
  cat <<EOF
panel_domain = ""
updates_mirror = "${MIRROR}"
updates_auto = true
api_socket = "/run/base200/api.sock"
helper_socket = "/run/base200/helper.sock"
db_path = "/var/lib/base200/base200.db"
log_dir = "/var/log/base200"
log_level = "info"
php_default = "${PANEL_PHP}"
api_remote = false
api_bind = "0.0.0.0"
api_port = 8443
api_allowlist = []
api_cors_origins = []
api_tls_cert = "/var/lib/base200/tls/server.crt"
api_tls_key = "/var/lib/base200/tls/server.key"
auth_token_ttl_hours = 24
metrics_interval_seconds = 1
metrics_history_minutes = 60
metrics_alert_cpu = 90
metrics_alert_memory = 90
EOF
}
if [[ ! -f "$CONFIG_FILE" ]]; then
  {
    printf '# Base200 configuration. Managed via: base200 config set <key> <value>\n'
    config_defaults
  } >"$CONFIG_FILE" || die "не удалось записать $CONFIG_FILE"
else
  # Reinstall/upgrade: add keys introduced in newer releases, but never
  # overwrite values already configured by the operator. Keep a backup.
  backup="${CONFIG_FILE}.bak.$(date +%Y%m%d%H%M%S)"
  cp -a "$CONFIG_FILE" "$backup" || die "не удалось создать backup конфига"
  added=0
  while IFS= read -r line; do
    [[ -z "$line" || "$line" =~ ^[[:space:]]*# ]] && continue
    key="${line%%=*}"
    key="${key//[[:space:]]/}"
    [[ -n "$key" ]] || continue
    if ! grep -qE "^[[:space:]]*${key}[[:space:]]*=" "$CONFIG_FILE"; then
      printf '%s\n' "$line" >>"$CONFIG_FILE" || die "не удалось обновить $CONFIG_FILE"
      added=1
    fi
  done < <(config_defaults)
  chmod 0640 "$backup"
  (( added )) && ok "в конфиг добавлены недостающие ключи (backup: $backup)"
  # A previous install may have fallen back to the distribution's PHP 8.3.
  # Once the requested version is actually installed, promote it to the site
  # default; an explicitly requested version is never overridden.
  current_default="$(grep -E '^[[:space:]]*php_default[[:space:]]*=' "$CONFIG_FILE" | head -n1 | cut -d= -f2- | tr -d ' \"')"
  if [[ -n "$current_default" && "$current_default" != "$PANEL_PHP" ]]; then
    requested=0
    for ver in "${PHP_VERSIONS[@]}"; do
      [[ "$ver" == "$current_default" ]] && requested=1
    done
    if [[ $requested -eq 0 ]]; then
      sed -i -E "s#^[[:space:]]*php_default[[:space:]]*=.*#php_default = \"${PANEL_PHP}\"#" "$CONFIG_FILE"
      ok "php_default: ${current_default} → ${PANEL_PHP}"
    fi
  fi
fi
chown root:base200 "$CONFIG_FILE" || die "chown $CONFIG_FILE failed"
chmod 0640 "$CONFIG_FILE" || die "chmod $CONFIG_FILE failed"

# --- Web UI: protected system site (installed by default, no flags) --------
# Code lives outside /var/lib/base200 so nginx (www-data) can traverse it;
# secrets and SQLite state stay in the private /var/lib/base200 directory.
WEB_ROOT="/usr/share/base200/web"

# --- Rotation of Base200's own logs ----------------------------------------
# base200d writes one JSON line per API request, so its log grows forever
# without rotation; the panel's prod.log is a stream handler as well. Site and
# panel nginx logs are rotated by Debian's /etc/logrotate.d/nginx (daily,
# 14 files, compressed). maxsize is checked when logrotate runs (daily cron).
cat >/etc/logrotate.d/base200 <<EOF
/var/log/base200/base200-daemon.log
/var/log/base200/base200-helper.log {
    daily
    maxsize 50M
    rotate 14
    missingok
    notifempty
    compress
    delaycompress
    copytruncate
}

${WEB_ROOT}/var/log/prod.log {
    # The panel writes this file as base200; logrotate refuses a
    # group-writable parent directory without an explicit su directive.
    su base200 base200
    daily
    maxsize 50M
    rotate 14
    missingok
    notifempty
    compress
    delaycompress
    copytruncate
}
EOF
chmod 0644 /etc/logrotate.d/base200

# --- Per-site log rotation -------------------------------------------------
# Site journals live in /var/log/base200/sites/<site> so the panel can give
# every site its own frequency, retention and size ceiling. Debian's nginx
# stanza never sees them. The ceiling is a real limit only if it is checked
# often: a dedicated timer runs logrotate every minute, which merely stats the
# files and rotates a site that is due or over maxsize.
cat >/usr/lib/base200/logrotate-sites <<'EOF'
#!/bin/sh
# Managed by Base200. Rotate per-site nginx logs with the panel's policy.
set -eu
set -- /etc/logrotate.d/base200-site-*
[ -e "$1" ] || exit 0
exec /usr/sbin/logrotate -s /var/lib/base200/logrotate-site.status "$@"
EOF
chmod 0755 /usr/lib/base200/logrotate-sites
cat >/etc/systemd/system/base200-logrotate-sites.service <<'EOF'
[Unit]
Description=Base200 per-site nginx log rotation
[Service]
Type=oneshot
ExecStart=/usr/lib/base200/logrotate-sites
Nice=10
EOF
cat >/etc/systemd/system/base200-logrotate-sites.timer <<'EOF'
[Unit]
Description=Check Base200 per-site log rotation every minute
[Timer]
OnBootSec=1min
OnUnitActiveSec=1min
AccuracySec=10s
[Install]
WantedBy=timers.target
EOF
if [[ -d /run/systemd/system ]]; then
  systemctl daemon-reload
  systemctl enable --now base200-logrotate-sites.timer >/dev/null 2>&1 || true
fi
WEB_ARCHIVE="base200-web-${ARCH}.tar.gz"
step "Установка веб-панели (системный сайт)"
install -d -o root -g root -m 0755 "$(dirname "$WEB_ROOT")"
install -d -o base200 -g base200 -m 0755 "$WEB_ROOT"
verify_web_archive() {
  local archive="$1"
  if [[ -f "${WORKDIR}/SHA256SUMS" ]]; then
    local expected actual
    expected="$(awk -v n="${WEB_ARCHIVE}" '$2 == n { print $1; exit }' "${WORKDIR}/SHA256SUMS")"
    [[ -n "$expected" ]] || die "в SHA256SUMS нет контрольной суммы для ${WEB_ARCHIVE}"
    actual="$(sha256sum "$archive" | awk '{print $1}')"
    [[ "$actual" == "$expected" ]] || die "контрольная сумма ${WEB_ARCHIVE} не совпала"
  elif [[ $downloaded -eq 1 ]]; then
    die "SHA256SUMS отсутствует: веб-архив ${WEB_ARCHIVE} не проверен"
  fi
}
# Reject archives with absolute paths, "..", or non-regular entries (symlinks,
# hardlinks, devices) before extracting anything. Extraction goes into a fresh
# root-owned staging directory, never over a base200-owned tree.
web_archive_safe() {
  local archive="$1" list
  list="$(mktemp)" || return 1
  if ! tar -tzf "$archive" > "$list" 2>/dev/null; then
    rm -f "$list"
    return 1
  fi
  if grep -Eq '(^/|(^|/)\.\.(/|$))' "$list"; then
    rm -f "$list"
    return 1
  fi
  rm -f "$list"
  if tar -tvzf "$archive" 2>/dev/null | awk '{ print substr($1,1,1) }' | grep -Eq '^[^d-]'; then
    return 1
  fi
  return 0
}
unpack_web_archive() {
  local archive="$1" stage
  web_archive_safe "$archive" || die "веб-архив содержит небезопасные пути или ссылки: $archive"
  [[ ! -L "$WEB_ROOT" ]] || die "каталог веб-панели не должен быть символической ссылкой: $WEB_ROOT"
  stage="$(mktemp -d "$(dirname "$WEB_ROOT")/.base200-web-stage.XXXXXX")" || die "не удалось создать staging для веб-панели"
  chmod 0700 "$stage"
  # The archive is built by CI with root-owned files: never trust its owners.
  if ! tar --no-same-owner -xzf "$archive" -C "$stage"; then
    rm -rf "$stage"
    die "не удалось распаковать $archive"
  fi
  chmod -R u-s,g-s "$stage" || true
  rm -rf "$WEB_ROOT"
  mv "$stage" "$WEB_ROOT" || { rm -rf "$stage"; die "не удалось заменить $WEB_ROOT"; }
}
web_ready=0
if local_file "$WEB_ARCHIVE"; then
  verify_web_archive "${SCRIPT_DIR}/${WEB_ARCHIVE}"
  unpack_web_archive "${SCRIPT_DIR}/${WEB_ARCHIVE}" && web_ready=1
elif local_file "web.tar.gz"; then
  verify_web_archive "${SCRIPT_DIR}/web.tar.gz"
  unpack_web_archive "${SCRIPT_DIR}/web.tar.gz" && web_ready=1
elif copy_mirror "$WEB_ARCHIVE" "${WORKDIR}/web.tar.gz"; then
  verify_web_archive "${WORKDIR}/web.tar.gz"
  unpack_web_archive "${WORKDIR}/web.tar.gz" && web_ready=1
elif command -v curl >/dev/null 2>&1 && \
     curl -fsSL --max-time 180 "${MIRROR%/}/${WEB_ARCHIVE}" -o "${WORKDIR}/web.tar.gz"; then
  verify_web_archive "${WORKDIR}/web.tar.gz"
  unpack_web_archive "${WORKDIR}/web.tar.gz" && web_ready=1
fi
# Development path: sources next to install.sh, dependencies built locally.
if [[ $web_ready -eq 0 && -f "${SCRIPT_DIR}/web/composer.json" ]]; then
  cp -a "${SCRIPT_DIR}/web/." "$WEB_ROOT/"
  # `command -v composer` is useless here: composer() above is a spinner wrapper,
  # so the check always succeeds and the download is skipped, leaving the web
  # build to fail with "No such file or directory".
  if [[ ! -x /usr/local/bin/composer ]]; then
    say "устанавливаем Composer для сборки веб-панели"
    curl -fsSL https://getcomposer.org/download/latest-stable/composer.phar -o /usr/local/bin/composer || \
      die "не удалось скачать Composer"
    chmod 0755 /usr/local/bin/composer
  fi
  export COMPOSER_ALLOW_SUPERUSER=1
  install -d -o base200 -g base200 -m 0750 /var/lib/base200/.composer
  (cd "$WEB_ROOT" && COMPOSER_HOME=/var/lib/base200/.composer \
    composer install --no-dev --no-scripts --no-interaction --no-progress --optimize-autoloader) || \
    die "Composer не установил зависимости веб-панели"
  web_ready=1
fi
# --- Database admin tools -------------------------------------------------
# phpMyAdmin and phpPgAdmin are served under /pma and /pgadmin on the panel
# port and are reachable only with a valid panel session (nginx auth_request).
if has "${TOOLS[*]}" pma || has "${TOOLS[*]}" pgadmin; then
  step "Установка веб-инструментов: ${TOOLS[*]}"
  tool_packages=''
  if has "${TOOLS[*]}" pma; then tool_packages="${tool_packages} phpmyadmin"; fi
  if has "${TOOLS[*]}" pgadmin; then tool_packages="${tool_packages} phppgadmin"; fi
  export DEBIAN_FRONTEND=noninteractive
  echo 'phpmyadmin phpmyadmin/dbconfig-install boolean false' | debconf-set-selections
  echo 'phpmyadmin phpmyadmin/reconfigure-webserver multiselect' | debconf-set-selections
  if apt-get install -y -qq --no-install-recommends ${tool_packages}; then
    ok "Веб-инструменты установлены"
  else
    die "не удалось установить веб-инструменты: ${tool_packages}"
  fi
  if has "${TOOLS[*]}" pma && [[ -d /etc/phpmyadmin ]]; then
    install -d -o root -g root -m 0755 /etc/phpmyadmin/conf.d
    PMA_SECRET="$(openssl rand -hex 32 2>/dev/null || head -c 32 /dev/urandom | base64 | tr -d '/+=')"
    cat >/etc/phpmyadmin/conf.d/base200.php <<EOF
<?php
// Managed by Base200. Operators log in with their database user credentials.
\$cfg['blowfish_secret'] = '${PMA_SECRET}';
\$cfg['Servers'][1]['host'] = 'localhost';
\$cfg['Servers'][1]['port'] = 3306;
\$cfg['Servers'][1]['auth_type'] = 'cookie';
\$cfg['Servers'][1]['AllowNoPassword'] = false;
EOF
    # The panel's FPM pool runs as base200 and serves /pma, so phpMyAdmin's
    # configuration and temp directory must be accessible to that user. With
    # root:www-data 0640 phpMyAdmin silently lost its host/auth settings and
    # refused every login.
    chown root:base200 /etc/phpmyadmin/conf.d/base200.php
    chmod 0640 /etc/phpmyadmin/conf.d/base200.php
    for tool_cfg in /var/lib/phpmyadmin/blowfish_secret.inc.php /etc/phpmyadmin/config-db.php; do
      if [[ -e "$tool_cfg" ]]; then
        chown root:base200 "$tool_cfg"
        chmod 0640 "$tool_cfg"
      fi
    done
    install -d -o base200 -g base200 -m 0700 /var/lib/phpmyadmin/tmp
  fi
  if has "${TOOLS[*]}" pgadmin && [[ -f /etc/phppgadmin/config.inc.php ]]; then
    # phpPgAdmin blocks some account names by default; panel DB users are
    # ordinary roles and must be able to log in.
    sed -i "s/^\(\s*\$conf\['extra_login_security'\]\s*=\s*\)true;/\1false;/" /etc/phppgadmin/config.inc.php 2>/dev/null || true
  fi
fi

# The panel hides links for tools that were not selected.
printf '%s\n' "${TOOLS[*]}" >/etc/base200/installed-tools
chmod 0644 /etc/base200/installed-tools

if [[ $web_ready -eq 0 ]]; then
  warn "пакет веб-панели не найден рядом с install.sh и на ${MIRROR}; системный сайт пропущен (нужен ${WEB_ARCHIVE})"
else
  PANEL_DOMAIN="$(grep -E '^panel_domain\s*=' /etc/base200/config.toml | head -n1 | cut -d= -f2- | tr -d ' \"' || true)"
  [[ -n "$PANEL_DOMAIN" ]] || PANEL_DOMAIN="panel.$(hostname -f 2>/dev/null || hostname)"
  PANEL_REGEX="^$(printf '%s' "$PANEL_DOMAIN" | sed 's/\./\\./g')$"
  APP_SECRET="$(openssl rand -hex 24 2>/dev/null || head -c 24 /dev/urandom | base64 | tr -d '/+=' )"
  # Write the secret-bearing env into a root-owned temp file; it is moved into
  # the webroot only after the web tree is prepared, replacing any symlink
  # atomically instead of following it.
  ENV_LOCAL_TMP="$(mktemp /etc/base200/.env.local.XXXXXX)" || die "не удалось создать временный .env.local"
  chmod 0600 "$ENV_LOCAL_TMP"
  cat >"$ENV_LOCAL_TMP" <<EOF
APP_ENV=prod
APP_SECRET=${APP_SECRET}
PANEL_TITLE_SUFFIX="Base200 FAST HOSTING PANEL"
PANEL_HOST=${PANEL_DOMAIN}
PANEL_HOST_REGEX=${PANEL_REGEX}
DEFAULT_URI=https://${PANEL_IP}:${PANEL_PORT}
CORE_API_SOCKET=/run/base200/api.sock
PANEL_DATABASE_URL=sqlite:////var/lib/base200/panel.db
PANEL_SESSION_DSN=sqlite:/var/lib/base200/panel.db
EOF
  chown base200:base200 "$ENV_LOCAL_TMP"
  chmod 0640 "$ENV_LOCAL_TMP"

  # The panel pool must exist in exactly one PHP version. After switching the
  # panel PHP (e.g. the old 8.3 fallback replaced by the requested 8.4) a stale
  # pool in another version keeps /run/php/base200-panel.sock and the new FPM
  # refuses to start with "Another FPM instance seems to already listen".
  for stale in /etc/php/*/fpm/pool.d/base200-panel.conf; do
    [[ -e "$stale" ]] || continue
    [[ "$stale" == "/etc/php/${PANEL_PHP}/fpm/pool.d/base200-panel.conf" ]] && continue
    stale_ver="${stale#/etc/php/}"; stale_ver="${stale_ver%%/*}"
    rm -f "$stale"
    systemctl reload "php${stale_ver}-fpm" >/dev/null 2>&1 || true
  done
  rm -f /run/php/base200-panel.sock

  install -d -o root -g root -m 0755 /etc/php/${PANEL_PHP}/fpm/pool.d
  cat >/etc/php/${PANEL_PHP}/fpm/pool.d/base200-panel.conf <<'EOF'
[base200-panel]
user = base200
group = base200
listen = /run/php/base200-panel.sock
listen.owner = www-data
listen.group = www-data
listen.mode = 0660
pm = ondemand
pm.max_children = 5
pm.process_idle_timeout = 10s
chdir = /usr/share/base200/web
clear_env = no
php_admin_flag[log_errors] = on
php_admin_value[error_log] = /var/log/base200/panel-php-error.log
EOF
  for pair in "APP_ENV:prod" "APP_DEBUG:0" "PANEL_HOST:${PANEL_DOMAIN}" "PANEL_HOST_REGEX:${PANEL_REGEX}" \
              "DEFAULT_URI:http://${PANEL_IP}:${PANEL_PORT}" "CORE_API_SOCKET:/run/base200/api.sock" \
              "PANEL_DATABASE_URL:sqlite:////var/lib/base200/panel.db" \
              "PANEL_SESSION_DSN:sqlite:/var/lib/base200/panel.db" "APP_SECRET:${APP_SECRET}"; do
    key="${pair%%:*}"
    value="${pair#*:}"
    printf 'env[%s] = "%s"\n' "$key" "$value" >>/etc/php/${PANEL_PHP}/fpm/pool.d/base200-panel.conf
  done
  # The pool config embeds APP_SECRET in plaintext env[] entries.
  chown root:base200 /etc/php/${PANEL_PHP}/fpm/pool.d/base200-panel.conf
  chmod 0640 /etc/php/${PANEL_PHP}/fpm/pool.d/base200-panel.conf

  # php-fpm ships with ProtectSystem=full: /usr is read-only for it, while the panel
  # writes its cache and logs to ${WEB_ROOT}/var. Without this exception every
  # request dies with "Unable to write in the cache directory" and no log line is
  # produced anywhere, which is undebuggable from the outside.
  install -d -o root -g root -m 0755 /etc/systemd/system/php${PANEL_PHP}-fpm.service.d
  cat >/etc/systemd/system/php${PANEL_PHP}-fpm.service.d/base200-panel.conf <<EOF
[Service]
ReadWritePaths=${WEB_ROOT}/var
EOF
  chmod 0644 /etc/systemd/system/php${PANEL_PHP}-fpm.service.d/base200-panel.conf
  systemctl daemon-reload

  # Only the tools selected during setup get public locations. The fragment
  # lives outside conf.d (which nginx includes at the http level) and is pulled
  # into the panel server block below.
  rm -f /etc/nginx/conf.d/base200-tools.conf
  cat >/etc/nginx/base200-tools.conf <<EOF
    location = /base200-tools-auth {
        internal;
        include fastcgi_params;
        fastcgi_pass unix:/run/php/base200-panel.sock;
        fastcgi_param REQUEST_URI /base200-tools-auth;
        fastcgi_param SCRIPT_NAME /index.php;
        fastcgi_param PATH_INFO /base200-tools-auth;
        fastcgi_param SCRIPT_FILENAME \$realpath_root/index.php;
        fastcgi_param DOCUMENT_ROOT \$realpath_root;
    }
EOF
  if has "${TOOLS[*]}" pma; then
    cat >>/etc/nginx/base200-tools.conf <<'EOF'
    location = /pma { return 301 /pma/; }
    location ^~ /pma/ {
        auth_request /base200-tools-auth;
        alias /usr/share/phpmyadmin/;
        index index.php;
        location ~ \.php$ {
            include fastcgi_params;
            fastcgi_pass unix:/run/php/base200-panel.sock;
            fastcgi_param SCRIPT_FILENAME $request_filename;
            fastcgi_param DOCUMENT_ROOT /usr/share/phpmyadmin;
        }
    }
EOF
  fi
  if has "${TOOLS[*]}" pgadmin; then
    cat >>/etc/nginx/base200-tools.conf <<'EOF'
    location = /pgadmin { return 301 /pgadmin/; }
    location ^~ /pgadmin/ {
        auth_request /base200-tools-auth;
        alias /usr/share/phppgadmin/;
        index index.php;
        location ~ \.php$ {
            include fastcgi_params;
            fastcgi_pass unix:/run/php/base200-panel.sock;
            fastcgi_param SCRIPT_FILENAME $request_filename;
            fastcgi_param DOCUMENT_ROOT /usr/share/phppgadmin;
        }
    }
EOF
  fi

  # Тело панельного vhost общее для HTTP-порта и для 443: сертификат панели
  # выпускает certbot, а TLS-блок дописывает ядро (sites.PanelTLSVhost), когда
  # сертификат уже лежит на диске — nginx не стартует с отсутствующим файлом.
  cat >/etc/nginx/base200-panel-server.inc <<EOF
    root ${WEB_ROOT}/public;
    index index.php;
    access_log /var/log/nginx/base200-panel.access.log;
    error_log /var/log/nginx/base200-panel.error.log;
    # Certbot issue/renew waits synchronously; the panel cannot see the result
    # if nginx cuts the FastCGI request at the 60s default.
    fastcgi_read_timeout 600s;

    # HTTP-01: challenge для домена панели отдаётся с того порта, который
    # слушает панель (плюс отдельный блок на :80, если порт другой).
    location ^~ /.well-known/acme-challenge/ { root ${ACME_WEBROOT}; }

    # PHP-FPM down or restarting: nginx still answers with a readable page
    # instead of its built-in 502 (the static file works without PHP).
    error_page 502 503 504 /base200-error.html;
    location = /base200-error.html {
        root ${WEB_ROOT}/public;
        internal;
    }

    include /etc/nginx/base200-tools.conf;
    location / {
        try_files \$uri /index.php\$is_args\$args;
    }
    location ~ ^/index\.php(/|\$) {
        include fastcgi_params;
        fastcgi_pass unix:/run/php/base200-panel.sock;
        fastcgi_param SCRIPT_FILENAME \$realpath_root\$fastcgi_script_name;
        fastcgi_param DOCUMENT_ROOT \$realpath_root;
        fastcgi_split_path_info ^(.+\.php)(/.*)\$;
        internal;
    }
    location ~ \.php\$ { return 404; }
EOF

  cat >/etc/nginx/conf.d/base200-panel.conf <<EOF
server {
    listen ${PANEL_PORT};
    server_name ${PANEL_DOMAIN} _;
    include /etc/nginx/base200-panel-server.inc;
}
EOF

  # certbot приходит на :80, поэтому домен панели должен отвечать там, даже
  # когда сама панель живёт на своём порту. При PANEL_PORT=80 блок не нужен.
  rm -f /etc/nginx/conf.d/base200-panel-acme.conf
  if [[ "${PANEL_PORT}" != "80" ]]; then
    cat >/etc/nginx/conf.d/base200-panel-acme.conf <<EOF
server {
    listen 80;
    listen [::]:80;
    server_name ${PANEL_DOMAIN};
    location ^~ /.well-known/acme-challenge/ { root ${ACME_WEBROOT}; }
    location / { return 301 https://${PANEL_DOMAIN}:${PANEL_PORT}\$request_uri; }
}
EOF
  fi

  # macOS AppleDouble/DS_Store junk from older source deployments must not stay
  # in the webroot (copies overwrite files but never remove stale entries).
  find "$WEB_ROOT" \( -name '._*' -o -name '.DS_Store' \) -type f -delete 2>/dev/null || true
  # Web code stays root-owned (base200 may only read it); only var/ and
  # .env.local are writable/readable by the panel service. This prevents a
  # compromised panel process from planting symlinks that a later root update
  # or chown/chmod would follow.
  chown -R root:root "$WEB_ROOT" || die "chown $WEB_ROOT failed"
  chmod -R a+rX,go-w "$WEB_ROOT" || die "chmod $WEB_ROOT failed"
  install -d -o base200 -g base200 -m 0750 "$WEB_ROOT/var"
  chown base200:base200 "$WEB_ROOT/var"
  # Seal the env file last: mv replaces a symlink rather than following it and
  # no chown/chmod follows the move.
  mv -f "$ENV_LOCAL_TMP" "$WEB_ROOT/.env.local" || die "не удалось защитить $WEB_ROOT/.env.local"
  ENV_LOCAL_TMP=''
  [[ -f "$WEB_ROOT/bin/console" && ! -L "$WEB_ROOT/bin/console" ]] || die "$WEB_ROOT/bin/console отсутствует или является ссылкой"
  chmod 0755 "$WEB_ROOT/bin/console"
  # A fresh package must not reuse a compiled container from another config.
  rm -rf "$WEB_ROOT/var/cache"
  # doctrine:migrations runs as base200 so var/ stays owned by the service.
  [[ -x "$WEB_ROOT/bin/console" ]] || die "$WEB_ROOT/bin/console отсутствует"
  su -s /bin/sh base200 -c "cd '$WEB_ROOT' && APP_ENV=prod APP_DEBUG=0 php${PANEL_PHP} bin/console doctrine:migrations:migrate --no-interaction" || \
    die "миграции панели не выполнились"
  nginx -t || die "проверка nginx не прошла"
  systemctl reload nginx || die "не удалось перезагрузить nginx"
  systemctl restart php${PANEL_PHP}-fpm || die "не удалось перезапустить php${PANEL_PHP}-fpm"
  say "Web UI: http://${PANEL_DOMAIN}:${PANEL_PORT}/ (system site, not listed as a user site)"
fi

# --- systemd units ---------------------------------------------------------
step "Запуск служб Base200"
cat >/etc/systemd/system/base200helper.service <<'EOF'
[Unit]
Description=Base200 privileged helper
After=network.target

[Service]
Type=simple
User=root
Group=root
ExecStart=/usr/lib/base200/base200helper --config /etc/base200/config.toml
Restart=on-failure
RestartSec=2
# Conservative hardening: the helper legitimately runs apt/chown and writes
# /etc, /var/www and /var/lib, so ProtectSystem=strict would break it.
NoNewPrivileges=true
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK
ProtectHome=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
# Effective if ProtectSystem is enabled after a future helper refactor.
ReadWritePaths=/etc/base200 /etc/nginx /etc/ssh /etc/php /etc/cron.d /etc/fail2ban /etc/apt /etc/ssl /var/www /var/lib/base200 /var/log/base200 /run/base200 /var/cache/apt /var/lib/apt /var/lib/dpkg

[Install]
WantedBy=multi-user.target
EOF

cat >/etc/systemd/system/base200d.service <<'EOF'
[Unit]
Description=Base200 API daemon
After=network.target base200helper.service
Requires=base200helper.service

[Service]
Type=simple
User=base200
Group=base200
# Recreate/chown the runtime dir before exec. RuntimeDirectory= is not used
# on purpose: systemd removes that directory when the daemon stops, which
# would delete the helper's socket as well.
ExecStartPre=+/usr/bin/install -d -o base200 -g base200 -m 0750 /run/base200
ExecStart=/usr/lib/base200/base200d --config /etc/base200/config.toml
Restart=on-failure
RestartSec=2
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload || die "systemctl daemon-reload failed"
systemctl reset-failed base200helper.service base200d.service 2>/dev/null || true
systemctl enable base200helper.service base200d.service || die "не удалось включить службы Base200"
systemctl enable --now ssh.service 2>/dev/null || true
systemctl restart base200helper.service || die "не удалось запустить base200helper"
systemctl restart base200d.service || die "не удалось запустить base200d"

# --- Initial administrator ------------------------------------------------
for _ in $(seq 1 30); do
  base200 status >/dev/null 2>&1 && break
  sleep 0.5
done
if ((${#DATABASES[@]} || ${#CACHE_SERVICES[@]})); then
  step "Установка выбранных сервисов"
  service_installed() {
    base200 service list 2>/dev/null | awk -v n="$1" '$1 == n { print $3; found = 1 } END { if (!found) print "false" }'
  }
  declare -A SERVICE_JOB=()
  for svc in "${DATABASES[@]}" "${CACHE_SERVICES[@]}"; do
    if [[ "$(service_installed "$svc")" == "true" ]]; then
      ok "${svc}: уже установлен"
    else
      say "ставим ${svc} (через очередь заданий)"
      job_out="$(base200 service install "$svc" 2>&1)" || true
      job_id="$(printf '%s' "$job_out" | sed -n 's/.*job #\([0-9][0-9]*\).*/\1/p' | head -n1)"
      [[ -n "$job_id" ]] || die "не удалось поставить задание установки ${svc}: ${job_out}"
      SERVICE_JOB["$svc"]="$job_id"
    fi
  done
  for svc in "${DATABASES[@]}" "${CACHE_SERVICES[@]}"; do
    state='false'
    failure=''
    for _ in $(seq 1 300); do
      state="$(service_installed "$svc")"
      [[ "$state" == "true" ]] && break
      job_id="${SERVICE_JOB[$svc]:-}"
      # A failed job never flips the package flag: without this check the
      # installer waited out the whole timeout and then reported success while
      # the service was not installed at all.
      if [[ -n "$job_id" ]] && base200 job status "$job_id" 2>/dev/null | head -n1 | grep -q 'failed'; then
        failure="$(base200 job status "$job_id" 2>/dev/null | sed -n 's/^  error:    //p' | head -c 600)"
        break
      fi
      sleep 1
    done
    if [[ "$state" == "true" ]]; then
      ok "${svc}: установлен"
    elif [[ -n "$failure" ]]; then
      die "${svc}: задание установки #${job_id} упало — ${failure}"
    else
      die "${svc}: не установился за 300 с — смотрите 'base200 service list' и 'base200 job list'"
    fi
  done
fi

step "Создание администратора"
ADMIN_READY=0
ADMIN_PASS=''
if base200 user list 2>/dev/null | \
   awk 'NR > 1 && $3 == "admin" && $4 == "true" { found = 1 } END { exit !found }'; then
  ADMIN_READY=1
  ADMIN_PASS="$(cat /root/.base200-admin-password 2>/dev/null || true)"
  ok "активный администратор уже существует"
else
  # A password file from a failed previous run does not mean an admin exists.
  rm -f /root/.base200-admin-password
  ADMIN_PASS="$(openssl rand -base64 18 2>/dev/null || head -c 24 /dev/urandom | base64)"
  if printf '%s' "$ADMIN_PASS" | base200 user create admin --password-stdin --role admin >/dev/null 2>&1; then
    ADMIN_READY=1
    umask 077
    printf '%s\n' "$ADMIN_PASS" >/root/.base200-admin-password
    chmod 0600 /root/.base200-admin-password
    ok "Администратор создан: admin · пароль показан ниже и сохранён в /root/.base200-admin-password"
  else
    die "не удалось создать администратора: base200 user create admin --role admin --password-stdin"
  fi
fi
(( ADMIN_READY == 1 )) || die "администратор не создан"

if [[ $SCREEN -eq 1 ]]; then
  EXPLAIN=("${C_BOLD}${C_GREEN}Base200 ${BASE200_VER} установлен${C_RESET}"
           "Проверка: base200 status"
           "Домен панели: base200 config set panel.domain panel.example.com"
           "Удаление: base200 uninstall --yes")
  CONTENT=()
  if [[ $ADMIN_READY -eq 1 ]]; then
    CONTENT+=("${C_BOLD}${C_BLUE}Доступ к панели${C_RESET}" '')
    CONTENT+=("  ${C_DIM}URL:      ${C_CYAN}https://${PANEL_IP}:${PANEL_PORT}/${C_RESET}")
    CONTENT+=("  ${C_DIM}Сертификат: ${C_RESET}самоподписанный, браузер предупредит")
    CONTENT+=("  ${C_DIM}Логин:    ${C_GREEN}admin${C_RESET}")
    if [[ -n "$ADMIN_PASS" ]]; then
      CONTENT+=("  ${C_DIM}Пароль:   ${C_YELLOW}${ADMIN_PASS}${C_RESET}")
      CONTENT+=("  ${C_DIM}Файл:     ${C_RESET}/root/.base200-admin-password")
    else
      CONTENT+=("  ${C_DIM}Пароль:   ${C_DIM}неизвестен (администратор уже существует)${C_RESET}")
    fi
    CONTENT+=("  ${C_DIM}Смена:    ${C_RESET}base200 user passwd admin")
  fi
  CONTENT_MODE='pick'
  STAGE=''
  ui_render
  out '\n'
else
  printf '\n%b%s%b\n' "$C_BOLD$C_GREEN" "Base200 ${BASE200_VER} установлен" "$C_RESET"
  say "Проверка: base200 status"
  say "Домен панели: base200 config set panel.domain panel.example.com"
  say "Удаление: base200 uninstall --yes"
  if [[ $ADMIN_READY -eq 1 ]]; then
    printf '\n%b%s%b\n' "$C_BOLD$C_BLUE" "Доступ к панели" "$C_RESET"
    printf '  %sURL:      %bhttps://%s:%s/%b\n' "$C_DIM" "$C_CYAN" "$PANEL_IP" "$PANEL_PORT" "$C_RESET"
    printf '  %sСертификат: %s\n' "$C_DIM" "самоподписанный, браузер предупредит"
    printf '  %sЛогин:    %badmin%b\n' "$C_DIM" "$C_GREEN" "$C_RESET"
    if [[ -n "$ADMIN_PASS" ]]; then
      printf '  %sПароль:   %b%s%b\n' "$C_DIM" "$C_YELLOW" "$ADMIN_PASS" "$C_RESET"
      printf '  %sФайл:     %s\n' "$C_DIM" "/root/.base200-admin-password"
    else
      printf '  %sПароль:   %s\n' "$C_DIM" "неизвестен (администратор уже существует)"
    fi
    printf '  %sСмена:    %s\n' "$C_DIM" "base200 user passwd admin"
  fi
  printf '\n'
fi
