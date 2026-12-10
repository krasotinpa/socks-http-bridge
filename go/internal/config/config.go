// Package config is the portable Config: load, save, validate.
// Semantics mirror the retired Python edition's config: host:port addresses,
// ports 1..65535, a non-empty Listener list deduplicated on the parsed
// address, unknown JSON fields ignored, absent fields keep defaults.
// Port parsing strips surrounding whitespace like Python int(); "+8118"
// is accepted by strconv.Atoi as by int(). Exotic int() forms (underscore
// digits like "8_118", unicode digits) are deliberately NOT mirrored.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Config holds the settings this edition persists next to the executable.
type Config struct {
	Listeners []string `json:"listeners"`
	Upstream  string   `json:"upstream"`
}

// Default is the first-launch Config: loopback-only Listener and Upstream.
func Default() Config {
	return Config{Listeners: []string{"127.0.0.1:8118"}, Upstream: "127.0.0.1:9090"}
}

// ParseAddress splits a host:port address on the last colon, rejecting
// ports outside 1..65535. name labels the field in error messages.
func ParseAddress(value, name string) (string, int, error) {
	i := strings.LastIndex(value, ":")
	if i <= 0 || value[:i] == "[]" {
		return "", 0, fmt.Errorf("%s: %q is not host:port", name, value)
	}
	host, portText := value[:i], value[i+1:]
	port, err := strconv.Atoi(strings.TrimSpace(portText))
	if err != nil {
		return "", 0, fmt.Errorf("%s: port in %q is not an integer", name, value)
	}
	if port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("%s: port in %q is outside 1..65535", name, value)
	}
	return host, port, nil
}

// ConnectAddress is the self-connect destination for a bound Listener
// address: Windows rejects connect() to a wildcard bind (WinError 10049), so
// map wildcards to loopback. Bind addresses are never rewritten (#25).
func ConnectAddress(value string) string {
	host, port, _ := ParseAddress(value, "") // Run validated Config before this
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	switch host {
	case "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

var hostLabel = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// endpointKey checks syntax (never DNS or bind availability) and normalizes duplicates.
func endpointKey(value, field string) (string, error) {
	host, port, err := ParseAddress(value, field)
	if err != nil {
		return "", err
	}
	raw := host
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		raw = host[1 : len(host)-1]
	}
	if ip, err := netip.ParseAddr(raw); err == nil && (raw == host || ip.Is6()) {
		host = ip.String()
	} else {
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		invalid := fmt.Errorf("%s: %q needs a valid hostname or IP address", field, value)
		if len(host) > 253 || (strings.Contains(host, ".") && strings.Trim(host, "0123456789.") == "") {
			return "", invalid
		}
		for _, label := range strings.Split(host, ".") {
			if !hostLabel.MatchString(label) {
				return "", invalid
			}
		}
	}
	return host + ":" + strconv.Itoa(port), nil
}

// Validate reports the first invalid setting with a user-readable message.
func (c Config) Validate() error {
	if len(c.Listeners) == 0 {
		return errors.New("listeners must be a non-empty list of host:port addresses")
	}
	// Dedup on the parsed address so 8118 and 08118 are one Listener.
	seen := make(map[string]bool)
	for _, listener := range c.Listeners {
		key, err := endpointKey(listener, "listeners")
		if err != nil {
			return err
		}
		if seen[key] {
			return fmt.Errorf("duplicate Listener %q in listeners", listener)
		}
		seen[key] = true
	}
	_, err := endpointKey(c.Upstream, "upstream")
	return err
}

// Load reads Config from path. A missing file yields the defaults without
// creating anything; unreadable or invalid data is an error naming the file.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("cannot read Config %s: %w", path, err)
	}
	// json.Unmarshal of top-level null into a struct is a no-op; require
	// an object up front, as Python's "expected a JSON object" does.
	if trimmed := bytes.TrimLeft(data, " 	\r\n"); len(trimmed) == 0 || trimmed[0] != '{' {
		return Config{}, fmt.Errorf("Config %s: expected a JSON object", path)
	}
	cfg := Default() // absent keys keep defaults, as Python's cls(**known)
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("cannot read Config %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("Config %s: %w", path, err)
	}
	return cfg, nil
}

// Save validates and writes Config as JSON, creating parent directories.
func (c Config) Save(path string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// Never truncate the active Config: replace it only with a complete, closed sibling.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
