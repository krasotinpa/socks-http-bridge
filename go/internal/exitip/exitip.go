// Package exitip is the Exit IP Test: one user-initiated, bounded request
// through a serving HTTP Listener, so the reported IP is the egress the
// Bridge actually provides. Nothing here reads Config or touches the tray.
package exitip

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/config"
)

const (
	// URL is the runtime egress service: ipinfo's JSON endpoint answers with
	// the exit ip plus country, city and org in one response. Same service and
	// path split as the Python edition's default test_url.
	URL = "https://ipinfo.io/json"
	// Timeout bounds the whole request; the response body is bounded too.
	Timeout = 10 * time.Second
	maxBody = 64 << 10
)

// Result is what the egress service reported; geography may be absent.
type Result struct {
	IP      string
	Country string
	City    string
	Org     string
}

// Fetch runs one Exit IP Test through the Listener at listener, used as an
// HTTP proxy: the request takes the Tunneling path over the configured
// Upstream and is never dialled directly. A wildcard bind address is mapped to
// loopback for this self-connect only (#25).
func Fetch(ctx context.Context, listener, target string) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	proxy, err := proxyURL(listener)
	if err != nil {
		return Result{}, fmt.Errorf("Listener %s is not a usable proxy address: %w", listener, err)
	}
	fail := func(err error) (Result, error) {
		return Result{}, fmt.Errorf("request to %s through Listener %s failed: %w", target, listener, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Result{}, fmt.Errorf("%q is not a usable Exit IP Test URL: %w", target, err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("timed out after %s", Timeout)
		}
		return fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("HTTP %s", resp.Status))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fail(err)
	}
	if len(body) > maxBody {
		return fail(fmt.Errorf("response exceeds %d bytes", maxBody))
	}
	result, err := parse(body)
	if err != nil {
		return fail(err)
	}
	return result, nil
}

// proxyURL is the Listener as the HTTP proxy this test goes through. A
// wildcard bind address becomes loopback for the self-connect only; the
// Listener keeps binding what Config says (#25).
func proxyURL(listener string) (*url.URL, error) {
	return url.Parse("http://" + config.ConnectAddress(listener))
}

func parse(body []byte) (Result, error) {
	var payload struct {
		IP      string `json:"ip"`
		Country string `json:"country"`
		City    string `json:"city"`
		Org     string `json:"org"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Result{}, errors.New("response is not ipinfo-style JSON")
	}
	if _, err := netip.ParseAddr(payload.IP); err != nil {
		return Result{}, errors.New("response carries no valid IP address")
	}
	return Result{IP: payload.IP, Country: payload.Country, City: payload.City, Org: payload.Org}, nil
}
