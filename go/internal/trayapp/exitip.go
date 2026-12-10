package trayapp

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/krasotinpa/socks-http-bridge/go/internal/exitip"
)

// ExitIPFetch is the Exit IP Test seam: one bounded request through the given
// serving Listener. Run wires exitip.Fetch; tests substitute a recording fake.
type ExitIPFetch func(ctx context.Context, listener string) (exitip.Result, error)

// fetchExitIP is the production seam: the runtime egress service, once, on
// demand, through the Listener the session found serving.
func fetchExitIP(ctx context.Context, listener string) (exitip.Result, error) {
	return exitip.Fetch(ctx, listener, exitip.URL)
}

const noServingListener = "Exit IP Test: no Listener is serving; start the Bridge first."

// exitIPText is the result popup: absent geography reads "unknown".
func exitIPText(result exitip.Result, err error) string {
	if err != nil {
		return "Exit IP Test failed: " + err.Error()
	}
	or := func(value string) string {
		if value == "" {
			return "unknown"
		}
		return value
	}
	return fmt.Sprintf("Exit IP: %s\nCountry: %s\nCity: %s\nASN/org: %s",
		or(result.IP), or(result.Country), or(result.City), or(result.Org))
}

// exitIP runs the test off the session loop so Probes, menu actions and
// healthy Tunnels keep working; it never writes Config or stops a Listener.
type exitIP struct {
	ctx   context.Context
	fetch ExitIPFetch
	show  func(text string)
	busy  atomic.Bool
}

func (x *exitIP) start(listener string) {
	if listener == "" {
		go x.show(noServingListener)
		return
	}
	if !x.busy.CompareAndSwap(false, true) {
		return // one test at a time, as a second popup would only be noise
	}
	go func() {
		defer x.busy.Store(false)
		result, err := x.fetch(x.ctx, listener)
		if x.ctx.Err() != nil {
			return // Exit: no popup while the process is going away
		}
		x.show(exitIPText(result, err))
	}()
}
