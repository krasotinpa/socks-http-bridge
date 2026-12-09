package tunneling

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
)

// net/http cancels its request context even on an orderly TCP read EOF.
// Track the underlying connection separately: FIN leaves its write side usable,
// whereas a reset, failed write or Close must cancel pending Upstream work.
type clientConn struct {
	*net.TCPConn
	ctx    context.Context
	cancel context.CancelFunc
}

type clientListener struct{ *net.TCPListener }

func (l clientListener) Accept() (net.Conn, error) {
	c, err := l.AcceptTCP()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &clientConn{c, ctx, cancel}, nil
}

func (c *clientConn) Read(p []byte) (int, error) {
	n, err := c.TCPConn.Read(p)
	var ne net.Error
	// Hijack interrupts net/http's background read with a temporary deadline.
	if err != nil && !errors.Is(err, io.EOF) && !(errors.As(err, &ne) && ne.Timeout()) {
		c.cancel()
	}
	return n, err
}

func (c *clientConn) Write(p []byte) (int, error) {
	n, err := c.TCPConn.Write(p)
	if err != nil {
		c.cancel()
	}
	return n, err
}

func (c *clientConn) Close() error { c.cancel(); return c.TCPConn.Close() }

type clientKey struct{}

func connectionContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, clientKey{}, c.(*clientConn).ctx)
}

func clientContext(r *http.Request) context.Context {
	return r.Context().Value(clientKey{}).(context.Context)
}
