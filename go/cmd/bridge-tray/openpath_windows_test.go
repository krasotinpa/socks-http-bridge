package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A missing file must fail fast with the ShellExecuteW code and no modal
// dialog, so the tray can surface the failure itself (probe-verified).
func TestOpenPathMissingFileFailsWithoutDialog(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no such log.log")
	done := make(chan error, 1)
	go func() { done <- openPath(missing) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("opening a missing file reported success")
		}
		if !strings.Contains(err.Error(), "code 2") {
			t.Fatalf("error = %v, want the ShellExecuteW failure code", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("openPath blocked on a modal dialog")
	}
}
