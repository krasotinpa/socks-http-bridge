package trayapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
)

// waitState reads rendered frames until the wanted Bridge State appears.
func waitState(t *testing.T, states chan Status, want string) Status {
	t.Helper()
	deadline := time.After(limit)
	for {
		select {
		case s := <-states:
			if s.State == want {
				return s
			}
		case <-deadline:
			t.Fatalf("no %s update", want)
			return Status{}
		}
	}
}

// driveTray runs the real session inside the fake RunTray seam: commands and
// frames flow through channels; closing release ends the tray like Exit.
func driveTray(d *Deps, initial *Status, commands chan Command, ticks chan time.Time, states chan Status, release chan struct{}) {
	d.RunTray = func(init Status, s Session) error {
		*initial = init
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			s(ctx, ticks, commands, func(st Status) {
				select {
				case states <- st:
				case <-ctx.Done():
				}
			})
		}()
		<-release
		cancel()
		<-done
		return nil
	}
}

// spacedExe points the fake executable at a folder whose path has spaces.
func spacedExe(t *testing.T, f *fake, d *Deps) string {
	t.Helper()
	dir := filepath.Join(f.dir, "Bridge Folder With Spaces")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	d.ExePath = func() (string, error) { return filepath.Join(dir, "bridge-tray.exe"), nil }
	return dir
}

func TestOpenLogOpensTheExactLogNextToTheExeEvenWithSpaces(t *testing.T) {
	f := newFake(t)
	d := f.deps()
	dir := spacedExe(t, f, &d)
	cfg := config.Config{Listeners: []string{freeAddress(t)}, Upstream: loopback(t).Addr().String()}
	cfgPath := filepath.Join(dir, "config.json")
	if err := cfg.Save(cfgPath); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan string, 1)
	d.OpenPath = func(path string) error { opened <- path; return nil }
	var initial Status
	commands, ticks := make(chan Command), make(chan time.Time)
	states, release := make(chan Status, 8), make(chan struct{})
	driveTray(&d, &initial, commands, ticks, states, release)
	code := make(chan int, 1)
	go func() { code <- Run(d) }()

	waitState(t, states, "Running")
	if initial.Label() != "Starting" || initial.Listeners[0].Detail != "pending" || initial.Upstream.Detail != "not probed" {
		t.Fatalf("initial snapshot = %+v, want pending endpoints before the first Probe", initial)
	}
	commands <- Stop
	waitState(t, states, "Stopped")
	commands <- OpenLog // available while Stopped
	select {
	case path := <-opened:
		want := filepath.Join(dir, "bridge.log")
		if path != want || !filepath.IsAbs(path) {
			t.Fatalf("opened %q, want the exact absolute %q", path, want)
		}
	case <-time.After(limit):
		t.Fatal("Open Log never opened the log")
	}
	close(release)
	if c := <-code; c != 0 {
		t.Fatalf("Run = %d, want 0 (errs=%v)", c, f.errs)
	}
	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("Open Log rewrote Config:\n%s", after)
	}
	if !f.released {
		t.Error("Exit did not release the single-instance guard")
	}
}

func TestOpenLogFailureIsVisibleAndKeepsTheSessionWorking(t *testing.T) {
	f := newFake(t)
	d := f.deps()
	dir := spacedExe(t, f, &d)
	cfg := config.Config{Listeners: []string{freeAddress(t)}, Upstream: loopback(t).Addr().String()}
	if err := cfg.Save(filepath.Join(dir, "config.json")); err != nil {
		t.Fatal(err)
	}
	errs := make(chan string, 2)
	d.ShowError = func(title, text string) { errs <- title + ": " + text }
	d.OpenPath = func(string) error { return errors.New("no default app for .log") }
	var initial Status
	commands, ticks := make(chan Command), make(chan time.Time)
	states, release := make(chan Status, 8), make(chan struct{})
	driveTray(&d, &initial, commands, ticks, states, release)
	code := make(chan int, 1)
	go func() { code <- Run(d) }()

	waitState(t, states, "Running")
	commands <- Stop
	waitState(t, states, "Stopped")
	commands <- OpenLog
	select {
	case msg := <-errs:
		logPath := filepath.Join(dir, "bridge.log")
		if !strings.Contains(msg, "Cannot open log") || !strings.Contains(msg, logPath) || !strings.Contains(msg, "no default app for .log") {
			t.Fatalf("visible error = %q, want the exact log path and the cause", msg)
		}
	case <-time.After(limit):
		t.Fatal("an opening failure stayed silent")
	}
	commands <- Start // the visible failure leaves menu actions working
	waitState(t, states, "Running")
	close(release)
	if c := <-code; c != 0 {
		t.Fatalf("Run = %d, want 0", c)
	}
}
