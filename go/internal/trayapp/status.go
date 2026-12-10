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

// icon is the canonical Bridge glyph, byte-identical to the committed
// assets/bridge.ico (pinned by TestEmbeddedIconMatchesCommittedAsset).
//
//go:embed assets/bridge.ico
var icon []byte

//go:embed assets/stopped.ico
var stoppedIcon []byte

//go:embed assets/degraded.ico
var degradedIcon []byte

//go:embed assets/error.ico
var errorIcon []byte

// Endpoint is one endpoint's single observation, rendered both as a menu
// diagnostic row and as a hover tooltip line.
type Endpoint struct {
	Address string
	Detail  string
}

// Status is one tray update: the aggregate state, a menu row per endpoint
// and the typed endpoint snapshot the hover tooltip renders.
type Status struct {
	State       string
	Icon        []byte
	Diagnostics []string
	Listeners   []Endpoint
	Upstream    Endpoint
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
		s.Listeners = append(s.Listeners, Endpoint{addr, detail})
	}
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", tcpAddress(cfg.Upstream))
	reach := "unreachable"
	if err == nil {
		conn.Close()
		reach = "reachable"
	}
	s.Upstream = Endpoint{cfg.Upstream, reach}
	switch {
	case err != nil || bound == 0:
		s.State, s.Icon = "Error", errorIcon
	case bound < len(cfg.Listeners):
		s.State, s.Icon = "Degraded", degradedIcon
	default:
		s.State, s.Icon = "Running", icon
	}
	s.Diagnostics = diagnostics(s.Listeners, s.Upstream)
	return s
}

// diagnostics renders the menu rows from the same observation the tooltip
// uses; the row text is pinned by the status tests.
func diagnostics(listeners []Endpoint, up Endpoint) []string {
	rows := make([]string, 0, len(listeners)+1)
	for _, l := range listeners {
		rows = append(rows, "Listener "+l.Address+" — "+l.Detail)
	}
	return append(rows, "Upstream "+up.Address+" — "+up.Detail)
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
	s := idle(cfg, "stopped")
	s.State, s.Icon = "Stopped", stoppedIcon
	return s
}

// idle is the snapshot before any measurement: Listeners carry the given
// pending/stopped detail, the Upstream has not been probed.
func idle(cfg config.Config, listenerDetail string) Status {
	s := Status{Upstream: Endpoint{cfg.Upstream, "not probed"}}
	for _, addr := range cfg.Listeners {
		s.Listeners = append(s.Listeners, Endpoint{addr, listenerDetail})
	}
	s.Diagnostics = diagnostics(s.Listeners, s.Upstream)
	return s
}
