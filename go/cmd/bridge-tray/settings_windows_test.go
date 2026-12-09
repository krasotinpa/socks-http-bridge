package main

import (
	"errors"
	"reflect"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
	"github.com/krasotinpa/socks-http-bridge/go/internal/trayapp"
)

// Create the real template modeless and hidden. No tray, foreground windows or input automation.
func TestSettingsControlsEditDraftAndCanDeclineRestart(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cfg := config.Config{Listeners: []string{"localhost:1", "localhost:2"}, Upstream: "localhost:3"}
	template := settingsTemplate(cfg)
	hwnd, _, err := user32.NewProc("CreateDialogIndirectParamW").Call(0, uintptr(unsafe.Pointer(&template[0])), 0, 0, 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	defer user32.NewProc("DestroyWindow").Call(hwnd)
	if v, _, _ := user32.NewProc("IsWindowVisible").Call(hwnd); v != 0 {
		t.Fatal("expected hidden dialog")
	}
	if got := settingsDraft(hwnd); !reflect.DeepEqual(got, cfg) {
		t.Fatalf("initial controls: %+v", got)
	}
	set := func(id uintptr, text string) {
		t.Helper()
		p, err := syscall.UTF16PtrFromString(text)
		if err != nil {
			t.Fatal(err)
		}
		if ok, _, err := user32.NewProc("SetDlgItemTextW").Call(hwnd, id, uintptr(unsafe.Pointer(p))); ok == 0 {
			t.Fatal(err)
		}
	}
	set(listenersID, " localhost:4 \r\nlocalhost:5\r\n")
	set(upstreamID, "localhost:6")
	want := config.Config{Listeners: []string{"localhost:4", "localhost:5"}, Upstream: "localhost:6"}
	var calls []bool
	apply := func(draft config.Config, confirmed bool) error {
		if !reflect.DeepEqual(draft, want) {
			t.Fatalf("edited controls: %+v", draft)
		}
		calls = append(calls, confirmed)
		if !confirmed {
			return trayapp.ErrConfirmRestart
		}
		return nil
	}
	for _, accept := range []bool{false, true} {
		calls = nil
		closed, err := submitSettings(settingsDraft(hwnd), apply, func() bool { return accept })
		if err != nil || closed != accept {
			t.Fatalf("confirm %v: close=%v, err=%v", accept, closed, err)
		}
		wantCalls := []bool{false}
		if accept {
			wantCalls = append(wantCalls, true)
		}
		if !reflect.DeepEqual(calls, wantCalls) {
			t.Fatal(calls)
		}
	}
	set(listenersID, "")
	closed, err := submitSettings(settingsDraft(hwnd), func(c config.Config, _ bool) error { return c.Validate() }, func() bool { t.Fatal("asked for confirmation before validation"); return false })
	if closed || err == nil || errors.Is(err, trayapp.ErrConfirmRestart) {
		t.Fatalf("empty form: close=%v, err=%v", closed, err)
	}
}
