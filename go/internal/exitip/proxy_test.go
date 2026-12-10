package exitip

import "testing"

func TestProxyURLMapsWildcardListenerToLoopback(t *testing.T) {
	// Go on Windows happens to accept connect() to an unspecified address, but
	// other clients do not (WinError 10049, #25), so the test never asks the
	// Listener to answer on a wildcard identity.
	for _, tc := range []struct{ listener, want string }{
		{"0.0.0.0:8118", "127.0.0.1:8118"},
		{"[::]:8118", "[::1]:8118"},
		{"127.0.0.1:8118", "127.0.0.1:8118"},
	} {
		proxy, err := proxyURL(tc.listener)
		if err != nil {
			t.Fatalf("proxyURL(%q): %v", tc.listener, err)
		}
		if proxy.Host != tc.want {
			t.Errorf("proxyURL(%q).Host = %q, want %q", tc.listener, proxy.Host, tc.want)
		}
	}
}
