// Package applog is the bounded portable log: a dep-free mirror of Python's
// RotatingFileHandler (src/socks_http_bridge/__main__.py) — roll over before
// a record would exceed maxBytes, keep at most `backups` numbered backups.
package applog

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// Defaults mirror the Python edition: maxBytes=2_000_000, backupCount=2.
const (
	DefaultMaxBytes int64 = 2_000_000
	DefaultBackups        = 2
)

// Logger appends timestamped records to one file, rotating at the cap.
type Logger struct {
	mu       sync.Mutex
	path     string
	f        *os.File
	size     int64
	maxBytes int64
	backups  int
}

// Open opens (or creates) the log at path and keeps its existing content.
func Open(path string, maxBytes int64, backups int) (*Logger, error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return &Logger{path: path, f: f, size: info.Size(), maxBytes: maxBytes, backups: backups}, nil
}

// Info writes one INFO record; Error writes one ERROR record.
func (l *Logger) Info(format string, args ...any)  { l.write("INFO", format, args...) }
func (l *Logger) Error(format string, args ...any) { l.write("ERROR", format, args...) }

func (l *Logger) write(level, format string, args ...any) {
	now := time.Now()
	record := fmt.Sprintf("%s,%03d %s %s\n",
		now.Format("2006-01-02 15:04:05"), now.Nanosecond()/1e6,
		level, fmt.Sprintf(format, args...))
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size+int64(len(record)) > l.maxBytes {
		l.rotate()
	}
	n, err := l.f.WriteString(record)
	if err == nil {
		l.size += int64(n)
	}
	// A failed write must not crash the tray; the visible-error path in
	// trayapp covers an unusable log location at startup.
}

// rotate mirrors RotatingFileHandler.doRollover: drop the oldest backup,
// shift .1 -> .2, current -> .1, then start a fresh current file.
func (l *Logger) rotate() {
	l.f.Close()
	if l.backups > 0 {
		for i := l.backups - 1; i >= 1; i-- {
			src := fmt.Sprintf("%s.%d", l.path, i)
			dst := fmt.Sprintf("%s.%d", l.path, i+1)
			if _, err := os.Stat(src); err == nil {
				os.Remove(dst)
				os.Rename(src, dst)
			}
		}
		os.Remove(l.path + ".1")
		os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		// Unwritable location: drop records to DevNull rather than crash.
		f, _ = os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	}
	l.f = f
	l.size = 0
}

// Close flushes and closes the current file.
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}