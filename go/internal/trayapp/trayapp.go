// Package trayapp orchestrates the portable tray startup: guard first,
// then Config and log next to the executable, then the tray loop. Every
// failure is a visible error (MessageBox in the real wiring) even when the
// log could not open. Forwarding arrives in a later slice (#74); the
// observable first-run Bridge State is Stopped.
package trayapp

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/krasotinpa/socks-http-bridge/go/internal/applog"
	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
)

// icon is the canonical Bridge glyph, byte-identical to the Python asset
// (pinned by TestEmbeddedIconMatchesPythonAsset).
//
//go:embed assets/bridge.ico
var icon []byte

const title = "Socks HTTP Bridge"

// Deps are the process seams: the real main wires os.Executable, the
// CreateMutexW guard, MessageBoxW and the systray loop; tests use fakes.
type Deps struct {
	ExePath   func() (string, error)
	Acquire   func() (release func(), ok bool, err error)
	ShowError func(title, text string)
	RunTray   func(icon []byte, state string) error
}

// Run starts the portable tray and returns the process exit code.
func Run(d Deps) int {
	// The session guard comes before any state mutation or bind (spec #71):
	// a second instance explains visibly and touches nothing. An outright
	// guard failure gets its own message, not the contention explanation.
	release, ok, err := d.Acquire()
	if err != nil {
		d.ShowError(title, fmt.Sprintf("Cannot acquire the tray guard: %v", err))
		return 1
	}
	if !ok {
		d.ShowError(title, "Another Bridge instance is already running in this Windows session. "+
			"This second launch exits without touching it; use the existing tray icon.")
		return 1
	}
	defer release()

	exe, err := d.ExePath()
	if err != nil {
		d.ShowError(title, fmt.Sprintf("Cannot locate the executable: %v", err))
		return 1
	}
	// Portable state follows the executable, never the launching cwd.
	dir := filepath.Dir(exe)
	cfgPath := filepath.Join(dir, "config.json")
	var cfg config.Config
	if _, err := os.Stat(cfgPath); errors.Is(err, fs.ErrNotExist) {
		cfg = config.Default()
		if err := cfg.Save(cfgPath); err != nil {
			d.ShowError(title, fmt.Sprintf("Cannot create Config %s: %v", cfgPath, err))
			return 1
		}
	} else {
		// Existing data is never replaced with defaults, valid or not.
		cfg, err = config.Load(cfgPath)
		if err != nil {
			d.ShowError(title, err.Error())
			return 1
		}
	}

	logPath := filepath.Join(dir, "bridge.log")
	logger, err := applog.Open(logPath, applog.DefaultMaxBytes, applog.DefaultBackups)
	if err != nil {
		d.ShowError(title, fmt.Sprintf("Cannot open log %s: %v", logPath, err))
		return 1
	}
	defer logger.Close()
	logger.Info("Portable tray starting; listeners=%v upstream=%s", cfg.Listeners, cfg.Upstream)

	if err := d.RunTray(icon, "Stopped"); err != nil {
		logger.Error("Tray failed: %v", err)
		d.ShowError(title, fmt.Sprintf("Tray failed: %v", err))
		return 1
	}
	logger.Info("Exit requested; releasing the tray guard")
	return 0
}
