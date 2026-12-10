package trayapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/applog"
	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
	"github.com/krasotinpa/socks-http-bridge/go/internal/exitip"
)

const limit = 5 * time.Second

// harness drives the real session loop with controlled commands, ticks and
// rendering; only the fetch and the result popup are fakes.
type harness struct {
	commands chan Command
	ticks    chan time.Time
	states   chan Status
	rendered chan struct{}
	done     chan struct{}
}

func startSession(t *testing.T, cfg config.Config, path string, fetch ExitIPFetch, popup func(string), about func(string), openLog func()) *harness {
	t.Helper()
	log, err := applog.Open(filepath.Join(t.TempDir(), "bridge.log"), applog.DefaultMaxBytes, applog.DefaultBackups)
	if err != nil {
		t.Fatal(err)
	}
	ctx, exit := context.WithCancel(t.Context())
	h := &harness{
		commands: make(chan Command), ticks: make(chan time.Time),
		states: make(chan Status), rendered: make(chan struct{}), done: make(chan struct{}),
	}
	show := func(s Status) {
		select {
		case h.states <- s:
		case <-ctx.Done():
			return
		}
		select {
		case <-h.rendered:
		case <-ctx.Done():
		}
	}
	go func(done chan struct{}) {
		defer close(done)
		session(cfg, path, func(config.Config, Apply) {}, log, fetch, popup, about, openLog)(ctx, h.ticks, h.commands, show)
	}(h.done)
	t.Cleanup(func() {
		exit()
		select {
		case <-h.done:
		case <-time.After(limit):
			t.Error("session did not exit")
		}
		log.Close()
	})
	return h
}

// pending reads the next rendered frame without releasing the loop; state also
// releases it, as the screenshot-less tray would.
func (h *harness) pending(t *testing.T, want string) Status {
	t.Helper()
	select {
	case s := <-h.states:
		if s.State != want {
			t.Fatalf("got %s, %q; want %s", s.State, s.Diagnostics, want)
		}
		return s
	case <-time.After(limit):
		t.Fatalf("no %s update", want)
		return Status{}
	}
}

func (h *harness) state(t *testing.T, want string) {
	t.Helper()
	h.pending(t, want)
	h.rendered <- struct{}{}
}

// click delivers a tray action; a stuck session is a failure, not a hang.
func (h *harness) click(t *testing.T, command Command) {
	t.Helper()
	select {
	case h.commands <- command:
	case <-time.After(limit):
		t.Fatalf("the session stopped handling tray actions")
	}
}

func freeAddress(t *testing.T) string {
	t.Helper()
	l := loopback(t)
	addr := l.Addr().String()
	l.Close()
	return addr
}

func TestExitIPTestUsesAServingListenerAndDoesNotBlockTheSession(t *testing.T) {
	held := loopback(t) // occupies the first configured Listener's port
	serving := freeAddress(t)
	upstream := loopback(t)
	cfg := config.Config{Listeners: []string{held.Addr().String(), serving}, Upstream: upstream.Addr().String()}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	t.Cleanup(unblock)
	clicked := make(chan string, 1)
	fetch := ExitIPFetch(func(_ context.Context, listener string) (exitip.Result, error) {
		clicked <- listener
		<-release
		return exitip.Result{IP: "203.0.113.9", Country: "FI", City: "Helsinki", Org: "Example VPN AS64500"}, nil
	})
	results := make(chan string, 2)
	h := startSession(t, cfg, path, fetch, func(text string) { results <- text }, nil, nil)

	s := h.pending(t, "Degraded") // the first configured Listener cannot bind
	if len(s.Diagnostics) != 3 || !strings.Contains(s.Diagnostics[0], "failed to bind") || !strings.Contains(s.Diagnostics[1], "serving") {
		t.Fatalf("diagnostics = %q, want one failed and one serving Listener", s.Diagnostics)
	}
	h.rendered <- struct{}{}

	h.click(t, ExitIPTest)
	select {
	case listener := <-clicked:
		if listener != serving {
			t.Fatalf("test went through %s, want the serving Listener %s", listener, serving)
		}
	case <-time.After(limit):
		t.Fatal("the Exit IP Test never started")
	}
	select {
	case text := <-results:
		t.Fatalf("result shown before the fetch finished: %q", text)
	default:
	}
	// A fetch in flight must not stop the session from handling menu actions.
	h.click(t, Stop)
	h.state(t, "Stopped")
	unblock()
	select {
	case text := <-results:
		want := "Exit IP: 203.0.113.9\nCountry: FI\nCity: Helsinki\nASN/org: Example VPN AS64500"
		if text != want {
			t.Fatalf("result = %q, want %q", text, want)
		}
	case <-time.After(limit):
		t.Fatal("no result after the fetch finished")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("Exit IP Test rewrote Config:\n%s", after)
	}
}

func TestExitIPTestWithoutAServingListenerAsksForStart(t *testing.T) {
	cfg := config.Config{Listeners: []string{freeAddress(t)}, Upstream: loopback(t).Addr().String()}
	var calls atomic.Int32
	fetch := ExitIPFetch(func(context.Context, string) (exitip.Result, error) {
		calls.Add(1)
		return exitip.Result{IP: "203.0.113.9"}, nil
	})
	results := make(chan string, 2)
	h := startSession(t, cfg, filepath.Join(t.TempDir(), "config.json"), fetch, func(text string) { results <- text }, nil, nil)

	h.state(t, "Running")
	h.click(t, Stop)
	h.state(t, "Stopped")
	h.click(t, ExitIPTest)
	select {
	case text := <-results:
		if !strings.Contains(text, "no Listener is serving") || !strings.Contains(text, "start the Bridge") {
			t.Fatalf("result = %q, want an actionable no-Listener message", text)
		}
	case <-time.After(limit):
		t.Fatal("no message without a serving Listener")
	}
	if calls.Load() != 0 {
		t.Fatalf("the test made %d requests without a serving Listener", calls.Load())
	}
}

