package tunneling_test

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
	"github.com/krasotinpa/socks-http-bridge/go/internal/trayapp"
)

func TestSettingsApplyThroughTray(t *testing.T) {
	old, fresh, busy := loopback(t), loopback(t), loopback(t)
	a, b, held := old.Addr().String(), fresh.Addr().String(), busy.Addr().String()
	up, nextUp := loopback(t), loopback(t)
	echoUpstream(t, up)
	echoUpstream(t, nextUp)
	original := config.Config{Listeners: []string{a}, Upstream: up.Addr().String()}
	changed := config.Config{Listeners: []string{b, held}, Upstream: nextUp.Addr().String()}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := original.Save(path); err != nil {
		t.Fatal(err)
	}
	old.Close()
	fresh.Close()
	saved := func(want config.Config) {
		t.Helper()
		got, err := config.Load(path)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("Config: %v, %v; want %v", got, err, want)
		}
	}
	type form struct {
		cfg   config.Config
		apply trayapp.Apply
	}
	forms := make(chan form, 1)
	dismiss := make(chan struct{})
	defer close(dismiss)
	deps := trayapp.Deps{ExePath: func() (string, error) { return filepath.Join(filepath.Dir(path), "bridge.exe"), nil }, Acquire: func() (func(), bool, error) { return func() {}, true, nil }, ShowError: func(_, msg string) { t.Error(msg) },
		EditSettings: func(cfg config.Config, apply trayapp.Apply) { forms <- form{cfg, apply}; <-dismiss },
		RunTray: func(_ trayapp.Status, serve trayapp.Session) error {
			ctx, exit := context.WithCancel(t.Context())
			ticks := make(chan time.Time, 1)
			commands := make(chan trayapp.Command, 1)
			states := make(chan trayapp.Status, 8)
			done := make(chan struct{})
			go func() { defer close(done); serve(ctx, ticks, commands, func(s trayapp.Status) { states <- s }) }()
			defer func() { exit(); await(t, done, "Exit") }()
			state := func(want string) {
				t.Helper()
				select {
				case s := <-states:
					if s.State != want {
						t.Fatalf("%v, want %s", s, want)
					}
				case <-time.After(limit):
					t.Fatalf("no %s", want)
				}
			}
			state("Running")
			c, reader := openTunnel(t, &url.URL{Host: a}, limit)
			sameTunnel := func() {
				t.Helper()
				if _, err := c.Write([]byte("still here")); err != nil {
					t.Fatal(err)
				}
				if err := expectBytes(reader, []byte("still here")); err != nil {
					t.Fatal(err)
				}
			}
			commands <- trayapp.Settings
			var f form
			select {
			case f = <-forms:
			case <-time.After(limit):
				t.Fatal("Settings did not open")
			}
			if !reflect.DeepEqual(f.cfg, original) {
				t.Fatal(f.cfg)
			}
			// Merely editing (or discarding) the draft cannot mutate the serving Config.
			f.cfg.Listeners[0] = "wrong host:1234"
			ticks <- time.Now()
			state("Running")
			saved(original)
			sameTunnel()
			if err := f.apply(f.cfg, false); err == nil || !strings.Contains(err.Error(), "wrong host") {
				t.Fatalf("invalid edit: %v", err)
			}
			saved(original)
			sameTunnel()
			if err := f.apply(original, false); err != nil {
				t.Fatal(err)
			}
			sameTunnel()
			if err := f.apply(changed, false); !errors.Is(err, trayapp.ErrConfirmRestart) {
				t.Fatalf("expected disruption warning, got %v", err)
			}
			saved(original)
			sameTunnel()
			// Windows denies replacement while another reader holds the original file.
			lock, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Close()
			if err := f.apply(changed, true); err == nil || !strings.Contains(err.Error(), "config.json") {
				t.Fatalf("locked Config: %v", err)
			}
			saved(original)
			sameTunnel()
			lock.Close()
			if err := f.apply(changed, true); err != nil {
				t.Fatal(err)
			}
			saved(changed)
			state("Degraded")
			closedClient(t, c)
			checkFree(t, a)
			up.Close()
			c2, r2 := openTunnel(t, &url.URL{Host: b}, limit)
			busy.Close()
			ticks <- time.Now()
			state("Running")
			if _, err := c2.Write([]byte("recovered")); err != nil {
				t.Fatal(err)
			}
			if err := expectBytes(r2, []byte("recovered")); err != nil {
				t.Fatal(err)
			}
			openTunnel(t, &url.URL{Host: held}, limit)
			commands <- trayapp.Stop
			state("Stopped")
			closedClient(t, c2)
			stopped := config.Config{Listeners: []string{a}, Upstream: changed.Upstream}
			if err := f.apply(stopped, false); err != nil {
				t.Fatal(err)
			}
			saved(stopped)
			state("Stopped")
			ticks <- time.Now()
			state("Stopped")
			checkFree(t, a)
			commands <- trayapp.Start
			state("Running")
			openTunnel(t, &url.URL{Host: a}, limit)
			checkFree(t, b)
			checkFree(t, held)
			return nil
		}}
	if code := trayapp.Run(deps); code != 0 {
		t.Fatal(code)
	}
}
