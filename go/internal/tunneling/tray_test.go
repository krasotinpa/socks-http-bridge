package tunneling_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
	"github.com/krasotinpa/socks-http-bridge/go/internal/trayapp"
)

// The real tray session owns real Listeners; only the Windows menu and clock
// are controlled. Probes connect then close, CONNECT sends a SOCKS greeting.
func echoUpstream(t *testing.T, up *net.TCPListener) {
	t.Helper()
	var peers sync.WaitGroup
	t.Cleanup(func() { up.Close(); peers.Wait() })
	peers.Go(func() {
		for {
			c, err := up.AcceptTCP()
			if err != nil {
				return
			}
			peers.Go(func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(limit))
				if err := expectBytes(c, []byte{5, 1, 0}); err == io.EOF {
					return
				} else if err != nil {
					t.Error(err)
					return
				}
				if err := readDestination(c, "via-upstream.invalid", 443); err != nil {
					t.Error(err)
					return
				}
				if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
					t.Error(err)
					return
				}
				io.Copy(c, c)
			})
		}
	})
}

func TestTrayRecoversWithoutReplacingEstablishedTunnel(t *testing.T) {
	healthy, held, up := loopback(t), loopback(t), loopback(t)
	a, b, u := healthy.Addr().String(), held.Addr().String(), up.Addr().String()
	echoUpstream(t, up)
	dir := t.TempDir()
	cfg := config.Config{Listeners: []string{strings.Replace(a, ":", ":+", 1), b}, Upstream: strings.Replace(u, ":", ":+", 1)}
	if err := cfg.Save(filepath.Join(dir, "config.json")); err != nil {
		t.Fatal(err)
	}
	var afterExit *net.TCPConn
	exercise := func(_ trayapp.Status, serve trayapp.Session) error {
		ctx, exit := context.WithCancel(t.Context())
		ticks := make(chan time.Time, 1)
		commands := make(chan trayapp.Command, 1)
		states := make(chan trayapp.Status)
		rendered := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			serve(ctx, ticks, commands, func(s trayapp.Status) {
				select {
				case states <- s:
				case <-ctx.Done():
					return
				}
				select {
				case <-rendered:
				case <-ctx.Done():
				}
			})
		}()
		defer func() { exit(); await(t, done, "tray Exit") }()
		pending := func(want string) {
			t.Helper()
			select {
			case s := <-states:
				if s.State != want {
					t.Fatalf("got %s, %v; want %s", s.State, s.Diagnostics, want)
				}
			case <-time.After(limit):
				t.Fatalf("no %s update", want)
			}
		}
		state := func(want string) { t.Helper(); pending(want); rendered <- struct{}{} }
		tick := func() { ticks <- time.Now() }
		via := func(addr string) (*net.TCPConn, *bufio.Reader) { return openTunnel(t, &url.URL{Host: addr}, limit) }
		exchange := func(c net.Conn, r io.Reader, text string) {
			t.Helper()
			if _, err := fmt.Fprint(c, text); err != nil {
				t.Fatal(err)
			}
			if err := expectBytes(r, []byte(text)); err != nil {
				t.Fatal(err)
			}
		}
		state("Error") // both configured ports are held by other Listeners
		healthy.Close()
		tick()
		state("Degraded")
		c, r := via(a)
		exchange(c, r, "before")
		held.Close()
		tick()
		state("Running")
		exchange(c, r, "after")
		c2, r2 := via(b)
		exchange(c2, r2, "recovered Listener")
		up.Close()
		tick()
		state("Error")
		trap := loopback(t)
		addr := trap.Addr().String()
		if got := statusFor(t, &url.URL{Host: b}, "GET http://"+addr+"/ HTTP/1.1"); got != 502 {
			t.Fatalf("Upstream down: got %d, want 502", got)
		}
		assertNoConnection(t, trap)
		up2, err := net.Listen("tcp4", u)
		if err != nil {
			t.Fatal(err)
		}
		defer up2.Close()
		echoUpstream(t, up2.(*net.TCPListener))
		tick()
		state("Running")
		exchange(c, r, "same Tunnel after Probe recovery")
		commands <- trayapp.Stop
		pending("Stopped")
		commands <- trayapp.Stop // Stop again while the old Stop action is still visible.
		rendered <- struct{}{}
		commands <- trayapp.Stop // FIFO barrier: the previous click has been received.
		closedClient(t, c)
		closedClient(t, c2)
		// Hold a port across a stopped tick. Start must be explicit, not a retry.
		hold, err := net.Listen("tcp4", a)
		if err != nil {
			t.Fatal(err)
		}
		defer hold.Close()
		tick()
		state("Stopped")
		checkFree(t, b)
		hold.Close()
		commands <- trayapp.Start
		pending("Running")
		afterExit, r = via(a)
		exchange(afterExit, r, "restart")
		commands <- trayapp.Start // Start again before the new Running frame is displayed.
		rendered <- struct{}{}
		commands <- trayapp.Start // the earlier duplicate has been received
		tick()
		state("Running")
		exchange(afterExit, r, "same Tunnel after duplicate Start")
		return nil
	}
	code := trayapp.Run(trayapp.Deps{
		ExePath:   func() (string, error) { return filepath.Join(dir, "bridge-tray.exe"), nil },
		Acquire:   func() (func(), bool, error) { return func() {}, true, nil },
		ShowError: func(_, msg string) { t.Error(msg) }, RunTray: exercise,
	})
	if code != 0 {
		t.Fatal(code)
	}
	closedClient(t, afterExit)
	checkFree(t, a)
	checkFree(t, b)
}

func checkFree(t *testing.T, addr string) {
	t.Helper()
	l, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}
func closedClient(t *testing.T, c net.Conn) {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	n, err := c.Read(b[:])
	if n != 0 || err == nil {
		t.Fatal("client still open")
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("client was not released")
	}
}
