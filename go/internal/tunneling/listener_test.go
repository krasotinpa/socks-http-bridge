package tunneling_test

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPSClientThroughConnect(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "tunneled TLS reply") }))
	defer target.Close()
	up := loopback(t)
	carry(t, up, "via-upstream.invalid", 8443, target.Listener.Addr().String(), limit)
	tr := target.Client().Transport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(listener(t, up))
	tr.DisableKeepAlives = true
	// Trust the fixture certificate under its loopback identity, not the SOCKS name.
	tr.TLSClientConfig.ServerName = "127.0.0.1"
	client := &http.Client{Transport: tr, Timeout: limit}
	resp, err := client.Get("https://via-upstream.invalid:8443/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "tunneled TLS reply" {
		t.Fatalf("reply %q, %v", body, err)
	}
}

func TestAbsoluteFormThroughUpstream(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Method != "POST" || r.RequestURI != "/a%2Fb?q=1" || r.Host != "via-upstream.invalid" || string(body) != "forward me" || r.Header.Get("X-Keep") != "yes" {
			t.Errorf("unexpected origin request: %s %s %s %q %v %v", r.Method, r.RequestURI, r.Host, body, r.Header, err)
		}
		for _, h := range []string{"Proxy-Connection", "Proxy-Authorization", "Proxy-Authenticate"} {
			if r.Header.Get(h) != "" {
				t.Errorf("origin received %s", h)
			}
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, "origin reply")
	}))
	defer target.Close()
	up := loopback(t)
	carry(t, up, "via-upstream.invalid", 80, target.Listener.Addr().String(), limit)
	tr := &http.Transport{Proxy: http.ProxyURL(listener(t, up))}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: limit}
	req, err := http.NewRequest("POST", "http://via-upstream.invalid/a%2Fb?q=1", strings.NewReader("forward me"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Keep", "yes")
	for _, h := range []string{"Proxy-Connection", "Proxy-Authorization", "Proxy-Authenticate"} {
		req.Header.Set(h, "hop-only")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 201 || string(body) != "origin reply" {
		t.Fatalf("reply %s %q, %v", resp.Status, body, err)
	}
}

func TestHalfClosePreservesDelayedReply(t *testing.T) {
	target := loopback(t)
	serveOnce(t, target, limit, func(c *net.TCPConn) error {
		body, err := io.ReadAll(c)
		if err != nil {
			return err
		}
		time.Sleep(50 * time.Millisecond)
		fmt.Fprintf(c, "after EOF: %s", body)
		return c.CloseWrite()
	})
	up := loopback(t)
	carry(t, up, "via-upstream.invalid", 443, target.Addr().String(), limit)
	c, reader := openTunnel(t, listener(t, up), limit)
	fmt.Fprint(c, "last bytes")
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	if err != nil || string(body) != "after EOF: last bytes" {
		t.Fatalf("reply after half-close: %q, %v", body, err)
	}
}

func TestTunnelSurvivesIdleBeyondSetupDeadline(t *testing.T) {
	// Idle past the 30s header and SOCKS setup deadlines, as in the Python seam test.
	const idle = 31 * time.Second
	const lifetime = idle + limit
	target := loopback(t)
	serveOnce(t, target, lifetime, func(c *net.TCPConn) error {
		time.Sleep(idle)
		fmt.Fprint(c, "wake")
		if err := expectBytes(c, []byte("ping")); err != nil {
			return err
		}
		_, err := fmt.Fprint(c, "pong")
		return err
	})
	up := loopback(t)
	carry(t, up, "via-upstream.invalid", 443, target.Addr().String(), lifetime)
	c, reader := openTunnel(t, listener(t, up), lifetime)
	if err := expectBytes(reader, []byte("wake")); err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(c, "ping")
	if err := expectBytes(reader, []byte("pong")); err != nil {
		t.Fatal(err)
	}
}

func TestInvalidRequestsFailBeforeReachingUpstream(t *testing.T) {
	for _, req := range []string{
		"broken", "GET /origin HTTP/1.1", "GET ftp://localhost/file HTTP/1.1",
		"CONNECT localhost:0 HTTP/1.1", "CONNECT no-port.invalid HTTP/1.1", "OPTIONS * HTTP/1.1",
	} {
		t.Run(req, func(t *testing.T) {
			up := loopback(t)
			proxy := listener(t, up)
			if got := statusFor(t, proxy, req); got != 400 {
				t.Fatalf("status %d, want 400", got)
			}
			laterClient(t, proxy, up)
		})
	}
}

func TestUpstreamRefusalDoesNotBypassUpstreamOrBreakNextClient(t *testing.T) {
	for _, method := range []string{"CONNECT", "GET"} {
		for _, fault := range []string{"no acceptable method", "destination unreachable"} {
			t.Run(method+"/"+fault, func(t *testing.T) {
				// localhost is directly reachable; the trap must see no connection even
				// though the client's requested port really has a listening destination.
				trap := loopback(t)
				port := uint16(trap.Addr().(*net.TCPAddr).Port)
				addr := fmt.Sprintf("localhost:%d", port)
				up := loopback(t)
				proxy := listener(t, up)
				refuse(t, up, fault, port)
				uri := addr
				if method == "GET" {
					uri = "http://" + addr + "/"
				}
				if got := statusFor(t, proxy, method+" "+uri+" HTTP/1.1"); got != 502 {
					t.Fatalf("status %d, want 502", got)
				}
				laterClient(t, proxy, up)
				trap.SetDeadline(time.Now().Add(50 * time.Millisecond))
				c, err := trap.Accept()
				if err == nil {
					c.Close()
					t.Fatal("direct fallback reached the target")
				}
				var ne net.Error
				if !errors.As(err, &ne) || !ne.Timeout() {
					t.Fatal(err)
				}
			})
		}
	}
}
