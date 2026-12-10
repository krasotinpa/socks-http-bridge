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
		ExePath:      os.Executable,
		Acquire:      singleinstance.Acquire,
		ShowError:    showError,
		ShowResult:   showResult,
		EditSettings: newSettingsEditor(),
		RunTray:      runTray,
	}))
}

// showError is MessageBoxW via user32/syscall: visible even when no log
// could open, with no dependency beyond the standard library.
func showError(title, text string) {
	messageBox(0, title, text, 0x10) // MB_OK | MB_ICONERROR
}

// showResult surfaces the Exit IP Test outcome (or its readable failure) in a
// visible box, the same dependency-free way as showError.
func showResult(text string) {
	messageBox(0, "Exit IP Test", text, 0x40) // MB_OK | MB_ICONINFORMATION
}

func messageBox(owner uintptr, title, text string, flags uintptr) uintptr {
	t, err1 := syscall.UTF16PtrFromString(title)
	x, err2 := syscall.UTF16PtrFromString(text)
	if err1 != nil || err2 != nil {
		return 0
	}
	result, _, _ := user32.NewProc("MessageBoxW").Call(owner, uintptr(unsafe.Pointer(x)), uintptr(unsafe.Pointer(t)), flags)
	return result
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
		var rows []*systray.MenuItem
		addRow := func(line string) {
			row := state.AddSubMenuItem(line, "")
			row.Disable()
			rows = append(rows, row)
		}
		for _, line := range initial.Diagnostics {
			addRow(line)
		}
		systray.AddSeparator()
		// Separate menu IDs preserve what was clicked even if a status update is delayed.
		start := systray.AddMenuItem("Start", "Start the Bridge")
		start.Disable()
		stop := systray.AddMenuItem("Stop", "Stop the Bridge")
		settings := systray.AddMenuItem("Settings…", "Edit Listeners and Upstream")
		exitIPTest := systray.AddMenuItem("Exit IP Test", "Show the public egress IP through the Bridge")
		exit := systray.AddMenuItem("Exit", "Stop the Bridge and exit")
		commands := make(chan trayapp.Command)
		go func() {
			// While a Probe is in flight, retain the most recent explicit request.
			var send chan<- trayapp.Command
			var openSettings chan<- trayapp.Command // opening the editor must not overwrite a pending Stop
			var testRequest chan<- trayapp.Command  // neither must an Exit IP Test click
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
				case <-settings.ClickedCh:
					openSettings = commands
				case openSettings <- trayapp.Settings:
					openSettings = nil
				case <-exitIPTest.ClickedCh:
					testRequest = commands
				case testRequest <- trayapp.ExitIPTest:
					testRequest = nil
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
			for len(rows) > len(s.Diagnostics) {
				rows[len(rows)-1].Remove()
				rows = rows[:len(rows)-1]
			}
			for i, line := range s.Diagnostics {
				if i == len(rows) {
					addRow(line)
				} else if i >= len(previous.Diagnostics) || previous.Diagnostics[i] != line {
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
