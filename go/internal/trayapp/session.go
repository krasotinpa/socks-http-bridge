package trayapp

import (
	"context"
	"net"
	"slices"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/applog"
	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
	"github.com/krasotinpa/socks-http-bridge/go/internal/tunneling"
)

// Session runs until Exit cancels ctx. One loop owns Start/Stop, retries and
// snapshots so a stale Probe cannot override a user Stop or restart a Tunnel.
type Session func(ctx context.Context, ticks <-chan time.Time, toggle <-chan struct{}, show func(Status))

func session(cfg config.Config, log *applog.Logger) Session {
	return func(ctx context.Context, ticks <-chan time.Time, toggle <-chan struct{}, show func(Status)) {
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
		active := true
		var previous Status
		for ctx.Err() == nil {
			var s Status
			if active {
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
			select {
			case <-ctx.Done():
				return
			case <-ticks:
			case <-toggle:
				active = !active
				if !active {
					stop()
				}
			}
		}
	}
}
