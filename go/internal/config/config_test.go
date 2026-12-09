package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Semantics mirror src/socks_http_bridge/config.py (Python edition).

func TestLoadMissingFileYieldsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Listeners) != 1 || cfg.Listeners[0] != "127.0.0.1:8118" {
		t.Errorf("Listeners = %v, want [127.0.0.1:8118]", cfg.Listeners)
	}
	if cfg.Upstream != "127.0.0.1:9090" {
		t.Errorf("Upstream = %q, want 127.0.0.1:9090", cfg.Upstream)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("Load must not create the file, stat err = %v", err)
	}
}

func TestLoadReadsValidConfigAndIgnoresUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	body := `{"listeners": ["127.0.0.1:9000", "127.0.0.1:9001"],
	          "upstream": "127.0.0.1:1080", "autostart": false, "future": 1}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Listeners) != 2 || cfg.Listeners[0] != "127.0.0.1:9000" || cfg.Listeners[1] != "127.0.0.1:9001" {
		t.Errorf("Listeners = %v", cfg.Listeners)
	}
	if cfg.Upstream != "127.0.0.1:1080" {
		t.Errorf("Upstream = %q", cfg.Upstream)
	}
}

func TestLoadMissingFieldsFallBackToDefaults(t *testing.T) {
	// Python: cls(**known) keeps dataclass defaults for absent keys.
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"upstream": "127.0.0.1:1080"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Listeners) != 1 || cfg.Listeners[0] != "127.0.0.1:8118" {
		t.Errorf("Listeners = %v, want the default", cfg.Listeners)
	}
}

func TestLoadMalformedDataIsError(t *testing.T) {
	for name, body := range map[string]string{
		"broken json": "{broken",
		"not object":  `[1, 2]`,
		"bad type":    `{"listeners": [5]}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatal("Load accepted malformed data")
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error %q does not name the file", err)
			}
		})
	}
}

func TestLoadNonObjectDataIsErrorAndKeepsFile(t *testing.T) {
	// Python Config.load rejects anything but a JSON object ("expected a
	// JSON object"); top-level null must not silently yield defaults.
	for name, body := range map[string]string{
		"null":    "null",
		"ws null": " \r\n\tnull",
		"array":   "[]",
		"scalar":  "42",
		"string":  `"x"`,
		"empty":   "",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatalf("Load accepted non-object data %q", body)
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error %q does not name the file", err)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != body {
				t.Errorf("file rewritten: %q (err=%v)", got, err)
			}
		})
	}
}

func TestLoadInvalidConfigIsError(t *testing.T) {
	for name, body := range map[string]string{
		"empty listeners":               `{"listeners": []}`,
		"port zero":                     `{"listeners": ["127.0.0.1:0"]}`,
		"port too big":                  `{"listeners": ["127.0.0.1:65536"]}`,
		"port not int":                  `{"listeners": ["127.0.0.1:http"]}`,
		"missing host":                  `{"listeners": [":8118"]}`,
		"empty bracketed Listener host": `{"listeners": ["[]:8118"]}`,
		"empty bracketed Upstream host": `{"upstream": "[]:9090"}`,
		"missing port":                  `{"listeners": ["127.0.0.1"]}`,
		"duplicate parsed":              `{"listeners": ["127.0.0.1:8118", "127.0.0.1:08118"]}`,
		"bad upstream":                  `{"upstream": "127.0.0.1:99999"}`,
		"upstream no port":              `{"upstream": "127.0.0.1"}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Fatalf("Load accepted invalid config: %s", body)
			}
		})
	}
}

func TestParseAddressSplitsOnLastColon(t *testing.T) {
	host, port, err := ParseAddress("[::1]:8118", "listeners")
	if err != nil || host != "[::1]" || port != 8118 {
		t.Errorf("ParseAddress = %q, %d, %v; want [::1], 8118, nil", host, port, err)
	}
	if _, _, err := ParseAddress("127.0.0.1:-1", "listeners"); err == nil {
		t.Error("negative port accepted")
	}
}

func TestParseAddressStripsPortWhitespace(t *testing.T) {
	// Python int(port_text) strips surrounding whitespace.
	host, port, err := ParseAddress("127.0.0.1: 8118", "listeners")
	if err != nil || host != "127.0.0.1" || port != 8118 {
		t.Errorf("ParseAddress = %q, %d, %v; want 127.0.0.1, 8118, nil", host, port, err)
	}
	host, port, err = ParseAddress("127.0.0.1:8118 ", "listeners")
	if err != nil || host != "127.0.0.1" || port != 8118 {
		t.Errorf("trailing space: %q, %d, %v; want 127.0.0.1, 8118, nil", host, port, err)
	}
}

func TestSaveWritesJSONThatLoadsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	cfg := Config{Listeners: []string{"127.0.0.1:9000"}, Upstream: "127.0.0.1:1080"}
	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load after Save: %v", err)
	}
	if got.Listeners[0] != cfg.Listeners[0] || got.Upstream != cfg.Upstream {
		t.Errorf("round trip = %+v, want %+v", got, cfg)
	}
}

func TestSaveRejectsInvalidConfigWithoutWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := Config{Listeners: nil, Upstream: "127.0.0.1:9090"}
	if err := cfg.Save(path); err == nil {
		t.Fatal("Save accepted an empty Listener list")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("invalid Save created the file, stat err = %v", err)
	}
}
