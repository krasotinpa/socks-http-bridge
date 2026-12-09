package tunneling_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/tunneling"
)

const limit = 5 * time.Second

// Keep any accidental Go DNS query in this test process off the network.
func TestMain(m *testing.M) {
	var queries atomic.Int32
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		queries.Add(1)
		return nil, errors.New("no DNS in Listener tests")
	}}
	code := m.Run()
	if n := queries.Load(); n != 0 {
		fmt.Fprintf(os.Stderr, "unexpected DNS queries: %d\n", n)
		code = 1
	}
	os.Exit(code)
}

func loopback(t *testing.T) *net.TCPListener {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l.(*net.TCPListener)
}

func listener(t *testing.T, upstream string) *url.URL {
	t.Helper()
	l := loopback(t)
	go tunneling.Serve(l, upstream)
	return &url.URL{Scheme: "http", Host: l.Addr().String()}
}

// Each scripted peer handles one real TCP connection. Join it at cleanup so
// a broken handshake or relay can't leak sockets or outlive the assertion.
func serveOnce(t *testing.T, l *net.TCPListener, lifetime time.Duration, handle func(*net.TCPConn) error) {
	t.Helper()
	done := make(chan error, 1)
	l.SetDeadline(time.Now().Add(limit))
	go func() {
		c, err := l.AcceptTCP()
		if err == nil {
			stop := context.AfterFunc(t.Context(), func() { c.Close() })
			defer stop()
			defer c.Close()
			c.SetDeadline(time.Now().Add(lifetime))
			err = handle(c)
		}
		done <- err
	}()
	t.Cleanup(func() {
		l.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// Assert no-auth and the unresolved hostname (ATYP=3) on the wire.
func readDestination(c *net.TCPConn, host string, port uint16) error {
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return err
	}
	request := append([]byte{5, 1, 0, 3, byte(len(host))}, host...)
	return expectBytes(c, binary.BigEndian.AppendUint16(request, port))
}

func carry(t *testing.T, up *net.TCPListener, host string, port uint16, target string, lifetime time.Duration) {
	t.Helper()
	serveOnce(t, up, lifetime, func(c *net.TCPConn) error {
		if err := expectBytes(c, []byte{5, 1, 0}); err != nil {
			return err
		}
		if err := readDestination(c, host, port); err != nil {
			return err
		}
		return relayTarget(c, target, lifetime)
	})
}

func relayTarget(c *net.TCPConn, target string, lifetime time.Duration) error {
	// Route only to the fixture's loopback address, never by name.
	dst, err := net.DialTimeout("tcp", target, limit)
	if err != nil {
		return err
	}
	defer dst.Close()
	dst.SetDeadline(time.Now().Add(lifetime))
	if _, err = c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { io.Copy(dst, c); dst.(*net.TCPConn).CloseWrite(); close(done) }()
	io.Copy(c, dst)
	c.CloseWrite()
	<-done
	return nil
}

func refuse(t *testing.T, up *net.TCPListener, fault string, port uint16) {
	t.Helper()
	serveOnce(t, up, limit, func(c *net.TCPConn) error {
		if err := expectBytes(c, []byte{5, 1, 0}); err != nil {
			return err
		}
		var reply []byte
		switch fault {
		case "no acceptable method":
			reply = []byte{5, 255}
		case "destination unreachable":
			if err := readDestination(c, "localhost", port); err != nil {
				return err
			}
			reply = []byte{5, 4, 0, 1, 127, 0, 0, 1, 0, 0}
		default:
			return fmt.Errorf("unknown Upstream fault: %q", fault)
		}
		if _, err := c.Write(reply); err != nil {
			return err
		}
		var b [1]byte
		n, err := c.Read(b[:])
		var ne net.Error
		if n != 0 || err == nil || (errors.As(err, &ne) && ne.Timeout()) {
			return fmt.Errorf("after refusal: read %d bytes, %v; want connection closed", n, err)
		}
		return nil
	})
}

func await(t *testing.T, signal <-chan struct{}, event string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(limit):
		t.Fatalf("timed out waiting for %s", event)
	}
}

func expectBytes(r io.Reader, want []byte) error {
	got := make([]byte, len(want))
	if _, err := io.ReadFull(r, got); err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("wire bytes %q, want %q", got, want)
	}
	return nil
}

func tcpClient(t *testing.T, proxy *url.URL, lifetime time.Duration) *net.TCPConn {
	t.Helper()
	c, err := net.DialTimeout("tcp", proxy.Host, limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(lifetime))
	return c.(*net.TCPConn)
}

func openTunnel(t *testing.T, proxy *url.URL, lifetime time.Duration) (*net.TCPConn, *bufio.Reader) {
	t.Helper()
	c := tcpClient(t, proxy, lifetime)
	fmt.Fprint(c, "CONNECT via-upstream.invalid:443 HTTP/1.1\r\nHost: via-upstream.invalid:443\r\n\r\n")
	reader := bufio.NewReader(c)
	resp, err := http.ReadResponse(reader, &http.Request{Method: "CONNECT"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	return c, reader
}

func statusFor(t *testing.T, proxy *url.URL, request string) int {
	t.Helper()
	c := tcpClient(t, proxy, limit)
	fmt.Fprint(c, request+"\r\nHost: localhost\r\nConnection: close\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func laterClient(t *testing.T, proxy *url.URL, up *net.TCPListener) {
	t.Helper()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusAccepted) }))
	defer target.Close()
	carry(t, up, "later.invalid", 80, target.Listener.Addr().String(), limit)
	if got := statusFor(t, proxy, "GET http://later.invalid/ HTTP/1.1"); got != 202 {
		t.Fatalf("later client: got %d", got)
	}
}
