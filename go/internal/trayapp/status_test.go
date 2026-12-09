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
