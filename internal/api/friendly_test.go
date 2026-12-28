package api

import (
	"strings"
	"testing"
)

func TestFriendlyErrors(t *testing.T) {
	cases := map[string]string{
		`invalid site name "b": use 2..32 lowercase letters, digits or hyphens`: "Неправильный адрес сайта",
		`invalid domain "http://example.com"`:                                   "Неправильный адрес сайта",
		`unknown preset symfony9`:                                               "Неизвестный пресет «symfony9»",
		`invalid database name`:                                                 "Неправильное имя базы",
		`engine must be postgresql, mysql or redis`:                             "Выберите движок",
		`authentication required`:                                               "Нужно войти в панель",
		`PHP 7.2 is end-of-life since 2023-11-28`:                               "end-of-life",
	}
	for raw, want := range cases {
		got := friendlyError(raw)
		if !strings.Contains(got, want) {
			t.Errorf("friendlyError(%q) = %q, want substring %q", raw, got, want)
		}
		if strings.HasPrefix(got, "invalid ") {
			t.Errorf("friendlyError(%q) is still raw English: %q", raw, got)
		}
	}
}

func TestFriendlyRuntimeErrors(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{
			"Saving debug log to /var/log/letsencrypt/letsencrypt.log\n" +
				"Requesting a certificate for fvds.ru\n" +
				`An unexpected error occurred: Error creating new order :: too many certificates (50) already issued for "fvds.ru". Retry after 2026-12-29 09:56:31 UTC.`,
			"Лимит Let’s Encrypt: для домена «fvds.ru» уже выдано 50 сертификатов",
		},
		{"DNS problem: NXDOMAIN looking up A for example.com - check that a DNS record exists", "Проверка DNS не пройдена"},
		{"Invalid response from http://example.com/.well-known/acme-challenge/abc: 403 Forbidden", "сервер вернул 403"},
		{"Invalid response from http://example.com/.well-known/acme-challenge/abc: 404 Not Found", "сервер вернул 404"},
		{"E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 1234 (apt-get)", "Пакетный менеджер занят"},
		{"E: Unable to locate package php7.4-imagick", "Пакет «php7.4-imagick» не найден"},
		{"Job for php7.4-fpm.service failed because the control process exited with error code.", "Служба «php7.4-fpm.service» не запустилась"},
		{"helper: mkdir /var/www/users/x: permission denied", "Недостаточно прав"},
		{
			"helper: Creating nginx config\nline two\nSomething unexpected happened\nAsk for help at https://example.com",
			"Ошибка при настройке сервера: Something unexpected happened",
		},
	}
	for _, tc := range cases {
		got := friendlyError(tc.raw)
		if !strings.Contains(got, tc.want) {
			t.Errorf("friendlyError(%q) = %q, want substring %q", tc.raw, got, tc.want)
		}
		if strings.Contains(got, "\n") {
			t.Errorf("friendlyError(%q) returned multiline %q", tc.raw, got)
		}
		if strings.Contains(got, "Saving debug log") || strings.Contains(got, "Ask for help") {
			t.Errorf("friendlyError(%q) leaked raw output: %q", tc.raw, got)
		}
	}
}
