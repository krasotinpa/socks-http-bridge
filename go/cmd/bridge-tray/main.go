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
		systray.SetTooltip("Socks HTTP Bridge — " + initial.Label())
		state := systray.AddMenuItem(initial.Label(), "Bridge State")
		state.Disable()
		var rows []*systray.MenuItem
		for _, line := range initial.Diagnostics {
			row := systray.AddMenuItem(line, "")
			row.Disable()
			rows = append(rows, row)
		}
		systray.AddSeparator()
		// Separate menu IDs preserve what was clicked even if a status update is delayed.
		start := systray.AddMenuItem("Start", "Start the Bridge")
		start.Disable()
		stop := systray.AddMenuItem("Stop", "Stop the Bridge")
		exit := systray.AddMenuItem("Exit", "Stop the Bridge and exit")
		commands := make(chan trayapp.Command)
		go func() {
			// While a Probe is in flight, retain the most recent explicit request.
			var send chan<- trayapp.Command
			var next trayapp.Command
			for {
				select {
				case <-ctx.Done():
					return
				case <-exit.ClickedCh:
					cancel()
					systray.Quit()
					return
				case <-start.ClickedCh:
					next, send = trayapp.Start, commands
				case <-stop.ClickedCh:
					next, send = trayapp.Stop, commands
				case send <- next:
					send = nil
				}
			}
		}()
		ticks := time.NewTicker(10 * time.Second)
		defer ticks.Stop()
		var previous trayapp.Status
		serve(ctx, ticks.C, commands, func(s trayapp.Status) {
			if s.State != previous.State {
				systray.SetIcon(s.Icon)
				systray.SetTooltip("Socks HTTP Bridge — " + s.State)
				state.SetTitle(s.State)
				if s.State == "Stopped" {
					stop.Disable()
					start.Enable()
				} else {
					start.Disable()
					stop.Enable()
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
