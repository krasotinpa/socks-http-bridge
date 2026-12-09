package main

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
	"github.com/krasotinpa/socks-http-bridge/go/internal/trayapp"
)

var user32 = syscall.NewLazyDLL("user32.dll")

const (
	settingsTitle = "Socks HTTP Bridge — Settings"
	listenersID   = 101
	upstreamID    = 102
	applyID       = 1 // IDOK
	cancelID      = 2 // IDCANCEL, including Escape
)

// A standard DLGTEMPLATE in dialog units: no resource compiler, toolkit or runtime.
func settingsTemplate(cfg config.Config) []uint16 {
	const dialog = 0x80c80840 // WS_POPUP | WS_CAPTION | WS_SYSMENU | DS_CENTER | DS_SETFONT
	words := []uint16{dialog & 0xffff, dialog >> 16, 0, 0, 6, 0, 0, 264, 156, 0, 0}
	text := func(s string) { words = append(words, utf16.Encode([]rune(s))...); words = append(words, 0) }
	text(settingsTitle)
	words = append(words, 9)
	text("Segoe UI")
	control := func(class, id, x, y, w, h uint16, style uint32, caption string) {
		if len(words)%2 != 0 {
			words = append(words, 0)
		} // DLGITEMTEMPLATE must begin on a DWORD boundary.
		style |= 0x50000000 // WS_CHILD | WS_VISIBLE
		words = append(words, uint16(style), uint16(style>>16), 0, 0, x, y, w, h, id, 0xffff, class)
		text(caption)
		words = append(words, 0)
	}
	const button, edit, label = 0x80, 0x81, 0x82
	const field = 0x00810080 // WS_BORDER | WS_TABSTOP | ES_AUTOHSCROLL
	control(label, 0xffff, 8, 7, 248, 12, 0, "&Listeners (one host:port per line)")
	control(edit, listenersID, 8, 20, 248, 65, field|0x00201044, strings.Join(cfg.Listeners, "\r\n")) // vertical scroll, multiline, auto-scroll, want return
	control(label, 0xffff, 8, 92, 248, 12, 0, "&Upstream (SOCKS5 host:port)")
	control(edit, upstreamID, 8, 105, 248, 15, field, cfg.Upstream)
	control(button, applyID, 149, 132, 50, 16, 0x10001, "&Apply") // WS_TABSTOP | BS_DEFPUSHBUTTON
	control(button, cancelID, 206, 132, 50, 16, 0x10000, "Cancel")
	return words
}

func settingsDraft(hwnd uintptr) config.Config {
	text := func(id uintptr) string {
		control, _, _ := user32.NewProc("GetDlgItem").Call(hwnd, id)
		n, _, _ := user32.NewProc("GetWindowTextLengthW").Call(control)
		buf := make([]uint16, n+1)
		user32.NewProc("GetWindowTextW").Call(control, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		return strings.TrimSpace(syscall.UTF16ToString(buf))
	}
	draft := config.Config{Upstream: text(upstreamID)}
	for line := range strings.SplitSeq(text(listenersID), "\n") {
		if addr := strings.TrimSpace(line); addr != "" {
			draft.Listeners = append(draft.Listeners, addr)
		}
	}
	return draft
}

func submitSettings(draft config.Config, apply trayapp.Apply, confirm func() bool) (closeDialog bool, err error) {
	err = apply(draft, false)
	if errors.Is(err, trayapp.ErrConfirmRestart) {
		if !confirm() {
			return false, nil
		}
		err = apply(draft, true)
	}
	return err == nil, err
}

// The session opens one editor at a time. Allocate one Win32 callback for its lifetime,
// not one per click (syscall callbacks cannot be freed).
func newSettingsEditor() func(config.Config, trayapp.Apply) {
	var apply trayapp.Apply
	proc := syscall.NewCallback(func(hwnd, msg, wParam, lParam uintptr) uintptr {
		switch msg {
		case 0x110:
			return 1 // WM_INITDIALOG: focus the first edit
		case 0x111: // WM_COMMAND
			switch uint16(wParam) {
			case applyID:
				closeDialog, err := submitSettings(settingsDraft(hwnd), apply, func() bool {
					return messageBox(hwnd, settingsTitle, trayapp.ErrConfirmRestart.Error(), 0x134) == 6 // Yes/No, warning, default No
				})
				if err != nil {
					messageBox(hwnd, settingsTitle, err.Error(), 0x10)
				}
				if closeDialog {
					user32.NewProc("EndDialog").Call(hwnd, applyID)
				}
			case cancelID:
				user32.NewProc("EndDialog").Call(hwnd, cancelID)
			default:
				return 0
			}
			return 1
		case 0x10: // WM_CLOSE: discard without submitting
			user32.NewProc("EndDialog").Call(hwnd, cancelID)
			return 1
		}
		return 0
	})
	return func(cfg config.Config, submit trayapp.Apply) {
		apply = submit
		template := settingsTemplate(cfg)
		result, _, err := user32.NewProc("DialogBoxIndirectParamW").Call(0, uintptr(unsafe.Pointer(&template[0])), 0, proc, 0)
		apply = nil
		if result == ^uintptr(0) || result == 0 {
			showError(settingsTitle, fmt.Sprintf("Cannot open Settings: %v", err))
		}
	}
}