// A popup that stays open must swallow further clicks: one message window at a
// time, no request behind it, and the gate reopens once it is dismissed.
func TestExitIPTestShowsOnePopupForRepeatedClicksWhileStopped(t *testing.T) {
	cfg := config.Config{Listeners: []string{freeAddress(t)}, Upstream: loopback(t).Addr().String()}
	var fetched atomic.Int32
	fetch := ExitIPFetch(func(context.Context, string) (exitip.Result, error) {
		fetched.Add(1)
		return exitip.Result{IP: "203.0.113.9"}, nil
	})
	popups := make(chan string, 2)
	release := make(chan struct{})
	popup := func(text string) {
		popups <- text // visible to the test while this popup is still open
		<-release
	}
	h := startSession(t, cfg, filepath.Join(t.TempDir(), "config.json"), fetch, popup, nil, nil)

	h.state(t, "Running")
	h.click(t, Stop)
	h.state(t, "Stopped")

	h.click(t, ExitIPTest) // the first popup opens and stays open
	select {
	case text := <-popups:
		if !strings.Contains(text, "no Listener is serving") {
			t.Fatalf("first popup = %q", text)
		}
	case <-time.After(limit):
		t.Fatal("no popup for the first click")
	}
	h.click(t, ExitIPTest) // ignored while the first popup is still open
	h.click(t, Start)      // FIFO barrier: the ignored click has been handled
	h.state(t, "Running")
	select {
	case text := <-popups:
		t.Fatalf("second popup %q appeared while the first was open", text)
	default:
	}
	h.click(t, Stop) // the open popup still leaves menu actions working
	h.state(t, "Stopped")

	close(release) // dismiss the first popup; the gate must reopen
	deadline := time.Now().Add(limit)
	for {
		h.click(t, ExitIPTest)
		select {
		case text := <-popups:
			if !strings.Contains(text, "no Listener is serving") {
				t.Fatalf("popup after dismissal = %q", text)
			}
			if fetched.Load() != 0 {
				t.Fatalf("the test made %d requests with no serving Listener", fetched.Load())
			}
			return
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("a dismissed popup never released the single-flight gate")
		}
	}
}

// After Exit the session context is done: neither branch may fetch or open a
// popup while the process is going away.
func TestExitIPStaysSilentAfterExit(t *testing.T) {
	ctx, exit := context.WithCancel(t.Context())
	exit()
	var fetched, shown atomic.Int32
	fetch := func(context.Context, string) (exitip.Result, error) {
		fetched.Add(1)
		return exitip.Result{IP: "203.0.113.9"}, nil
	}
	show := func(string) { shown.Add(1) }
	// One instance per branch: both must actually run, not skip on a busy gate.
	for _, listener := range []string{"127.0.0.1:8118", ""} {
		x := &exitIP{ctx: ctx, fetch: fetch, show: show}
		x.start(listener)
	}
	// Both branches must stay silent once the session is gone; the only
	// observable is that nothing ever appears.
	time.Sleep(200 * time.Millisecond)
	if fetched.Load() != 0 || shown.Load() != 0 {
		t.Fatalf("after Exit: %d fetches, %d popups; want none", fetched.Load(), shown.Load())
	}
}

func TestResultPopupFallsBackToShowError(t *testing.T) {
	var shown []string
	fallback := resultPopup(Deps{ShowError: func(title, text string) { shown = append(shown, title+": "+text) }})
	fallback("boom")
	if len(shown) != 1 || !strings.Contains(shown[0], "Exit IP Test") || !strings.Contains(shown[0], "boom") {
		t.Fatalf("shown = %q, want the outcome through ShowError", shown)
	}
	var viaResult string
	direct := resultPopup(Deps{
		ShowResult: func(text string) { viaResult = text },
		ShowError:  func(string, string) { t.Error("ShowError used despite a result seam") },
	})
	direct("ok")
	if viaResult != "ok" {
		t.Fatalf("result seam not used: %q", viaResult)
	}
}

func TestExitIPTextShowsGeographyAndReadableErrors(t *testing.T) {
	full := exitip.Result{IP: "203.0.113.9", Country: "FI", City: "Helsinki", Org: "Example VPN AS64500"}
	want := "Exit IP: 203.0.113.9\nCountry: FI\nCity: Helsinki\nASN/org: Example VPN AS64500"
	if got := exitIPText(full, nil); got != want {
		t.Errorf("full result = %q, want %q", got, want)
	}
	for _, field := range []string{"Country: unknown", "City: unknown", "ASN/org: unknown"} {
		if got := exitIPText(exitip.Result{IP: "203.0.113.9"}, nil); !strings.Contains(got, field) {
			t.Errorf("missing geo fields = %q, want %q", got, field)
		}
	}
	failure := errors.New("request to https://ipinfo.io/json through Listener 127.0.0.1:8118 failed: timed out after 10s")
	if got, want := exitIPText(exitip.Result{}, failure), "Exit IP Test failed: "+failure.Error(); got != want {
		t.Errorf("error text = %q, want %q", got, want)
	}
}
