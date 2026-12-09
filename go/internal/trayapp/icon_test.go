package trayapp

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// Drift pin: the embedded glyph must stay byte-identical to the canonical
// Python asset (issue #68), addressed relative to the Go module.
func TestEmbeddedIconMatchesPythonAsset(t *testing.T) {
	canonical, err := os.ReadFile(filepath.Join(
		"..", "..", "..", "src", "socks_http_bridge", "assets", "bridge.ico"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(icon, canonical) {
		t.Fatalf("embedded bridge.ico (%d bytes) differs from src/socks_http_bridge/assets/bridge.ico (%d bytes)",
			len(icon), len(canonical))
	}
}
