package trayapp

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
)

// fake records the visible-error and tray seams; Config, log and file
// effects are real, in tmp dirs. No COM, no live tray, no real mutex.
type fake struct {
	dir         string
	acquireOK   bool
	acquireErr  error
	released    bool
	errs        []string
	trayCalls   int
	trayIcon    []byte
	trayState   string
	trayLabel   string
	diagnostics []string
	trayErr     error
}

func newFake(t *testing.T) *fake {
	t.Helper()
	return &fake{dir: t.TempDir(), acquireOK: true}
}

func (f *fake) deps() Deps {
	return Deps{
		ExePath: func() (string, error) { return filepath.Join(f.dir, "bridge-tray.exe"), nil },
		Acquire: func() (func(), bool, error) {
			if f.acquireErr != nil {
				return nil, false, f.acquireErr
			}
			if !f.acquireOK {
				return nil, false, nil
			}
			return func() { f.released = true }, true, nil
		},
		ShowError: func(title, text string) { f.errs = append(f.errs, title+": "+text) },
		RunTray: func(status Status, _ Session) error {
			f.trayCalls++
			f.trayIcon = status.Icon
			f.diagnostics = status.Diagnostics
			f.trayState = status.State
			f.trayLabel = status.Label()
			return f.trayErr
		},
	}
}

func (f *fake) write(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fake) read(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestFirstRunCreatesDefaultsNextToExeAndRunsTray(t *testing.T) {
	f := newFake(t)
	if code := Run(f.deps()); code != 0 {
		t.Fatalf("Run = %d, want 0 (errs=%v)", code, f.errs)
	}
	cfg, err := config.Load(filepath.Join(f.dir, "config.json"))
	if err != nil {
		t.Fatalf("first-run Config: %v", err)
	}
	if !reflect.DeepEqual(cfg, config.Default()) {
		t.Errorf("first-run Config = %+v, want defaults", cfg)
	}
	if len(f.read(t, "bridge.log")) == 0 {
		t.Error("first-run log is empty")
	}
	if f.trayLabel != "Starting" {
		t.Fatalf("initial label = %q", f.trayLabel)
	}
	if f.trayCalls != 1 || f.trayState != "" || f.trayIcon != nil {
		t.Errorf("before the first Probe: calls=%d state=%q icon present=%v; want no measured state or glyph", f.trayCalls, f.trayState, f.trayIcon != nil)
	}
	if !f.released {
		t.Error("Exit did not release the single-instance guard")
	}
}

func TestExistingConfigIsNotOverwritten(t *testing.T) {
	f := newFake(t)
	body := "{\n  \"listeners\": [\"127.0.0.1:9000\"],\n  \"upstream\": \"127.0.0.1:1080\"\n}\n"
	f.write(t, "config.json", body)
	if code := Run(f.deps()); code != 0 {
		t.Fatalf("Run = %d (errs=%v)", code, f.errs)
	}
	if got := string(f.read(t, "config.json")); got != body {
		t.Errorf("existing Config rewritten:\n%s", got)
	}
}

func TestStartupTrayIdentifiesPendingEndpoints(t *testing.T) {
	f := newFake(t)
	f.write(t, "config.json", `{"listeners":["127.0.0.1:8123","127.0.0.2:8123"],"upstream":"127.0.0.1:9123"}`)
	if Run(f.deps()) != 0 {
		t.Fatal(f.errs)
	}
	want := []string{"Listener 127.0.0.1:8123 — pending", "Listener 127.0.0.2:8123 — pending", "Upstream 127.0.0.1:9123 — not probed"}
	if !reflect.DeepEqual(f.diagnostics, want) {
		t.Fatalf("diagnostics = %q, want %q", f.diagnostics, want)
	}
}

func TestMalformedConfigShowsVisibleErrorAndKeepsFile(t *testing.T) {
	f := newFake(t)
	f.write(t, "config.json", "{broken")
	if code := Run(f.deps()); code != 1 {
		t.Fatalf("Run = %d, want 1", code)
	}
	if len(f.errs) != 1 || !strings.Contains(f.errs[0], "config.json") {
		t.Errorf("errs = %v, want one visible error naming config.json", f.errs)
	}
	if got := string(f.read(t, "config.json")); got != "{broken" {
		t.Errorf("malformed Config overwritten: %q", got)
	}
	if f.trayCalls != 0 {
		t.Error("tray ran despite the Config error")
	}
	if _, err := os.Stat(filepath.Join(f.dir, "bridge.log")); !os.IsNotExist(err) {
		t.Error("log created despite the Config error")
	}
}

func TestSecondInstanceExplainsVisiblyAndTouchesNothing(t *testing.T) {
	f := newFake(t)
	f.acquireOK = false
	if code := Run(f.deps()); code != 1 {
		t.Fatalf("Run = %d, want 1", code)
	}
	if len(f.errs) != 1 {
		t.Errorf("errs = %v, want one visible explanation", f.errs)
	}
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("second instance mutated state: %v", entries)
	}
	if f.trayCalls != 0 {
		t.Error("second instance ran a tray")
	}
}

