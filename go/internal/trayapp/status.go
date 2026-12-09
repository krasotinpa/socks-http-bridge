package trayapp

import (
	"context"
	_ "embed"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
)

// icon is the canonical Bridge glyph, byte-identical to the Python asset
// (pinned by TestEmbeddedIconMatchesPythonAsset).
//
//go:embed assets/bridge.ico
var icon []byte

//go:embed assets/stopped.ico
var stoppedIcon []byte

//go:embed assets/degraded.ico
var degradedIcon []byte

//go:embed assets/error.ico
var errorIcon []byte

// Status is one tray update: a short hover label and a menu row per endpoint.
type Status struct {
	State       string
	Icon        []byte
	Diagnostics []string
}

// probe checks the Upstream with a short-lived TCP connection. Listener
// status comes from the owner's bind results: another process taking the
// port must not make a failed Listener look healthy.
func probe(ctx context.Context, cfg config.Config, serving func(string) bool) Status {
	s := Status{}
	bound := 0
	for _, addr := range cfg.Listeners {
		detail := "serving"
		if serving(addr) {
			bound++
		} else {
			detail = "failed to bind"
		}
		s.Diagnostics = append(s.Diagnostics, "Listener "+addr+" — "+detail)
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", tcpAddress(cfg.Upstream))
	reach := "unreachable"
	if err == nil {
		conn.Close()
		reach = "reachable"
	}
	switch {
	case err != nil || bound == 0:
		s.State, s.Icon = "Error", errorIcon
	case bound < len(cfg.Listeners):
		s.State, s.Icon = "Degraded", degradedIcon
	default:
		s.State, s.Icon = "Running", icon
	}
	s.Diagnostics = append(s.Diagnostics, "Upstream "+cfg.Upstream+" — "+reach)
	return s
}

// Config accepts numeric port spellings (including spaces or a leading +)
// that net.Dial would otherwise mistake for a service name.
func tcpAddress(value string) string {
	host, port, _ := config.ParseAddress(value, "") // Run validated Config before opening the tray.
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	return host + ":" + strconv.Itoa(port)
}

// Label is presentation only: no Bridge State has been measured at startup.
func (s Status) Label() string {
	if s.State == "" {
		return "Starting"
	}
	return s.State
}

func stopped(cfg config.Config) Status {
	return Status{State: "Stopped", Icon: stoppedIcon, Diagnostics: unprobed(cfg, "stopped")}
}

func unprobed(cfg config.Config, listenerDetail string) []string {
	var rows []string
	for _, addr := range cfg.Listeners {
		rows = append(rows, "Listener "+addr+" — "+listenerDetail)
	}
	return append(rows, "Upstream "+cfg.Upstream+" — not probed")
}
