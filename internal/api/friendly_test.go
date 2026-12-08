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
