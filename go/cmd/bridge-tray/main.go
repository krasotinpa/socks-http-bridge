// Command bridge-tray is the console-free portable Windows tray shell
// (spec #71, slice #73). Build from go/:
//
//	go build -ldflags "-H windowsgui" -o bridge-tray.exe ./cmd/bridge-tray
//
// Double-clicking the exe shows the Bridge glyph in the tray with the
// Stopped Bridge State and an Exit action; forwarding arrives in #74.
// Config and the bounded log live next to the exe, never in the launching
// directory.
package main

import (
	"os"
	"syscall"
	"unsafe"

	"fyne.io/systray"

	"github.com/krasotinpa/socks-http-bridge/go/internal/singleinstance"
	"github.com/krasotinpa/socks-http-bridge/go/internal/trayapp"
)

func main() {
	os.Exit(trayapp.Run(trayapp.Deps{
		ExePath:   os.Executable,
		Acquire:   singleinstance.Acquire,
		ShowError: showError,
		RunTray:   runTray,
	}))
}

// showError is MessageBoxW via user32/syscall: visible even when no log
// could open, with no dependency beyond the standard library.
func showError(title, text string) {
	user32 := syscall.NewLazyDLL("user32.dll")
	messageBoxW := user32.NewProc("MessageBoxW")
	t, err1 := syscall.UTF16PtrFromString(title)
	x, err2 := syscall.UTF16PtrFromString(text)
	if err1 != nil || err2 != nil {
		return
	}
	const mbOKIconError = 0x00000010 // MB_OK | MB_ICONERROR
	messageBoxW.Call(0, uintptr(unsafe.Pointer(x)), uintptr(unsafe.Pointer(t)), mbOKIconError)
}

// runTray blocks in the systray loop until Exit; the menu is minimal for
// this slice: the observable Bridge State plus Exit. systray.Run returns
// no error (toolkit failures only reach its internal log), so runTray
// always returns nil and trayapp's tray-failure MessageBox branch is
// exercised solely by the fake test seam — unreachable in production
// until a toolkit that reports errors replaces systray.Run.
func runTray(icon []byte, state string) error {
	systray.Run(func() {
		systray.SetIcon(icon)
		systray.SetTooltip("Socks HTTP Bridge — " + state)
		stateItem := systray.AddMenuItem(state, "Bridge State (forwarding arrives in a later slice)")
		stateItem.Disable()
		systray.AddSeparator()
		exit := systray.AddMenuItem("Exit", "Exit the Bridge and release the tray guard")
		go func() {
			<-exit.ClickedCh
			systray.Quit()
		}()
	}, func() {})
	return nil
}