func TestGuardFailureShowsDistinctVisibleError(t *testing.T) {
	f := newFake(t)
	f.acquireErr = errors.New("CreateMutexW failed: The parameter is incorrect.")
	if code := Run(f.deps()); code != 1 {
		t.Fatalf("Run = %d, want 1", code)
	}
	if len(f.errs) != 1 || !strings.Contains(f.errs[0], "guard") {
		t.Errorf("errs = %v, want the guard failure surfaced", f.errs)
	}
	if strings.Contains(f.errs[0], "Another Bridge instance") {
		t.Error("outright guard failure misreported as another instance")
	}
	if f.trayCalls != 0 {
		t.Error("tray ran despite the guard failure")
	}
}

func TestUnwritableFolderShowsVisibleError(t *testing.T) {
	f := newFake(t)
	// A regular file where the exe's directory should be: nothing can be
	// created next to the "executable".
	blocker := filepath.Join(f.dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := f.deps()
	d.ExePath = func() (string, error) { return filepath.Join(blocker, "bridge-tray.exe"), nil }
	if code := Run(d); code != 1 {
		t.Fatalf("Run = %d, want 1", code)
	}
	if len(f.errs) != 1 || !strings.Contains(f.errs[0], "config.json") {
		t.Errorf("errs = %v, want one visible Config-write error", f.errs)
	}
	if f.trayCalls != 0 {
		t.Error("tray ran despite the unwritable folder")
	}
}

func TestUnopenableLogStillShowsVisibleError(t *testing.T) {
	f := newFake(t)
	f.write(t, "config.json", `{"listeners": ["127.0.0.1:8118"], "upstream": "127.0.0.1:9090"}`)
	// bridge.log exists as a directory: the log cannot open, but the
	// visible error must still fire (MessageBox does not need the log).
	if err := os.Mkdir(filepath.Join(f.dir, "bridge.log"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := Run(f.deps()); code != 1 {
		t.Fatalf("Run = %d, want 1", code)
	}
	if len(f.errs) != 1 || !strings.Contains(f.errs[0], "bridge.log") {
		t.Errorf("errs = %v, want one visible log error", f.errs)
	}
	if f.trayCalls != 0 {
		t.Error("tray ran despite the log error")
	}
}

func TestTrayFailureShowsVisibleErrorAndReleasesGuard(t *testing.T) {
	f := newFake(t)
	f.trayErr = errors.New("tray loop failed")
	if code := Run(f.deps()); code != 1 {
		t.Fatalf("Run = %d, want 1", code)
	}
	if len(f.errs) != 1 || !strings.Contains(f.errs[0], "tray loop failed") {
		t.Errorf("errs = %v, want the tray failure surfaced", f.errs)
	}
	if !f.released {
		t.Error("guard not released after the tray failure")
	}
}
