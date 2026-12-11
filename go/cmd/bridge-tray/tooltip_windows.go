package main

import (
	"fmt"
	"os"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// Tray hover-text delivery (issue #103). fyne.io/systray v1.12.2 models the
// NOTIFYICONDATAW C union {UINT uTimeout; UINT uVersion;} as two consecutive
// uint32, so its unsafe.Sizeof is 984 instead of the real 976 and every field
// after szInfo shifts 4 bytes. Shell_NotifyIconW rejects a cbSize that matches
// no known version and falls back to the legacy 64-TCHAR szTip cap, clipping
// the hover text mid-line. We deliver the tip ourselves with a correctly
// laid-out struct (single union field, cbSize 976) via NIM_MODIFY, reusing
// systray's own window and icon id. tooltip_windows_test.go pins the layout.
//
// No new dependency: raw Win32 through syscall/unsafe, the same pattern as
// settings_windows.go and main.go's openPath/messageBox.

// guid mirrors the Windows GUID (16 bytes, 4-byte alignment).
type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// notifyIconData is the real NOTIFYICONDATAW on x64. TimeoutOrVersion is the
// C union modelled as ONE uint32 — do not split it into two fields.
type notifyIconData struct {
	Size                       uint32
	Wnd                        uintptr // HWND
	ID, Flags, CallbackMessage uint32
	Icon                       uintptr // HICON
	Tip                        [128]uint16
	State, StateMask           uint32
	Info                       [256]uint16
	TimeoutOrVersion           uint32 // union { uTimeout; uVersion }
	InfoTitle                  [64]uint16
	InfoFlags                  uint32
	GuidItem                   guid
	BalloonIcon                uintptr // HICON
}

const (
	nimModify        = 1
	nifTip           = 0x4
	systrayClassName = "SystrayClass"
	systrayIconID    = 100 // systray_windows.go registers its icon with id 100
)

// fillTip copies text into szTip as NUL-terminated UTF-16, never overflowing
// the 128-unit buffer (127 units + NUL) and never leaving a lone high surrogate.
// trayapp.Tooltip already caps at 127 code-point-aligned units; this is the
// delivery-side guard.
func fillTip(tip *[128]uint16, text string) {
	units := utf16.Encode([]rune(text))
	if len(units) > 127 {
		units = units[:127]
	}
	if n := len(units); n > 0 && units[n-1] >= 0xD800 && units[n-1] <= 0xDBFF {
		units = units[:n-1]
	}
	copy(tip[:], units)
	tip[len(units)] = 0
}

// enumState holds the per-call EnumWindows filter. The callback is allocated
// once (syscall callbacks cannot be freed) and reads this package-level state;
// setTrayTip runs only on the tray goroutine, so access is serialized. Passing
// the state through lParam would need a uintptr->unsafe.Pointer conversion
// that go vet flags, so the callback captures it directly instead.
type enumState struct {
	pid   uint32
	found uintptr
}

var enumFilter = &enumState{}

var enumWindowsProc = syscall.NewCallback(func(hwnd, lParam uintptr) uintptr {
	var pid uint32
	user32.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid != enumFilter.pid {
		return 1 // keep enumerating
	}
	var buf [256]uint16
	n, _, _ := user32.NewProc("GetClassNameW").Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n > 0 && syscall.UTF16ToString(buf[:n]) == systrayClassName {
		enumFilter.found = hwnd
		return 0 // stop
	}
	return 1
})

// findSystrayWindow returns systray's message window for THIS process. The
// class name is not unique machine-wide, so filter EnumWindows by our PID.
func findSystrayWindow() (uintptr, error) {
	enumFilter.pid = uint32(os.Getpid())
	enumFilter.found = 0
	user32.NewProc("EnumWindows").Call(enumWindowsProc, 0)
	if enumFilter.found == 0 {
		return 0, fmt.Errorf("systray window (%s) not found for pid %d", systrayClassName, enumFilter.pid)
	}
	return enumFilter.found, nil
}

// setTrayTip delivers the hover text with a correctly sized NOTIFYICONDATAW.
// Best-effort like systray.SetTooltip (also void): a delivery failure leaves
// the previous tip in place and is not fatal to the tray, so callers have
// nothing to do with an error.
func setTrayTip(text string) {
	hwnd, err := findSystrayWindow()
	if err != nil {
		return
	}
	var nid notifyIconData
	nid.Size = uint32(unsafe.Sizeof(nid))
	nid.Wnd = hwnd
	nid.ID = systrayIconID
	nid.Flags = nifTip
	fillTip(&nid.Tip, text)
	shell32.NewProc("Shell_NotifyIconW").Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}
