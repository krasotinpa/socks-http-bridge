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

// Serve accepts clients on an already-bound TCP Listener.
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
	return srv.Serve(clientListener{l})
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
	defer remote.Close()
	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	if _, err = io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	copyHalf := func(dst *net.TCPConn, src io.Reader) {
		if _, err := io.Copy(dst, src); err != nil {
			client.Close()
			remote.Close()
			return
		}
		dst.CloseWrite()
	}
	done := make(chan struct{})
	go func() { copyHalf(remote, rw.Reader); close(done) }()
	copyHalf(client.(*clientConn).TCPConn, remote)
	<-done
}
