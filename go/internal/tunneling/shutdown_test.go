package tunneling_test

import (
	"errors"
	"io"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/krasotinpa/socks-http-bridge/go/internal/tunneling"
)

func TestClosingListenerReleasesHalfClosedTunnelAndIdleClient(t *testing.T) {
	l, up := loopback(t), loopback(t)
	done := make(chan struct{})
	go func() { tunneling.Serve(l, up.Addr().String()); close(done) }()
	proxy := &url.URL{Scheme: "http", Host: l.Addr().String()}
	idle := tcpClient(t, proxy, limit)
	// The Upstream has consumed the client's FIN but deliberately never replies.
	// Closing just the listening socket or client read side would strand this Tunnel.
	fin := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	serveOnce(t, up, limit, func(c *net.TCPConn) error {
		if err := expectBytes(c, []byte{5, 1, 0}); err != nil {
			return err
		}
		if err := readDestination(c, "via-upstream.invalid", 443); err != nil {
			return err
		}
		if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, c); err != nil {
			return err
		}
		close(fin)
		<-release
		return nil
	})
	client, r := openTunnel(t, proxy, limit)
	if err := client.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	await(t, fin, "FIN at Upstream")
	l.Close()
	await(t, done, "Listener shutdown")
	for _, reader := range []io.Reader{r, idle} {
		var b [1]byte
		client.SetReadDeadline(time.Now().Add(time.Second))
		idle.SetReadDeadline(time.Now().Add(time.Second))
		n, err := reader.Read(b[:])
		var ne net.Error
		if n != 0 || err == nil || errors.As(err, &ne) && ne.Timeout() {
			t.Fatalf("after Stop: read %d, %v; want closed", n, err)
		}
	}
}
