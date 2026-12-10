package trayapp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
)

func TestAboutTextShowsNameVersionLicenseAndProjectURL(t *testing.T) {
	got := aboutText("9.9.9")
	for _, want := range []string{"Socks HTTP Bridge", "Version 9.9.9", "License: MIT", "https://github.com/krasotinpa/socks-http-bridge"} {
		if !strings.Contains(got, want) {
			t.Fatalf("about text %q missing %q", got, want)
		}
	}
}

func TestDevBuildDoesNotClaimToBeARelease(t *testing.T) {
	if version != "dev" {
		t.Fatalf("default version = %q; a plain go build must stay dev", version)
	}
	got := aboutText(version)
	if !strings.Contains(got, "Development build (not a release)") || strings.Contains(got, "Version dev") {
		t.Fatalf("dev about text = %q, want an honest development fallback", got)
	}
}

func TestAboutPopupFallsBackToShowError(t *testing.T) {
	var shown []string
	fallback := aboutPopup(Deps{ShowError: func(title, text string) { shown = append(shown, title+": "+text) }})
	fallback("boom")
	if len(shown) != 1 || !strings.Contains(shown[0], "About") || !strings.Contains(shown[0], "boom") {
		t.Fatalf("shown = %q, want the About text through ShowError", shown)
	}
	var viaAbout string
	direct := aboutPopup(Deps{
		ShowAbout: func(text string) { viaAbout = text },
		ShowError: func(string, string) { t.Error("ShowError used despite an About seam") },
	})
	direct("ok")
	if viaAbout != "ok" {
		t.Fatalf("About seam not used: %q", viaAbout)
	}
}

// A run in flight swallows further clicks; the gate reopens once it finishes.
func TestActionSingleFlight(t *testing.T) {
	ctx, exit := context.WithCancel(context.Background())
	defer exit()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var runs atomic.Int32
	a := &action{ctx: ctx}
	blocking := func() { runs.Add(1); started <- struct{}{}; <-release }
	a.run(blocking)
	select {
	case <-started:
	case <-time.After(limit):
		t.Fatal("the action never ran")
	}
	a.run(blocking) // ignored while the first run is in flight
	select {
	case <-started:
		t.Fatal("a second run started while the first was in flight")
	default:
	}
	close(release) // dismiss; the gate must reopen
	deadline := time.Now().Add(limit)
	for {
		a.run(func() { runs.Add(1); started <- struct{}{} })
		select {
		case <-started:
			if runs.Load() != 2 {
				t.Fatalf("runs = %d, want exactly 2", runs.Load())
			}
			return
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("a finished run never released the single-flight gate")
		}
	}
}

func TestActionStaysSilentAfterExit(t *testing.T) {
	ctx, exit := context.WithCancel(context.Background())
	exit()
	var runs atomic.Int32
	a := &action{ctx: ctx}
	a.run(func() { runs.Add(1) })
	time.Sleep(100 * time.Millisecond)
	if runs.Load() != 0 {
		t.Fatal("the action ran after Exit")
	}
}

func TestAboutWhileStoppedShowsOnePopupAndKeepsActionsWorking(t *testing.T) {
	cfg := config.Config{Listeners: []string{freeAddress(t)}, Upstream: loopback(t).Addr().String()}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	popups := make(chan string, 2)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	about := func(text string) { popups <- text; <-release }
	h := startSession(t, cfg, path, nil, nil, about, func() {})

	h.state(t, "Running")
	h.click(t, Stop)
	h.state(t, "Stopped")

	h.click(t, About) // available while Stopped
	select {
	case text := <-popups:
		if want := aboutText(version); text != want {
			t.Fatalf("about popup = %q, want %q", text, want)
		}
	case <-time.After(limit):
		t.Fatal("no About popup while Stopped")
	}
	h.click(t, About) // ignored while the first popup is open
	h.click(t, Start) // FIFO barrier: the ignored click has been handled
	h.state(t, "Running")
	select {
	case text := <-popups:
		t.Fatalf("second About popup %q appeared while the first was open", text)
	default:
	}
	h.click(t, Stop) // the open popup still leaves menu actions working
	h.state(t, "Stopped")
	unblock()
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("About rewrote Config:\n%s", after)
	}
}

func TestOpenLogWhileStoppedRunsOffTheSessionLoop(t *testing.T) {
	cfg := config.Config{Listeners: []string{freeAddress(t)}, Upstream: loopback(t).Addr().String()}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan struct{}, 2)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	openLog := func() { opened <- struct{}{}; <-release }
	h := startSession(t, cfg, path, nil, nil, func(string) {}, openLog)

	h.state(t, "Running")
	h.click(t, Stop)
	h.state(t, "Stopped")

	h.click(t, OpenLog) // available while Stopped
	select {
	case <-opened:
	case <-time.After(limit):
		t.Fatal("Open Log never ran while Stopped")
	}
	// A slow opener must not stop the session from handling menu actions.
	h.click(t, Start)
	h.state(t, "Running")
	h.click(t, OpenLog) // ignored while the first open is in flight
	h.click(t, Stop)    // FIFO barrier: the ignored click has been handled
	h.state(t, "Stopped")
	select {
	case <-opened:
		t.Fatal("a second open ran while the first was in flight")
	default:
	}
	unblock()
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("Open Log rewrote Config:\n%s", after)
	}
}

// The hover text must refresh when an endpoint detail changes even though the
// aggregate Bridge State stays the same (Degraded before and after).
func TestSessionRefreshesEndpointDetailsUnderUnchangedAggregateState(t *testing.T) {
	heldA, heldC := loopback(t), loopback(t)
	serving := freeAddress(t)
	upstream := loopback(t)
	cfg := config.Config{
		Listeners: []string{heldA.Addr().String(), serving, heldC.Addr().String()},
		Upstream:  upstream.Addr().String(),
	}
	h := startSession(t, cfg, filepath.Join(t.TempDir(), "config.json"), nil, nil, func(string) {}, func() {})

	s := h.pending(t, "Degraded")
	if s.Listeners[0].Detail != "failed to bind" || s.Listeners[1].Detail != "serving" || s.Listeners[2].Detail != "failed to bind" {
		t.Fatalf("first snapshot = %v, want A/C failed and B serving", s.Listeners)
	}
	h.rendered <- struct{}{}

	heldA.Close() // the port frees up; the next scheduled Probe binds it
	h.ticks <- time.Now()
	s2 := h.pending(t, "Degraded") // aggregate unchanged, details changed
	if s2.Listeners[0].Detail != "serving" || s2.Listeners[2].Detail != "failed to bind" {
		t.Fatalf("refreshed snapshot = %v, want A serving and C failed", s2.Listeners)
	}
	if Tooltip(s) == Tooltip(s2) {
		t.Fatal("the hover text must change when endpoint details change under the same aggregate state")
	}
	h.rendered <- struct{}{}
}
