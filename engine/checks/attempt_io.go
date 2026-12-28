package checks

import (
	"context"
	"crypto/tls"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Call the returned stop function once; it waits for an interrupt that already started.
func interruptOnCancel(ctx context.Context, interrupt func()) func() {
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		interrupt()
	})
	return func() {
		if !stop() {
			<-done
		}
	}
}

// attemptConn keeps an absolute deadline even when a protocol library resets its own.
type attemptConn struct {
	net.Conn
	deadline  time.Time
	stop      func()
	stopOnce  sync.Once
	closeOnce sync.Once
	closeErr  error
}

func (c *attemptConn) limit(deadline time.Time) time.Time {
	if !c.deadline.IsZero() && (deadline.IsZero() || c.deadline.Before(deadline)) {
		return c.deadline
	}
	return deadline
}

func (c *attemptConn) SetDeadline(t time.Time) error      { return c.Conn.SetDeadline(c.limit(t)) }
func (c *attemptConn) SetReadDeadline(t time.Time) error  { return c.Conn.SetReadDeadline(c.limit(t)) }
func (c *attemptConn) SetWriteDeadline(t time.Time) error { return c.Conn.SetWriteDeadline(c.limit(t)) }

func (c *attemptConn) SyscallConn() (syscall.RawConn, error) {
	return c.Conn.(syscall.Conn).SyscallConn()
}

func (c *attemptConn) closeSocket() {
	c.closeOnce.Do(func() { c.closeErr = c.Conn.Close() })
}

func (c *attemptConn) Close() error {
	c.stopOnce.Do(c.stop)
	c.closeSocket()
	return c.closeErr
}

func checkAddress(host string, port int) string {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func dialAttempt(ctx context.Context, network, address string) (net.Conn, error) {
	return dialBound(ctx, ctx, network, address)
}

func dialBound(ctx, lifetime context.Context, network, address string) (net.Conn, error) {
	if err := lifetime.Err(); err != nil {
		return nil, err
	}
	deadline, _ := lifetime.Deadline()
	dialer := net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, err
	}
	bound := &attemptConn{Conn: conn, deadline: deadline}
	bound.stop = interruptOnCancel(lifetime, bound.closeSocket)
	return bound, nil
}

func dialTLSAttempt(ctx context.Context, address string, config *tls.Config) (net.Conn, error) {
	conn, err := dialAttempt(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	tlsConn := tls.Client(conn, config)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return tlsConn, nil
}

type dialFunc func(network, address string) (net.Conn, error)

func (f dialFunc) Dial(network, address string) (net.Conn, error) { return f(network, address) }
