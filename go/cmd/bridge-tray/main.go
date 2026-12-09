// Command bridge-tray is the portable Windows Bridge. Build from go/:
//
//	go build -ldflags "-H windowsgui" -o bridge-tray.exe ./cmd/bridge-tray
package main

import (
	"context"
	"os"
	"syscall"
	"time"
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

func runTray(initial trayapp.Status, serve trayapp.Session) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			return
		case <-ready:
		}
		state := systray.AddMenuItem(initial.State, "Bridge State")
		state.Disable()
		var rows []*systray.MenuItem
		for _, line := range initial.Diagnostics {
			row := systray.AddMenuItem(line, "")
			row.Disable()
			rows = append(rows, row)
		}
		systray.AddSeparator()
		action := systray.AddMenuItem("Stop", "Start or stop the Bridge")
		exit := systray.AddMenuItem("Exit", "Stop the Bridge and exit")
		// Receive menu clicks even during a slow Probe. Coalesce repeat clicks
		// while a requested toggle is still pending.
		toggle := make(chan struct{}, 1)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-exit.ClickedCh:
					cancel()
					systray.Quit()
					return
				case <-action.ClickedCh:
					select {
					case toggle <- struct{}{}:
					default:
					}
				}
			}
		}()
		ticks := time.NewTicker(10 * time.Second)
		defer ticks.Stop()
		var previous trayapp.Status
		serve(ctx, ticks.C, toggle, func(s trayapp.Status) {
			if s.State != previous.State {
				systray.SetIcon(s.Icon)
				systray.SetTooltip("Socks HTTP Bridge — " + s.State)
				state.SetTitle(s.State)
				if s.State == "Stopped" {
					action.SetTitle("Start")
				} else {
					action.SetTitle("Stop")
				}
			}
			for i, line := range s.Diagnostics {
				if previous.Diagnostics == nil || previous.Diagnostics[i] != line {
					rows[i].SetTitle(line)
				}
			}
			previous = s
		})
	}()
	systray.Run(func() { close(ready) }, cancel)
	cancel()
	<-done // release Listeners and clients before the log and mutex
	return nil
}
