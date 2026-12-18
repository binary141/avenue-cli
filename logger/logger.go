// Package logger writes structured JSON logs to stdout.
//
// Log lines take a message and optional key-value pairs:
//
//	logger.Info("applied migration", "file", name)
//
// Formatted variants (Debugf, Infof, Warnf, Errorf) take a printf-style format string:
//
//	logger.Errorf("db connect: %v", err)
//
// The level comes from LOG_LEVEL (debug, info, warn, error). The default is debug.
package logger

import (
	"fmt"
	"log/slog"
	"os"
)

var log *slog.Logger

func init() {
	level := slog.LevelDebug
	switch os.Getenv("LOG_LEVEL") {
	case "info":
		level = slog.LevelInfo
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}

	log = slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: level,
	}))
}

// Structured logging: a message plus key-value pairs.

func Debug(msg string, args ...any) { log.Debug(msg, args...) }
func Info(msg string, args ...any)  { log.Info(msg, args...) }
func Warn(msg string, args ...any)  { log.Warn(msg, args...) }
func Error(msg string, args ...any) { log.Error(msg, args...) }

// Formatted logging: a printf-style format string. The result is logged as the message.

func Debugf(msg string, args ...any) { log.Debug(fmt.Sprintf(msg, args...)) }
func Infof(msg string, args ...any)  { log.Info(fmt.Sprintf(msg, args...)) }
func Warnf(msg string, args ...any)  { log.Warn(fmt.Sprintf(msg, args...)) }
func Errorf(msg string, args ...any) { log.Error(fmt.Sprintf(msg, args...)) }
