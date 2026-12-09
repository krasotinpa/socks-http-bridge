package tunneling

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"
)

const setupTimeout = 30 * time.Second

var errDestination = errors.New("invalid SOCKS destination")

// dialUpstream dials only the configured Upstream. The destination is data in
// the SOCKS request, never an address passed to the OS dialer or resolver.
func dialUpstream(ctx context.Context, upstream, dest string) (*net.TCPConn, error) {
	host, portText, err := net.SplitHostPort(dest)
	if err != nil {
		return nil, errDestination
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 || len(host) == 0 || len(host) > 255 {
		return nil, errDestination
	}
	d := net.Dialer{Timeout: setupTimeout}
	conn, err := d.DialContext(ctx, "tcp", upstream)
	if err != nil {
		return nil, err
	}
	c := conn.(*net.TCPConn)
	c.SetDeadline(time.Now().Add(setupTimeout))
	// End an interrupted setup immediately; never leave this callback armed
	// on a successfully established Tunnel.
	stop := context.AfterFunc(ctx, func() { c.Close() })
	err = negotiate(c, host, uint16(port))
	if !stop() {
		err = ctx.Err()
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	c.SetDeadline(time.Time{})
	return c, nil
}

func negotiate(c net.Conn, host string, port uint16) error {
	if _, err := c.Write([]byte{5, 1, 0}); err != nil {
		return err
	}
	var method [2]byte
	if _, err := io.ReadFull(c, method[:]); err != nil {
		return err
	}
	if method != [2]byte{5, 0} {
		return errors.New("Upstream refused no-auth negotiation")
	}
	req := append([]byte{5, 1, 0, 3, byte(len(host))}, host...)
	if _, err := c.Write(binary.BigEndian.AppendUint16(req, port)); err != nil {
		return err
	}
	var head [4]byte
	if _, err := io.ReadFull(c, head[:]); err != nil {
		return err
	}
	if head[0] != 5 || head[1] != 0 || head[2] != 0 {
		return fmt.Errorf("invalid or refused Upstream CONNECT reply: %x", head)
	}
	// Consume the entire bound address and port before delivering Tunnel bytes.
	var size int64
	switch head[3] {
	case 1:
		size = 4
	case 4:
		size = 16
	case 3:
		var n [1]byte
		if _, err := io.ReadFull(c, n[:]); err != nil {
			return err
		}
		size = int64(n[0])
	default:
		return errors.New("unknown SOCKS bound address type")
	}
	_, err := io.CopyN(io.Discard, c, size+2)
	return err
}
