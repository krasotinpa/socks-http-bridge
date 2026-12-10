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

// exitIPTitle labels the result popup and its ShowError fallback.
const exitIPTitle = "Exit IP Test"

const noServingListener = "Exit IP Test: no Listener is serving; start the Bridge or fix the failed Listener."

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

// start runs one test off the session loop: a single flight, held until the
// popup is dismissed, so repeated clicks never stack modal windows and neither
// branch reports once the session is gone.
func (x *exitIP) start(listener string) {
	if !x.busy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer x.busy.Store(false) // released when the popup returns
		if x.ctx.Err() != nil {
			return // Exit: no request and no popup while going away
		}
		text := noServingListener
		if listener != "" {
			result, err := x.fetch(x.ctx, listener)
			if x.ctx.Err() != nil {
				return
			}
			text = exitIPText(result, err)
		}
		x.show(text)
	}()
}
