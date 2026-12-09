package applog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Semantics mirror Python RotatingFileHandler(maxBytes, backupCount=2)
// in src/socks_http_bridge/__main__.py: roll over before a record would
// exceed the cap, keep at most two backups, oldest dropped.

func writeRecords(t *testing.T, l *Logger, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		l.Info("msg %02d", i)
	}
}

func TestRotationCapsFilesAndKeepsTwoBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge.log")
	l, err := Open(path, 200, 2)
	if err != nil {
		t.Fatal(err)
	}
	writeRecords(t, l, 30)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bridge.log", "bridge.log.1", "bridge.log.2"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
		if info.Size() > 200 {
			t.Errorf("%s size %d exceeds the 200-byte cap", name, info.Size())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "bridge.log.3")); !os.IsNotExist(err) {
		t.Errorf("third backup exists, want at most two (err=%v)", err)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(current), "msg 29") {
		t.Error("newest record not in the current log")
	}
	if strings.Contains(string(current), "msg 00") {
		t.Error("oldest record survived rotation")
	}
}

func TestNoRotationBelowCap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge.log")
	l, err := Open(path, 2_000_000, 2)
	if err != nil {
		t.Fatal(err)
	}
	writeRecords(t, l, 3)
	l.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "bridge.log" {
		t.Errorf("dir = %v, want only bridge.log", entries)
	}
}

func TestOversizedRecordIsStillWritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge.log")
	l, err := Open(path, 50, 2)
	if err != nil {
		t.Fatal(err)
	}
	l.Info("first")
	long := strings.Repeat("x", 300)
	l.Info("%s", long)
	l.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), long) {
		t.Error("oversized record was dropped, want it written after rollover")
	}
}

func TestOpenAppendsToExistingLog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge.log")
	if err := os.WriteFile(path, []byte("earlier line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := Open(path, 2_000_000, 2)
	if err != nil {
		t.Fatal(err)
	}
	l.Info("later line")
	l.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "earlier line\n") || !strings.Contains(string(data), "later line") {
		t.Errorf("log = %q, want earlier content preserved", data)
	}
}

func TestRecordsCarryTimestampAndLevel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge.log")
	l, err := Open(path, 2_000_000, 2)
	if err != nil {
		t.Fatal(err)
	}
	l.Error("boom %d", 42)
	l.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(data))
	// Python format: "%(asctime)s %(levelname)s %(message)s".
	if !strings.Contains(line, " ERROR boom 42") {
		t.Errorf("record = %q, want level and message", line)
	}
	if len(line) < len("2006-01-02 15:04:05,000 ERROR boom 42") || line[4] != '-' || line[7] != '-' {
		t.Errorf("record = %q, want an asctime-style timestamp", line)
	}
}