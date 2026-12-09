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
	forward := httputil.ReverseProxy{
		ErrorHandler: forwardError,
		// The client's absolute URL already names the origin. ReverseProxy strips
		// hop-by-hop credentials and writes origin-form requests through our dialer.
		Rewrite: func(*httputil.ProxyRequest) {},
		Transport: &http.Transport{
			DisableCompression: true,
			DisableKeepAlives:  true,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				conn, err := dialUpstream(ctx, upstream, addr)
				if err != nil {
					return nil, err
				}
				return conn, nil
			},
		},
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			if r.URL.Scheme != "http" || r.URL.Hostname() == "" || r.URL.User != nil || strings.HasSuffix(r.URL.Host, ":") {
				http.Error(w, "Bad Request", http.StatusBadRequest)
				return
			}
			forward.ServeHTTP(w, r)
			return
		}
		serveConnect(w, r, upstream)
	})
	srv := http.Server{Handler: handler, DisableGeneralOptionsHandler: true, ReadHeaderTimeout: setupTimeout, MaxHeaderBytes: 64 << 10}
	return srv.Serve(l)
}

func serveConnect(w http.ResponseWriter, r *http.Request, upstream string) {
	if r.URL.Host != r.RequestURI {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	remote, err := dialUpstream(r.Context(), upstream, r.RequestURI)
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
	copyHalf(client.(*net.TCPConn), remote)
	<-done
}
