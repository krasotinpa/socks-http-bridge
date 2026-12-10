package exitip_test

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/exitip"
	"github.com/krasotinpa/socks-http-bridge/go/internal/tunneling"
)

const limit = 5 * time.Second

// Keep any accidental name resolution in this test process off the network:
// every fixture reaches its target through the controlled Upstream.
func TestMain(m *testing.M) {
	var queries atomic.Int32
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		queries.Add(1)
		return nil, errors.New("no DNS in Exit IP Test fixtures")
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

// bridgeListener is a real Bridge Listener serving on loopback.
func bridgeListener(t *testing.T, upstream string) *net.TCPListener {
	t.Helper()
	l := loopback(t)
	go tunneling.Serve(l, upstream)
	return l
}

// socks is a controlled SOCKS5 Upstream: it records every requested
// destination and relays it to one local target, or refuses it.
type socks struct {
	addr   string
	target string
	refuse bool
	mu     sync.Mutex
	dest   []string
}

func (s *socks) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.dest...)
}

func startSocks(t *testing.T, target string, refuse bool) *socks {
	t.Helper()
	l := loopback(t)
	s := &socks{addr: l.Addr().String(), target: target, refuse: refuse}
	var peers sync.WaitGroup
	t.Cleanup(func() { l.Close(); peers.Wait() })
	peers.Go(func() {
		for {
			c, err := l.AcceptTCP()
			if err != nil {
				return
			}
			peers.Go(func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(limit))
				s.serve(c)
			})
		}
	})
	return s
}

func (s *socks) serve(c *net.TCPConn) {
	var greeting [2]byte
	if _, err := io.ReadFull(c, greeting[:]); err != nil {
		return
	}
	if _, err := io.ReadFull(c, make([]byte, greeting[1])); err != nil {
		return
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return
	}
	var request [4]byte
	if _, err := io.ReadFull(c, request[:]); err != nil {
		return
	}
	if request[3] != 3 { // the Bridge always sends the destination as a name
		return
	}
	var size [1]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return
	}
	host := make([]byte, size[0])
	if _, err := io.ReadFull(c, host); err != nil {
		return
	}
	var port [2]byte
	if _, err := io.ReadFull(c, port[:]); err != nil {
		return
	}
	s.mu.Lock()
	s.dest = append(s.dest, net.JoinHostPort(string(host), strconv.Itoa(int(binary.BigEndian.Uint16(port[:])))))
	s.mu.Unlock()
	if s.refuse {
		c.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0}) // destination unreachable
		return
	}
	dst, err := net.DialTimeout("tcp", s.target, limit)
	if err != nil {
		c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer dst.Close()
	if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
		return
	}
	done := make(chan struct{})
	go func() { io.Copy(dst, c); dst.(*net.TCPConn).CloseWrite(); close(done) }()
	io.Copy(c, dst)
	c.CloseWrite()
	<-done
}

const ipinfoJSON = `{"ip":"203.0.113.9","city":"Helsinki","country":"FI","org":"Example VPN AS64500"}`

func TestFetchThroughListenerReportsTheEgressItSees(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "egress.invalid" || r.URL.Path != "/json" {
			t.Errorf("origin saw %s %s", r.Host, r.URL.Path)
		}
		fmt.Fprint(w, ipinfoJSON)
	}))
	defer target.Close()
	up := startSocks(t, target.Listener.Addr().String(), false)
	proxy := bridgeListener(t, up.addr)

	result, err := exitip.Fetch(t.Context(), proxy.Addr().String(), "http://egress.invalid/json")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	want := exitip.Result{IP: "203.0.113.9", City: "Helsinki", Country: "FI", Org: "Example VPN AS64500"}
	if result != want {
		t.Fatalf("result = %+v, want %+v", result, want)
	}
	if got := up.seen(); len(got) != 1 || got[0] != "egress.invalid:80" {
		t.Fatalf("Upstream destinations = %v, want [egress.invalid:80]", got)
	}
}

func TestFetchThroughWildcardBoundListener(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, ipinfoJSON)
	}))
	defer target.Close()
	up := startSocks(t, target.Listener.Addr().String(), false)
	l, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go tunneling.Serve(l.(*net.TCPListener), up.addr)
	// A Listener may legitimately be bound to a wildcard address; the test must
	// still travel through it instead of refusing the address (#25). The
	// wildcard-to-loopback mapping itself is pinned by TestProxyURLMapsWildcardListenerToLoopback.
	if _, err := exitip.Fetch(t.Context(), l.Addr().String(), "http://egress.invalid/json"); err != nil {
		t.Fatalf("Fetch through %s: %v", l.Addr(), err)
	}
	if got := up.seen(); len(got) != 1 || got[0] != "egress.invalid:80" {
		t.Fatalf("Upstream destinations = %v, want one request", got)
	}
}

func TestFetchRejectsUnusableResponses(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"not JSON", "<html>blocked</html>", "not ipinfo-style JSON"},
		{"no IP", `{"country":"FI"}`, "no valid IP address"},
		{"bad IP", `{"ip":"not-an-address"}`, "no valid IP address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			defer target.Close()
			up := startSocks(t, target.Listener.Addr().String(), false)
			proxy := bridgeListener(t, up.addr)

			_, err := exitip.Fetch(t.Context(), proxy.Addr().String(), "http://egress.invalid/json")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestFetchRejectsOversizedResponse(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, strings.Repeat("x", 65<<10))
	}))
	defer target.Close()
	up := startSocks(t, target.Listener.Addr().String(), false)
	proxy := bridgeListener(t, up.addr)

	_, err := exitip.Fetch(t.Context(), proxy.Addr().String(), "http://egress.invalid/json")
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("err = %v, want an oversized-response error", err)
	}
}

func TestFetchFailureNeverFallsBackToDirect(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, ipinfoJSON)
	}))
	defer target.Close()
	up := startSocks(t, "", true) // every CONNECT is refused
	proxy := bridgeListener(t, up.addr)

	// The request names the reachable loopback target itself: a direct attempt
	// would succeed, so only the refusal can make this fail.
	_, err := exitip.Fetch(t.Context(), proxy.Addr().String(), "http://"+target.Listener.Addr().String()+"/json")
	if err == nil {
		t.Fatal("Fetch succeeded while the Upstream refused the destination")
	}
	if hits.Load() != 0 {
		t.Fatalf("target saw %d direct requests; the test must not bypass the Upstream", hits.Load())
	}
	if !strings.Contains(err.Error(), "failed") || !strings.Contains(err.Error(), proxy.Addr().String()) {
		t.Fatalf("err = %v, want a readable failure naming the Listener", err)
	}
}
