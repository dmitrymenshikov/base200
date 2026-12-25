// Package logging configures structured logging for Base200 processes.
package logging

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// Setup creates a JSON slog logger writing to dir/base200-<name>.log and stderr.
func Setup(dir, name, level string) (*slog.Logger, error) {
	var lvl slog.Level
	switch strings.ToLower(level) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "base200-"+name+".log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		return nil, err
	}
	handler := slog.NewJSONHandler(f, &slog.HandlerOptions{Level: lvl})
	logger := slog.New(handler)
	logger.Info("logging initialized", "path", path, "level", lvl.String())
	return logger, nil
}

// Fatalf prints to stderr and exits; used by short-lived CLI commands.
func Fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "base200: "+format+"\n", args...)
	os.Exit(1)
}
