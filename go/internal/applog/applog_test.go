package applog

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"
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

func TestRotationAtExactCapBoundary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge.log")
	// One "x" record is exactly 31 bytes: 23-byte timestamp + " INFO x\n".
	l, err := Open(path, 31, 2)
	if err != nil {
		t.Fatal(err)
	}
	l.Info("x")
	l.Close()
	// Python shouldRollover uses >=: even an empty current file rolls over
	// when the first record reaches the cap — no size>0 guard.
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Errorf("no rollover at the exact cap boundary: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "INFO x") {
		t.Errorf("record lost at the cap boundary: %q", data)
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

// holdWithoutShareDelete opens path the way AV or the indexer can: a
// handle without FILE_SHARE_DELETE, so renaming the file fails.
func holdWithoutShareDelete(t *testing.T, path string) func() {
	t.Helper()
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	createFileW := kernel32.NewProc("CreateFileW")
	closeHandle := kernel32.NewProc("CloseHandle")
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	const (
		genericRead    = 0x80000000
		shareReadWrite = 0x1 | 0x2 // deliberately no FILE_SHARE_DELETE
		openExisting   = 3
	)
	h, _, callErr := createFileW.Call(uintptr(unsafe.Pointer(p)),
		genericRead, shareReadWrite, 0, openExisting, 0x80, 0)
	if h == 0 || h == ^uintptr(0) {
		t.Fatalf("CreateFileW failed: %v", callErr)
	}
	return func() { closeHandle.Call(h) }
}

func TestRotationKeepsContentWhenRenameFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge.log")
	l, err := Open(path, 200, 2)
	if err != nil {
		t.Fatal(err)
	}
	l.Info("precious")
	defer holdWithoutShareDelete(t, path)()
	writeRecords(t, l, 30) // every rollover attempt fails to rename
	l.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Python doRollover reopens in append mode when the rename fails:
	// the content survives, no O_TRUNC wipe without a backup.
	if !strings.Contains(string(data), "precious") {
		t.Error("failed rename wiped the log; existing content must survive")
	}
	if !strings.Contains(string(data), "msg 29") {
		t.Error("newest record missing after the failed rename")
	}
	if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
		t.Errorf("backup exists despite the failed rename (err=%v)", err)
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
