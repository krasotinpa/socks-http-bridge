package tunneling

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
)

// net/http cancels its request context even on an orderly TCP read EOF.
// Track the underlying connection separately: FIN leaves its write side usable,
// whereas a reset, failed write or Close must cancel pending Upstream work.
type clientConn struct {
	*net.TCPConn
	ctx     context.Context
	cancel  context.CancelFunc
	release func()
}

type clientListener struct {
	*net.TCPListener
	ctx     context.Context
	clients sync.WaitGroup
}

func (l *clientListener) Accept() (net.Conn, error) {
	c, err := l.AcceptTCP()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(l.ctx)
	// Stop interrupts idle HTTP reads as well as requests negotiating SOCKS.
	stop := context.AfterFunc(l.ctx, func() { c.Close() })
	l.clients.Add(1)
	return &clientConn{c, ctx, cancel, sync.OnceFunc(func() { stop(); l.clients.Done() })}, nil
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

func (c *clientConn) Close() error {
	c.cancel()
	err := c.TCPConn.Close()
	c.release()
	return err
}

type clientKey struct{}

func connectionContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, clientKey{}, c.(*clientConn).ctx)
}

func clientContext(r *http.Request) context.Context {
	return r.Context().Value(clientKey{}).(context.Context)
}
