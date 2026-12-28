// Package tools is the registry of developer CLI tools that can be installed
// from the panel. Packages go to the system PATH (/usr/bin, /usr/local/bin),
// so they are available immediately over SSH to every hosting account.
package tools

import "os"

// Definition is one installable CLI tool.
type Definition struct {
	Key         string
	Name        string
	Description string
	// Binary is the absolute path checked to decide whether the tool is
	// already installed. Checked from the daemon (read-only stat).
	Binary   string
	Packages []string
	// Composer is installed from the official installer instead of apt.
	Composer bool
}

// All returns the curated registry. Only these keys are accepted by the
// privileged helper, so the list is also the allowlist.
func All() []Definition {
	return []Definition{
		{Key: "git", Name: "Git", Description: "Система контроля версий; нужна для деплоя и Composer.",
			Binary: "/usr/bin/git", Packages: []string{"git"}},
		{Key: "composer", Name: "Composer", Description: "Менеджер зависимостей PHP (официальный установщик).",
			Binary: "/usr/local/bin/composer", Composer: true},
		{Key: "unzip", Name: "unzip", Description: "Распаковка ZIP-архивов; требуется Composer и сборкам.",
			Binary: "/usr/bin/unzip", Packages: []string{"unzip"}},
		{Key: "zip", Name: "zip", Description: "Создание ZIP-архивов из командной строки.",
			Binary: "/usr/bin/zip", Packages: []string{"zip"}},
		{Key: "rsync", Name: "rsync", Description: "Быстрая синхронизация файлов и деплой.",
			Binary: "/usr/bin/rsync", Packages: []string{"rsync"}},
		{Key: "make", Name: "make", Description: "Сборка проектов по Makefile.",
			Binary: "/usr/bin/make", Packages: []string{"make"}},
		{Key: "jq", Name: "jq", Description: "Разбор и фильтрация JSON в консоли.",
			Binary: "/usr/bin/jq", Packages: []string{"jq"}},
		{Key: "nano", Name: "nano", Description: "Простой консольный редактор.",
			Binary: "/usr/bin/nano", Packages: []string{"nano"}},
		{Key: "vim", Name: "Vim", Description: "Полноценный консольный редактор.",
			Binary: "/usr/bin/vim", Packages: []string{"vim"}},
		{Key: "htop", Name: "htop", Description: "Интерактивный монитор процессов.",
			Binary: "/usr/bin/htop", Packages: []string{"htop"}},
		{Key: "mc", Name: "Midnight Commander", Description: "Двухпанельный файловый менеджер.",
			Binary: "/usr/bin/mc", Packages: []string{"mc"}},
		{Key: "nodejs", Name: "Node.js и npm", Description: "Среда JavaScript и менеджер пакетов npm.",
			Binary: "/usr/bin/node", Packages: []string{"nodejs", "npm"}},
		{Key: "pip", Name: "Python pip", Description: "Менеджер пакетов Python 3.",
			Binary: "/usr/bin/pip3", Packages: []string{"python3-pip"}},
		{Key: "gcc", Name: "build-essential", Description: "Компиляторы и заголовки для сборки нативных расширений.",
			Binary: "/usr/bin/gcc", Packages: []string{"build-essential"}},
	}
}

// Get returns a definition by key.
func Get(key string) (Definition, bool) {
	for _, d := range All() {
		if d.Key == key {
			return d, true
		}
	}
	return Definition{}, false
}

// Installed reports the current state on this machine.
func (d Definition) Installed() bool {
	if d.Binary == "" {
		return false
	}
	_, err := os.Stat(d.Binary)
	return err == nil
}
