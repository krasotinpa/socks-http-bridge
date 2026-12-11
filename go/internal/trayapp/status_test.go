package trayapp

import (
	"context"
	"image/color"
	"net"
	"reflect"
	"testing"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
)

func loopback(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func TestProbeTracksUpstreamLossAndRecovery(t *testing.T) {
	l, up := loopback(t), loopback(t)
	a, u := l.Addr().String(), up.Addr().String()
	cfg := config.Config{Listeners: []string{a}, Upstream: u}
	check := func(state, reach string, c color.NRGBA) {
		t.Helper()
		s := probe(context.Background(), cfg, func(addr string) bool { return addr == a })
		want := []string{"Listener " + a + " — serving", "Upstream " + u + " — " + reach}
		if s.State != state || !reflect.DeepEqual(s.Diagnostics, want) {
			t.Fatalf("got %s, %q; want %s, %q", s.State, s.Diagnostics, state, want)
		}
		checkGlyph(t, s.Icon, c)
	}
	check("Running", "reachable", color.NRGBA{0, 160, 0, 255})
	up.Close()
	check("Error", "unreachable", color.NRGBA{200, 0, 0, 255})
	recovered, err := net.Listen("tcp4", u)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	check("Running", "reachable", color.NRGBA{0, 160, 0, 255})
}

func TestNoBoundListenerIsErrorEvenWhenUpstreamAnswers(t *testing.T) {
	l, up := loopback(t), loopback(t)
	cfg := config.Config{Listeners: []string{l.Addr().String()}, Upstream: up.Addr().String()}
	s := probe(context.Background(), cfg, func(string) bool { return false })
	if s.State != "Error" {
		t.Fatalf("got %s, want Error", s.State)
	}
	checkGlyph(t, s.Icon, color.NRGBA{200, 0, 0, 255})
}

func TestSnapshotsCarryTypedEndpointsForLogAndTooltip(t *testing.T) {
	u := freeAddress(t) // nothing answers there: the probe must report unreachable
	cfg := config.Config{Listeners: []string{"127.0.0.1:8118", "127.0.0.1:8119"}, Upstream: u}
	s := probe(context.Background(), cfg, func(addr string) bool { return addr == "127.0.0.1:8118" })
	wantListeners := []Endpoint{{"127.0.0.1:8118", "serving"}, {"127.0.0.1:8119", "failed to bind"}}
	if !reflect.DeepEqual(s.Listeners, wantListeners) {
		t.Fatalf("probe Listeners = %v, want %v", s.Listeners, wantListeners)
	}
	if want := (Endpoint{u, "unreachable"}); s.Upstream != want {
		t.Fatalf("probe Upstream = %v, want %v", s.Upstream, want)
	}
	st := stopped(cfg)
	wantListeners = []Endpoint{{"127.0.0.1:8118", "stopped"}, {"127.0.0.1:8119", "stopped"}}
	if !reflect.DeepEqual(st.Listeners, wantListeners) {
		t.Fatalf("stopped Listeners = %v, want %v", st.Listeners, wantListeners)
	}
	if want := (Endpoint{u, "not probed"}); st.Upstream != want {
		t.Fatalf("stopped Upstream = %v, want %v", st.Upstream, want)
	}
	p := idle(cfg, "pending")
	wantListeners = []Endpoint{{"127.0.0.1:8118", "pending"}, {"127.0.0.1:8119", "pending"}}
	if !reflect.DeepEqual(p.Listeners, wantListeners) || p.State != "" {
		t.Fatalf("idle Listeners = %v state %q, want %v and no measured state", p.Listeners, p.State, wantListeners)
	}
	// One observation, two renderings: the log diagnostics keep their exact text.
	wantRows := []string{
		"Listener 127.0.0.1:8118 — serving",
		"Listener 127.0.0.1:8119 — failed to bind",
		"Upstream " + u + " — unreachable",
	}
	if !reflect.DeepEqual(s.Diagnostics, wantRows) {
		t.Fatalf("diagnostics = %q, want %q", s.Diagnostics, wantRows)
	}
}

func TestProbeReportsServingAndOccupiedListenersSeparately(t *testing.T) {
	healthy, occupied, upstream := loopback(t), loopback(t), loopback(t)
	a, b, u := healthy.Addr().String(), occupied.Addr().String(), upstream.Addr().String()
	cfg := config.Config{Listeners: []string{a, b}, Upstream: u}
	s := probe(context.Background(), cfg, func(addr string) bool { return addr == a })
	want := []string{"Listener " + a + " — serving", "Listener " + b + " — failed to bind", "Upstream " + u + " — reachable"}
	if s.State != "Degraded" || !reflect.DeepEqual(s.Diagnostics, want) {
		t.Fatalf("state=%s diagnostics=%q; want Degraded, %q", s.State, s.Diagnostics, want)
	}
	checkGlyph(t, s.Icon, color.NRGBA{230, 160, 0, 255})
}
