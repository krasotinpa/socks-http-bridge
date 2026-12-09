// Package tunneling carries HTTP clients through the configured SOCKS5 Upstream.
package tunneling

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"strings"
	"time"
)

func forwardError(w http.ResponseWriter, _ *http.Request, err error) {
	status := http.StatusBadGateway
	if errors.Is(err, errDestination) {
		status = http.StatusBadRequest
	}
	http.Error(w, http.StatusText(status), status)
}

// Serve accepts clients on an already-bound TCP Listener. Closing l stops
// forwarding and Serve returns after releasing its accepted connections.
func Serve(l *net.TCPListener, upstream string) error {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			if r.URL.Scheme != "http" || r.URL.Hostname() == "" || r.URL.User != nil || strings.HasSuffix(r.URL.Host, ":") {
				http.Error(w, "Bad Request", http.StatusBadRequest)
				return
			}
			serveHTTP(w, r, upstream)
			return
		}
		serveConnect(w, r, upstream)
	})
	srv := http.Server{
		ConnContext: connectionContext, Handler: handler, DisableGeneralOptionsHandler: true,
		ReadHeaderTimeout: setupTimeout, MaxHeaderBytes: 64 << 10,
	}
	ctx, cancel := context.WithCancel(context.Background())
	clients := &clientListener{TCPListener: l, ctx: ctx}
	err := srv.Serve(clients)
	cancel()
	clients.clients.Wait()
	return err
}

func serveHTTP(w http.ResponseWriter, r *http.Request, upstream string) {
	ctx, cancel := context.WithCancel(clientContext(r))
	defer cancel()
	// A graceful full disconnect looks like CloseWrite until another write.
	// Bound an unanswered request in that case, not an established stream.
	headers := make(chan struct{})
	stop := context.AfterFunc(r.Context(), func() {
		timer := time.NewTimer(setupTimeout)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-headers:
		case <-ctx.Done():
		}
	})
	defer stop()
	proxy := httputil.ReverseProxy{
		ErrorHandler:   forwardError,
		ModifyResponse: func(*http.Response) error { close(headers); return nil },
		// The client's absolute URL already names the origin. ReverseProxy strips
		// hop-by-hop credentials and writes origin-form requests through our dialer.
		Rewrite: func(p *httputil.ProxyRequest) {
			// Routing uses only the validated authority. The origin owns query syntax.
			p.Out.URL.RawQuery = p.In.URL.RawQuery
		},
		Transport: &http.Transport{
			DisableCompression: true,
			DisableKeepAlives:  true,
			// With no connection reuse, this SOCKS negotiation belongs only to this request.
			DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
				conn, err := dialUpstream(ctx, upstream, addr)
				if err != nil {
					return nil, err
				}
				return conn, nil
			},
		},
	}

	proxy.ServeHTTP(w, r.WithContext(ctx))
}

func serveConnect(w http.ResponseWriter, r *http.Request, upstream string) {
	if r.URL.Host != r.RequestURI {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	remote, err := dialUpstream(clientContext(r), upstream, r.RequestURI)
	if err != nil {
		forwardError(w, r, err)
		return
	}
	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		remote.Close()
		return
	}
	defer client.Close() // signals completion after releasing the Upstream
	defer remote.Close()
	// Hijacked CONNECT streams are not owned by http.Server. A client FIN
	// preserves pending replies, but Listener shutdown interrupts both halves.
	stop := context.AfterFunc(clientContext(r), func() { remote.Close() })
	defer stop()
	tcp := client.(*clientConn).TCPConn
	if _, err = io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	copyHalf := func(dst *net.TCPConn, src io.Reader) {
		if _, err := io.Copy(dst, src); err != nil {
			tcp.Close()
			remote.Close()
			return
		}
		dst.CloseWrite()
	}
	done := make(chan struct{})
	go func() { copyHalf(remote, rw.Reader); close(done) }()
	copyHalf(tcp, remote)
	<-done
}
