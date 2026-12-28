package api

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	ansiRe         = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	acmeLimitRe    = regexp.MustCompile(`(?i)too many certificates \((\d+)\) already issued for[:\s]+"?([a-z0-9.-]+)"?`)
	acmeRetryRe    = regexp.MustCompile(`(?i)retry after\s+(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}(?:\s*UTC)?)`)
	aptPkgRe       = regexp.MustCompile(`(?i)Unable to locate package ([a-z0-9][a-z0-9+.-]*)`)
	aptNoCandRe    = regexp.MustCompile(`(?i)Package '([^']+)' has no installation candidate`)
	unitNotFoundRe = regexp.MustCompile(`(?i)Unit ([a-z0-9@_.-]+) not found`)
	unitFailedRe   = regexp.MustCompile(`(?i)(?:Failed to start|Job for) ([a-z0-9@_.-]+)(?: failed)?`)
)

// friendlyRuntimeError turns known runtime output (certbot, apt, dpkg,
// systemd, filesystem and helper errors) into a short readable sentence.
// It returns false for unknown messages so the caller can keep its normal
// validator translations and fallback.
func friendlyRuntimeError(message string) (string, bool) {
	raw := strings.TrimSpace(ansiRe.ReplaceAllString(message, ""))
	lower := strings.ToLower(raw)

	// Let's Encrypt / certbot -------------------------------------------------
	if m := acmeLimitRe.FindStringSubmatch(raw); len(m) == 3 {
		msg := fmt.Sprintf("Лимит Let’s Encrypt: для домена «%s» уже выдано %s сертификатов за 7 дней.", m[2], m[1])
		if r := acmeRetryRe.FindStringSubmatch(raw); len(r) == 2 {
			msg += " Повторите после " + strings.TrimSpace(r[1]) + "."
		} else {
			msg += " Повторите позже."
		}
		return msg, true
	}
	if strings.Contains(lower, "too many failed authorizations recently") {
		return "Лимит Let’s Encrypt: слишком много неудачных проверок домена за последний час. Повторите через час.", true
	}
	if strings.Contains(lower, "dns problem:") {
		detail := strings.TrimSpace(afterLabel(raw, "dns problem:"))
		detail = strings.Join(strings.Fields(detail), " ")
		if strings.Contains(strings.ToUpper(detail), "NXDOMAIN") {
			return "Проверка DNS не пройдена: для домена нет A/AAAA-записи (NXDOMAIN). Проверьте DNS-записи домена.", true
		}
		if detail != "" {
			return "Проверка DNS не пройдена: " + truncateRunes(detail, 180) + ". Проверьте A/AAAA-записи домена.", true
		}
		return "Проверка DNS не пройдена. Проверьте A/AAAA-записи домена.", true
	}
	if strings.Contains(lower, "problem binding to port 80") {
		return "Порт 80 занят другим веб-сервером: certbot не смог запустить проверку домена.", true
	}
	if strings.Contains(lower, "invalid response from") ||
		strings.Contains(lower, "some challenges have failed") ||
		strings.Contains(lower, "the server could not connect") ||
		strings.Contains(lower, "timeout during connect") ||
		strings.Contains(lower, "failed to connect") {
		switch {
		case strings.Contains(lower, "403") || strings.Contains(lower, "forbidden"):
			return "Проверка HTTP-01 не прошла: сервер вернул 403 на /.well-known/acme-challenge/. Проверьте, что этот путь отдаётся из /var/www/base200-acme и в vhost нет запрещающего return.", true
		case strings.Contains(lower, "404") || strings.Contains(lower, "not found"):
			return "Проверка HTTP-01 не прошла: сервер вернул 404 на /.well-known/acme-challenge/. Проверьте, что этот путь отдаётся из /var/www/base200-acme.", true
		case strings.Contains(lower, "did not match") || strings.Contains(lower, "key authorization"):
			return "Проверка HTTP-01 не прошла: сервер отдал неверный файл проверки. Проверьте, что /.well-known/acme-challenge/ ведёт в /var/www/base200-acme.", true
		default:
			return "Проверка HTTP-01 не прошла: Let’s Encrypt не смог подключиться к сайту по порту 80. Проверьте, что домен указывает на этот сервер и порт 80 открыт.", true
		}
	}

	// apt / dpkg --------------------------------------------------------------
	switch {
	case strings.Contains(lower, "could not get lock") ||
		strings.Contains(lower, "unable to acquire the dpkg frontend lock") ||
		strings.Contains(lower, "is another process using it"):
		return "Пакетный менеджер занят другой операцией (apt/dpkg). Подождите несколько минут и повторите.", true
	case strings.Contains(lower, "dpkg was interrupted"):
		return "Установка пакетов была прервана. Повторите операцию; если ошибка останется — выполните на сервере «dpkg --configure -a».", true
	case aptPkgRe.MatchString(raw):
		m := aptPkgRe.FindStringSubmatch(raw)
		return "Пакет «" + m[1] + "» не найден в репозитории.", true
	case aptNoCandRe.MatchString(raw):
		m := aptNoCandRe.FindStringSubmatch(raw)
		return "Пакет «" + m[1] + "» недоступен для установки в текущих репозиториях.", true
	case strings.Contains(lower, "temporary failure resolving") ||
		strings.Contains(lower, "could not resolve"):
		return "Не удалось подключиться к репозиториям пакетов: проверьте DNS и сеть сервера.", true
	}

	// systemd / services ------------------------------------------------------
	if m := unitNotFoundRe.FindStringSubmatch(raw); len(m) == 2 {
		return "Служба «" + m[1] + "» не найдена на сервере.", true
	}
	if m := unitFailedRe.FindStringSubmatch(raw); len(m) == 2 {
		return "Служба «" + m[1] + "» не запустилась. Проверьте её состояние: systemctl status " + m[1] + ".", true
	}

	// Filesystem / database errors --------------------------------------------
	switch {
	case strings.Contains(lower, "no space left on device"):
		return "На сервере недостаточно свободного места на диске.", true
	case strings.Contains(lower, "read-only file system"):
		return "Файловая система доступна только для чтения.", true
	case strings.Contains(lower, "access denied for user"):
		return "База данных отклонила доступ. Проверьте логин и пароль пользователя базы.", true
	case strings.Contains(lower, "unknown database"):
		return "База данных не найдена на сервере.", true
	case strings.Contains(lower, "can't connect to local mysql server") ||
		strings.Contains(lower, "could not connect to server"):
		return "Не удалось подключиться к серверу базы данных. Проверьте, что служба запущена.", true
	case strings.Contains(lower, "permission denied"):
		return "Недостаточно прав для доступа к файлу или каталогу на сервере.", true
	}

	// Context wrappers or raw helper output: collapse to one short line.
	if strings.Contains(lower, "helper: ") ||
		strings.HasPrefix(lower, "nginx test failed") ||
		strings.HasPrefix(lower, "php-fpm ") ||
		strings.HasPrefix(lower, "create site directory") ||
		strings.HasPrefix(lower, "write nginx config") ||
		strings.HasPrefix(lower, "nginx reload") {
		summary := summarizeToolError(raw)
		if summary == "" {
			summary = "внутренняя ошибка"
		}
		return "Ошибка при настройке сервера: " + summary, true
	}

	return "", false
}

func afterLabel(raw, label string) string {
	idx := strings.Index(strings.ToLower(raw), strings.ToLower(label))
	if idx < 0 {
		return ""
	}
	rest := raw[idx+len(label):]
	if lineEnd := strings.IndexAny(rest, "\r\n"); lineEnd >= 0 {
		rest = rest[:lineEnd]
	}
	return strings.TrimSpace(rest)
}

func summarizeToolError(raw string) string {
	if idx := strings.LastIndex(raw, "helper: "); idx >= 0 {
		raw = raw[idx+len("helper: "):]
	}
	lines := strings.Split(raw, "\n")
	candidate := ""
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "Saving debug log") ||
			strings.HasPrefix(line, "Requesting a certificate") ||
			strings.HasPrefix(line, "Ask for help") ||
			strings.HasPrefix(line, "See the logfile") ||
			strings.HasPrefix(line, "Hint:") {
			continue
		}
		candidate = line
		break
	}
	if candidate == "" {
		candidate = strings.TrimSpace(raw)
	}
	candidate = strings.Join(strings.Fields(candidate), " ")
	return truncateRunes(candidate, 240)
}

func truncateRunes(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max]) + "…"
}
