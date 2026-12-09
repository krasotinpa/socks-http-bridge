package tunneling_test

import (
	"bufio"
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
	tr.Proxy = http.ProxyURL(listener(t, up.Addr().String()))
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
		if err != nil || r.Method != "POST" || r.RequestURI != "/a%2Fb?tag=a;b&lang=ru" || r.Host != "via-upstream.invalid" || string(body) != "forward me" || r.Header.Get("X-Keep") != "yes" {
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
	tr := &http.Transport{Proxy: http.ProxyURL(listener(t, up.Addr().String()))}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: limit}
	req, err := http.NewRequest("POST", "http://via-upstream.invalid/a%2Fb?tag=a;b&lang=ru", strings.NewReader("forward me"))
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

func TestHTTPHalfClosePreservesPendingReply(t *testing.T) {
	received := make(chan struct{})
	release := make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "done" {
			t.Errorf("request body %q, %v", body, err)
			return
		}
		close(received)
		select {
		case <-release:
			fmt.Fprint(w, "delayed origin reply")
		case <-time.After(limit):
			t.Error("origin was not released")
		}
	}))
	defer target.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	up := loopback(t)
	carry(t, up, "via-upstream.invalid", 80, target.Listener.Addr().String(), limit)
	proxy := listener(t, up.Addr().String())
	conn := tcpClient(t, proxy, limit)
	fmt.Fprint(conn, "POST http://via-upstream.invalid/ HTTP/1.1\r\nHost: via-upstream.invalid\r\nContent-Length: 4\r\n\r\ndone")
	await(t, received, "complete POST at origin")
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	// The origin cannot reply yet. A FIN must not cause an early 502.
	reader := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	_, err := reader.Peek(1)
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("premature reply or close after FIN: %v", err)
	}
	conn.SetReadDeadline(time.Now().Add(limit))
	close(release)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 || string(body) != "delayed origin reply" {
		t.Fatalf("delayed reply: %d %q %v", resp.StatusCode, body, err)
	}
}

func assertNoConnection(t *testing.T, trap *net.TCPListener) {
	t.Helper()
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
}

func TestUnavailableTCPUpstream(t *testing.T) {
	// This connected socket owns an ephemeral local port, but does not listen
	// there. Unlike closing a Listener, this leaves no port-reuse race.
	sink := loopback(t)
	reserved, err := net.DialTimeout("tcp", sink.Addr().String(), limit)
	if err != nil {
		t.Fatal(err)
	}
	defer reserved.Close()
	proxy := listener(t, reserved.LocalAddr().String())
	trap := loopback(t)
	addr := trap.Addr().String()
	for _, req := range []string{"CONNECT " + addr + " HTTP/1.1", "GET http://" + addr + "/ HTTP/1.1"} {
		if got := statusFor(t, proxy, req); got != 502 {
			t.Fatalf("%s: status %d, want 502", req, got)
		}
	}
	assertNoConnection(t, trap)
}

func TestResetDuringNegotiationReleasesUpstream(t *testing.T) {
	for _, req := range []string{"CONNECT via-upstream.invalid:443 HTTP/1.1", "GET http://via-upstream.invalid/ HTTP/1.1"} {
		t.Run(req, func(t *testing.T) {
			greeting := make(chan struct{})
			closed := make(chan error, 1)
			up := loopback(t)
			serveOnce(t, up, limit, func(c *net.TCPConn) error {
				if err := expectBytes(c, []byte{5, 1, 0}); err != nil {
					return err
				}
				close(greeting)
				var b [1]byte
				_, err := c.Read(b[:])
				closed <- err
				return nil
			})
			proxy := listener(t, up.Addr().String())
			c := tcpClient(t, proxy, limit)
			fmt.Fprintf(c, "%s\r\nHost: via-upstream.invalid\r\n\r\n", req)
			await(t, greeting, "SOCKS greeting")
			c.SetLinger(0)
			c.Close()
			select {
			case err := <-closed:
				if !errors.Is(err, io.EOF) {
					t.Fatalf("Upstream read: %v, want EOF", err)
				}
			case <-time.After(limit / 2):
				t.Fatal("client reset left SOCKS negotiation pending")
			}
		})
	}
}

func TestConnectHalfCloseBeforeSetupCompletes(t *testing.T) {
	target := loopback(t)
	serveOnce(t, target, limit, func(c *net.TCPConn) error {
		data, err := io.ReadAll(c)
		if err != nil {
			return err
		}
		if len(data) != 0 {
			return fmt.Errorf("unexpected Tunnel payload %q", data)
		}
		_, err = fmt.Fprint(c, "reply after early FIN")
		return err
	})
	up := loopback(t)
	negotiating := make(chan struct{})
	fin := make(chan struct{})
	serveOnce(t, up, limit, func(c *net.TCPConn) error {
		if err := expectBytes(c, []byte{5, 1, 0}); err != nil {
			return err
		}
		if err := readDestination(c, "early.invalid", 443); err != nil {
			return err
		}
		close(negotiating)
		select {
		case <-fin:
		case <-time.After(limit):
			return errors.New("client did not half-close")
		}
		return relayTarget(c, target.Addr().String(), limit)
	})
	proxy := listener(t, up.Addr().String())
	c := tcpClient(t, proxy, limit)
	fmt.Fprint(c, "CONNECT early.invalid:443 HTTP/1.1\r\nHost: early.invalid:443\r\n\r\n")
	await(t, negotiating, "SOCKS request")
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	close(fin)
	reader := bufio.NewReader(c)
	resp, err := http.ReadResponse(reader, &http.Request{Method: "CONNECT"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	body, err := io.ReadAll(reader)
	if err != nil || string(body) != "reply after early FIN" {
		t.Fatalf("reply %q, %v", body, err)
	}
}

func TestAbandonedHTTPRequestReleasesSilentOrigin(t *testing.T) {
	t.Parallel()
	const lifetime = 36 * time.Second
	received := make(chan struct{})
	disconnected := make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(received)
		select {
		case <-r.Context().Done():
			close(disconnected)
		case <-time.After(lifetime):
			t.Error("origin still waiting for canceled request")
		}
	}))
	defer target.Close()
	up := loopback(t)
	carry(t, up, "via-upstream.invalid", 80, target.Listener.Addr().String(), lifetime)
	client := tcpClient(t, listener(t, up.Addr().String()), limit)
	fmt.Fprint(client, "GET http://via-upstream.invalid/ HTTP/1.1\r\nHost: via-upstream.invalid\r\n\r\n")
	await(t, received, "request at silent origin")
	client.Close()
	select {
	case <-disconnected:
	case <-time.After(lifetime - time.Second):
		t.Fatal("abandoned request remained attached to silent origin")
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
	c, reader := openTunnel(t, listener(t, up.Addr().String()), limit)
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
	t.Parallel()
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
	c, reader := openTunnel(t, listener(t, up.Addr().String()), lifetime)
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
			proxy := listener(t, up.Addr().String())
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
				proxy := listener(t, up.Addr().String())
				refuse(t, up, fault, port)
				uri := addr
				if method == "GET" {
					uri = "http://" + addr + "/"
				}
				if got := statusFor(t, proxy, method+" "+uri+" HTTP/1.1"); got != 502 {
					t.Fatalf("status %d, want 502", got)
				}
				laterClient(t, proxy, up)
				assertNoConnection(t, trap)
			})
		}
	}
}
