package trayapp

import (
	"context"
	"fmt"
	"sync/atomic"
)

// version is the packaged release version, injected by the portable builder
// from pyproject.toml (-ldflags -X). A plain go build keeps "dev" and About
// must not claim to be a release.
var version = "dev"

const projectURL = "https://github.com/krasotinpa/socks-http-bridge"

const aboutTitle = title + " — About"

// aboutText is the About popup body: product name, the running build's
// version, license and project URL.
func aboutText(v string) string {
	line := "Version " + v
	if v == "" || v == "dev" {
		line = "Development build (not a release)"
	}
	return fmt.Sprintf("%s\n%s\nLicense: MIT\n%s", title, line, projectURL)
}

// aboutPopup is the About popup seam: a Deps without one still shows the
// text through ShowError instead of dropping it (and never calls a nil func).
func aboutPopup(d Deps) func(string) {
	if d.ShowAbout != nil {
		return d.ShowAbout
	}
	return func(text string) { d.ShowError(aboutTitle, text) }
}

// action runs one tray action off the session loop: at most one in flight
// (repeat clicks while it runs are ignored) and nothing after Exit.
type action struct {
	ctx  context.Context
	busy atomic.Bool
}

func (a *action) run(fn func()) {
	if !a.busy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer a.busy.Store(false)
		if a.ctx.Err() != nil {
			return
		}
		fn()
	}()
}
