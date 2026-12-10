package trayapp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/applog"
	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
	"github.com/krasotinpa/socks-http-bridge/go/internal/tunneling"
)

// Command names the clicked menu item, not an inversion of the last Probe.
type Command uint8

const (
	Stop Command = iota
	Start
	Settings
	ExitIPTest
	OpenLog
	About
)

// Apply submits a draft to the session that owns the serving Listeners.
type Apply func(draft config.Config, confirmed bool) error

var ErrConfirmRestart = errors.New("Applying these settings will restart the Listeners and drop active Tunnels. Apply anyway?")

type applyRequest struct {
	draft     config.Config
	confirmed bool
	reply     chan error
}

func (r applyRequest) commit(current config.Config, active bool, path string) (changed bool, err error) {
	if err := r.draft.Validate(); err != nil {
		return false, err
	}
	if slices.Equal(current.Listeners, r.draft.Listeners) && current.Upstream == r.draft.Upstream {
		return false, nil
	}
	if active && !r.confirmed {
		return false, ErrConfirmRestart
	}
	if err := r.draft.Save(path); err != nil {
		return false, fmt.Errorf("Cannot save Config %s: %w", path, err)
	}
	return true, nil
}

// Session runs until Exit cancels ctx. One loop owns Start/Stop, retries and
// snapshots so a stale Probe cannot override a user Stop or restart a Tunnel.
type Session func(ctx context.Context, ticks <-chan time.Time, commands <-chan Command, show func(Status))

func session(cfg config.Config, path string, edit func(config.Config, Apply), log *applog.Logger, exitIPFetch ExitIPFetch, showResult func(string), showAbout func(string), openLog func()) Session {
	return func(ctx context.Context, ticks <-chan time.Time, commands <-chan Command, show func(Status)) {
		type listener struct {
			net.Listener
			done chan struct{}
		}
		bound := map[string]listener{}
		stop := func() {
			for _, l := range bound {
				l.Close()
			}
			for _, l := range bound {
				<-l.done
			}
			clear(bound)
		}
		defer stop()
		desired := Start
		requests := make(chan applyRequest)
		apply := func(draft config.Config, confirmed bool) error {
			draft.Listeners = slices.Clone(draft.Listeners)
			r := applyRequest{draft, confirmed, make(chan error, 1)}
			select {
			case requests <- r:
				return <-r.reply
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		var editorDone chan struct{}
		var previous Status
		test := &exitIP{ctx: ctx, fetch: exitIPFetch, show: showResult}
		// About and Open Log are available in every state, run off the loop
		// and never touch Config, Listeners or Tunnels.
		aboutAction, logAction := &action{ctx: ctx}, &action{ctx: ctx}
		// The test goes through a Listener that is actually serving, never
		// merely the first configured one.
		servingListener := func() string {
			for _, addr := range cfg.Listeners {
				if l, ok := bound[addr]; ok {
					select {
					case <-l.done:
					default:
						return addr
					}
				}
			}
			return ""
		}
		for ctx.Err() == nil {
			var s Status
			if desired == Start {
				for _, addr := range cfg.Listeners {
					if l, ok := bound[addr]; ok {
						select {
						case <-l.done:
							delete(bound, addr)
						default:
							continue
						}
					}
					var lc net.ListenConfig
					ln, err := lc.Listen(ctx, "tcp", tcpAddress(addr))
					if err != nil {
						continue
					}
					l := listener{ln, make(chan struct{})}
					bound[addr] = l
					go func() { defer close(l.done); tunneling.Serve(ln.(*net.TCPListener), tcpAddress(cfg.Upstream)) }()
				}
				s = probe(ctx, cfg, func(addr string) bool { _, ok := bound[addr]; return ok })
			} else {
				s = stopped(cfg)
			}
			if ctx.Err() != nil {
				return
			}
			if previous.State != s.State || !slices.Equal(previous.Diagnostics, s.Diagnostics) {
				log.Info("Bridge State: %s; %v", s.State, s.Diagnostics)
				previous = s
			}
			show(s)
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticks:
				case r := <-requests:
					changed, err := r.commit(cfg, desired == Start, path)
					if !changed {
						r.reply <- err
						continue
					}
					stop()
					cfg = r.draft
					r.reply <- nil
				case next := <-commands:
					if next == Settings {
						if editorDone != nil {
							select {
							case <-editorDone:
							default:
								continue
							}
						}
						draft := config.Config{Listeners: slices.Clone(cfg.Listeners), Upstream: cfg.Upstream}
						editorDone = make(chan struct{})
						go func(done chan struct{}) { defer close(done); edit(draft, apply) }(editorDone)
						continue
					}
					if next == ExitIPTest {
						test.start(servingListener())
						continue
					}
					if next == About {
						aboutAction.run(func() { showAbout(aboutText(version)) })
						continue
					}
					if next == OpenLog {
						logAction.run(openLog)
						continue
					}
					if next == desired {
						continue
					}
					desired = next
					if next == Stop {
						stop()
					}
				}
				break
			}
		}
	}
}
