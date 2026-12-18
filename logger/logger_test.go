package logger

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
)

// These tests swap the package-level logger, so they must not run in parallel.
func TestFormattedFunctionsEmitAtLevel(t *testing.T) {
	orig := log
	t.Cleanup(func() { log = orig })

	tests := []struct {
		name      string
		call      func()
		wantLevel string
		wantMsg   string
	}{
		{name: "debug", call: func() { Debugf("v=%d", 1) }, wantLevel: "DEBUG", wantMsg: "v=1"},
		{name: "info", call: func() { Infof("hello %s", "world") }, wantLevel: "INFO", wantMsg: "hello world"},
		{name: "warn", call: func() { Warnf("w %v", true) }, wantLevel: "WARN", wantMsg: "w true"},
		{name: "error", call: func() { Errorf("e: %s", "boom") }, wantLevel: "ERROR", wantMsg: "e: boom"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			log = slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			tt.call()

			var rec map[string]any
			if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
				t.Fatalf("decode %q: %v", buf.String(), err)
			}
			if rec["level"] != tt.wantLevel || rec["msg"] != tt.wantMsg {
				t.Errorf("record = %v, want level %q msg %q", rec, tt.wantLevel, tt.wantMsg)
			}
		})
	}
}

func TestStructuredFunctionsKeepKeyValues(t *testing.T) {
	orig := log
	t.Cleanup(func() { log = orig })

	var buf bytes.Buffer
	log = slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	Info("applied migration", "file", "001.sql")

	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("decode %q: %v", buf.String(), err)
	}
	if rec["msg"] != "applied migration" || rec["file"] != "001.sql" {
		t.Errorf("record = %v, want msg and file key", rec)
	}
}

func TestLevelFilteringAboveThreshold(t *testing.T) {
	orig := log
	t.Cleanup(func() { log = orig })

	var buf bytes.Buffer
	log = slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	Debugf("hidden")
	Info("hidden")
	if buf.Len() != 0 {
		t.Fatalf("expected no output below warn, got %q", buf.String())
	}
	Warnf("shown")
	if buf.Len() == 0 {
		t.Error("expected warn to be emitted")
	}
}
