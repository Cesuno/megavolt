package proxy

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

const (
	socks5Version      = 0x05
	socks5AuthNone     = 0x00
	socks5AuthUserPass = 0x02
	socks5AuthNoAccept = 0xff

	socks5CmdConnect = 0x01

	socks5AtypIPv4   = 0x01
	socks5AtypDomain = 0x03
	socks5AtypIPv6   = 0x04
)

// SOCKS5Dialer implements RFC 1928 & RFC 1929 SOCKS5 client dialing with zero external dependencies.
type SOCKS5Dialer struct {
	ProxyAddr string
	Username  string
	Password  string
	Timeout   time.Duration
}

// DialContext establishes a TCP connection to addr through the configured SOCKS5 proxy.
func (d *SOCKS5Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("socks5: unsupported network %q", network)
	}

	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("socks5: invalid target %q: %w", addr, err)
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return nil, fmt.Errorf("socks5: invalid port %q", portStr)
	}

	dialTimeout := d.Timeout
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	netDialer := net.Dialer{Timeout: dialTimeout}
	conn, err := netDialer.DialContext(ctx, "tcp", d.ProxyAddr)
	if err != nil {
		return nil, fmt.Errorf("socks5 connect proxy %s: %w", d.ProxyAddr, err)
	}

	cleanup := true
	defer func() {
		if cleanup {
			_ = conn.Close()
		}
	}()

	deadline := time.Now().Add(dialTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}

	if err := d.handshake(conn, host, uint16(portNum)); err != nil {
		return nil, err
	}

	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}

	cleanup = false
	return conn, nil
}

func (d *SOCKS5Dialer) handshake(conn net.Conn, host string, port uint16) error {
	hasAuth := d.Username != "" || d.Password != ""
	var greeting []byte
	if hasAuth {
		greeting = []byte{socks5Version, 2, socks5AuthNone, socks5AuthUserPass}
	} else {
		greeting = []byte{socks5Version, 1, socks5AuthNone}
	}
	if _, err := conn.Write(greeting); err != nil {
		return fmt.Errorf("socks5 greeting write: %w", err)
	}

	var methodResp [2]byte
	if _, err := io.ReadFull(conn, methodResp[:]); err != nil {
		return fmt.Errorf("socks5 method read: %w", err)
	}
	if methodResp[0] != socks5Version {
		return fmt.Errorf("socks5 unexpected version %d", methodResp[0])
	}

	switch methodResp[1] {
	case socks5AuthNone:
		// OK
	case socks5AuthUserPass:
		if !hasAuth {
			return errors.New("socks5 proxy requires authentication")
		}
		if len(d.Username) > 255 || len(d.Password) > 255 {
			return errors.New("socks5 credentials exceed 255 bytes")
		}
		authReq := make([]byte, 0, 3+len(d.Username)+len(d.Password))
		authReq = append(authReq, 0x01, byte(len(d.Username)))
		authReq = append(authReq, d.Username...)
		authReq = append(authReq, byte(len(d.Password)))
		authReq = append(authReq, d.Password...)
		if _, err := conn.Write(authReq); err != nil {
			return fmt.Errorf("socks5 auth write: %w", err)
		}
		var authResp [2]byte
		if _, err := io.ReadFull(conn, authResp[:]); err != nil {
			return fmt.Errorf("socks5 auth read: %w", err)
		}
		if authResp[1] != 0x00 {
			return fmt.Errorf("socks5 auth failed (status %d)", authResp[1])
		}
	case socks5AuthNoAccept:
		return errors.New("socks5 no acceptable authentication method")
	default:
		return fmt.Errorf("socks5 unsupported auth method %d", methodResp[1])
	}

	req := make([]byte, 0, 7+len(host))
	req = append(req, socks5Version, socks5CmdConnect, 0x00)
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			req = append(req, socks5AtypIPv4)
			req = append(req, v4...)
		} else {
			req = append(req, socks5AtypIPv6)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) == 0 || len(host) > 255 {
			return fmt.Errorf("socks5 invalid domain length %d", len(host))
		}
		req = append(req, socks5AtypDomain, byte(len(host)))
		req = append(req, host...)
	}
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], port)
	req = append(req, portBuf[:]...)

	if _, err := conn.Write(req); err != nil {
		return fmt.Errorf("socks5 connect write: %w", err)
	}

	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return fmt.Errorf("socks5 reply header read: %w", err)
	}
	if hdr[0] != socks5Version {
		return fmt.Errorf("socks5 reply unexpected version %d", hdr[0])
	}
	if hdr[1] != 0x00 {
		return fmt.Errorf("socks5 connect rejected (REP=0x%02x)", hdr[1])
	}

	var addrLen int
	switch hdr[3] {
	case socks5AtypIPv4:
		addrLen = 4
	case socks5AtypIPv6:
		addrLen = 16
	case socks5AtypDomain:
		var lb [1]byte
		if _, err := io.ReadFull(conn, lb[:]); err != nil {
			return fmt.Errorf("socks5 reply domain len read: %w", err)
		}
		addrLen = int(lb[0])
	default:
		return fmt.Errorf("socks5 reply unknown ATYP %d", hdr[3])
	}
	discard := make([]byte, addrLen+2)
	if _, err := io.ReadFull(conn, discard); err != nil {
		return fmt.Errorf("socks5 reply addr read: %w", err)
	}
	return nil
}
