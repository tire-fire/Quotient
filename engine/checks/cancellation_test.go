package checks

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/stretchr/testify/require"
)

const fixtureTimeout = 3 * time.Second

func runForTest(t *testing.T, check Runner) Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Duration(check.GetTimeout())*time.Second)
	defer cancel()
	return check.Run(ctx, 1, "01", 1)
}

func startAttempt(ctx context.Context, check Runner) <-chan Result {
	done := make(chan Result, 1)
	go func() { done <- check.Run(ctx, 1, "01", 1) }()
	return done
}

func receive[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(fixtureTimeout):
		t.Fatal("fixture did not complete")
		var zero T
		return zero
	}
}

func fixtureListener(t *testing.T) *net.TCPListener {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func fixtureAccept(t *testing.T, ln *net.TCPListener) *net.TCPConn {
	t.Helper()
	require.NoError(t, ln.SetDeadline(time.Now().Add(fixtureTimeout)))
	conn, err := ln.AcceptTCP()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(fixtureTimeout)))
	return conn
}

func fixtureService(addr net.Addr) Service {
	return Service{Target: "127.0.0.1", Port: addr.(*net.TCPAddr).Port, Timeout: 10}
}

func requireAttemptCanceled(t *testing.T, done <-chan Result, sockets ...net.Conn) {
	t.Helper()
	result := receive(t, done)
	require.False(t, result.Status)
	require.Equal(t, "check canceled", result.Error, result.Debug)
	for _, conn := range sockets {
		_, err := io.Copy(io.Discard, conn)
		if err != nil {
			require.True(t, errors.Is(err, syscall.ECONNRESET), "peer should observe a closed connection, not %v", err)
		}
	}
}

func TestTCPCheckAcceptsBracketedIPv6(t *testing.T) {
	ln, err := net.ListenTCP("tcp6", &net.TCPAddr{IP: net.IPv6loopback})
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer ln.Close()
	check := &Tcp{Service: Service{Target: "[::1]", Port: ln.Addr().(*net.TCPAddr).Port, Timeout: 1}}
	result := runForTest(t, check)
	require.True(t, result.Status, "%s: %s", result.Error, result.Debug)
}

func TestAttemptCancelsVNCHandshake(t *testing.T) {
	ln := fixtureListener(t)
	check := &Vnc{Service: fixtureService(ln.Addr())}
	check.SetTaskCredentials([]TaskCredential{{Username: "alice", Password: "fixture"}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := startAttempt(ctx, check)
	conn := fixtureAccept(t, ln)
	const version = "RFB 003.008\n"
	_, err := io.WriteString(conn, version)
	require.NoError(t, err)
	got, err := bufio.NewReader(conn).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, version, got)
	// Leave the next handshake message pending.
	cancel()
	requireAttemptCanceled(t, done, conn)
}

func TestAttemptCancelsMySQLGreeting(t *testing.T) {
	ln := fixtureListener(t)
	check := &Sql{Service: fixtureService(ln.Addr()), Kind: "mysql"}
	check.SetTaskCredentials([]TaskCredential{{Username: "alice", Password: "fixture"}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := startAttempt(ctx, check)
	conn := fixtureAccept(t, ln)
	// MySQL speaks first; the accepted socket is waiting for its greeting.
	cancel()
	requireAttemptCanceled(t, done, conn)
}

func TestAttemptCancelsMySQLQuery(t *testing.T) {
	ln := fixtureListener(t)
	check := &Sql{
		Service: fixtureService(ln.Addr()),
		Kind:    "mysql",
		Query:   []queryData{{Command: "SELECT 1"}},
	}
	check.SetTaskCredentials([]TaskCredential{{Username: "alice", Password: "fixture"}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := startAttempt(ctx, check)
	conn := fixtureAccept(t, ln)

	const protocol41, secureConnection, pluginAuth = 1 << 9, 1 << 15, 1 << 19
	greeting := []byte("\x0a8.0.36\x00")
	greeting = binary.LittleEndian.AppendUint32(greeting, 1)
	greeting = append(greeting, "abcdefgh\x00"...)
	greeting = binary.LittleEndian.AppendUint16(greeting, protocol41|secureConnection)
	greeting = append(greeting, 45, 2, 0) // character set, server status
	greeting = binary.LittleEndian.AppendUint16(greeting, pluginAuth>>16)
	greeting = append(greeting, 21) // authentication data length including terminator
	greeting = append(greeting, make([]byte, 10)...)
	greeting = append(greeting, "ijklmnopqrst\x00mysql_native_password\x00"...)

	send := func(sequence byte, body []byte) {
		t.Helper()
		_, err := conn.Write(append([]byte{byte(len(body)), 0, 0, sequence}, body...))
		require.NoError(t, err)
	}
	readPacket := func(sequence byte) []byte {
		t.Helper()
		var header [4]byte
		_, err := io.ReadFull(conn, header[:])
		require.NoError(t, err)
		require.Equal(t, sequence, header[3])
		body := make([]byte, int(binary.LittleEndian.Uint32(header[:])&0xffffff))
		_, err = io.ReadFull(conn, body)
		require.NoError(t, err)
		return body
	}

	send(0, greeting)
	readPacket(1)
	ok := []byte{0, 0, 0, 2, 0, 0, 0}
	send(2, ok)
	require.Equal(t, []byte{0x0e}, readPacket(0)) // COM_PING
	send(1, ok)
	require.Equal(t, "\x03SELECT 1", string(readPacket(0))) // COM_QUERY
	cancel()
	requireAttemptCanceled(t, done, conn)
}

func TestAttemptCancelsFTPDataAndControl(t *testing.T) {
	control, data := fixtureListener(t), fixtureListener(t)
	check := &Ftp{Service: fixtureService(control.Addr()), File: []FtpFile{{Name: "demo.txt"}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := startAttempt(ctx, check)
	ctrlConn := fixtureAccept(t, control)
	_, err := io.WriteString(ctrlConn, "220 FTP ready\r\n")
	require.NoError(t, err)
	commands := bufio.NewReader(ctrlConn)
	for _, step := range []struct{ command, reply string }{
		{"USER anonymous", "230 Login successful"},
		{"FEAT", "211 No extensions"},
		{"TYPE I", "200 Binary mode"},
		{"EPSV", fmt.Sprintf("229 Extended passive mode (|||%d|)", data.Addr().(*net.TCPAddr).Port)},
		{"RETR demo.txt", "150 Opening data connection"},
	} {
		line, err := commands.ReadString('\n')
		require.NoError(t, err)
		require.Equal(t, step.command, strings.TrimSpace(line))
		_, err = fmt.Fprintf(ctrlConn, "%s\r\n", step.reply)
		require.NoError(t, err)
	}
	dataConn := fixtureAccept(t, data)
	_, err = io.WriteString(dataConn, "demo file contents\n")
	require.NoError(t, err)
	// The transfer is still open, so neither the data EOF nor the final control reply is available.
	cancel()
	requireAttemptCanceled(t, done, ctrlConn, dataConn)
}

func startIMAPList(t *testing.T, ctx context.Context) (<-chan Result, net.Conn, *bufio.Reader, string) {
	t.Helper()
	ln := fixtureListener(t)
	check := &Imap{Service: fixtureService(ln.Addr())}
	check.CredLists = []string{"imap"}
	check.SetTaskCredentials([]TaskCredential{{Username: "alice", Password: "fixture", Credlist: "imap"}})
	done := startAttempt(ctx, check)
	conn := fixtureAccept(t, ln)
	_, err := io.WriteString(conn, "* OK [CAPABILITY IMAP4rev1] ready\r\n")
	require.NoError(t, err)
	commands := bufio.NewReader(conn)
	line, err := commands.ReadString('\n')
	require.NoError(t, err)
	tag, command, _ := strings.Cut(line, " ")
	require.True(t, strings.HasPrefix(command, "LOGIN "), command)
	_, err = fmt.Fprintf(conn, "%s OK [CAPABILITY IMAP4rev1] logged in\r\n", tag)
	require.NoError(t, err)
	line, err = commands.ReadString('\n')
	require.NoError(t, err)
	tag, command, _ = strings.Cut(line, " ")
	require.True(t, strings.HasPrefix(command, "LIST "), command)
	for i := range 32 {
		_, err = fmt.Fprintf(conn, "* LIST () \"/\" \"demo%d\"\r\n", i)
		require.NoError(t, err)
	}
	return done, conn, commands, tag
}

func TestAttemptCancelsIMAPList(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, conn, _, _ := startIMAPList(t, ctx)
	// The command is still awaiting its tagged completion.
	cancel()
	requireAttemptCanceled(t, done, conn)
}

func TestIMAPCheckDrainsAllMailboxes(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done, conn, _, tag := startIMAPList(t, ctx)
	_, err := fmt.Fprintf(conn, "%s OK LIST completed\r\n", tag)
	require.NoError(t, err)
	// The scored operation succeeded without depending on a logout reply.
	result := receive(t, done)
	require.True(t, result.Status, "%s: %s", result.Error, result.Debug)
}

func TestAttemptCancelsHTTPBodyReads(t *testing.T) {
	for _, protocol := range []string{"Web", "WinRM"} {
		t.Run(protocol, func(t *testing.T) {
			started, stopped := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(stopped)
				if protocol == "WinRM" {
					_, _ = io.Copy(io.Discard, r.Body)
					w.Header().Set("Content-Type", "application/soap+xml")
				}
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				close(started)
				select {
				case <-r.Context().Done():
				case <-time.After(2 * fixtureTimeout):
				}
			}))
			defer server.Close()
			defer server.CloseClientConnections()

			service := fixtureService(server.Listener.Addr())
			var check Runner
			if protocol == "WinRM" {
				check = &WinRM{Service: service}
				check.SetTaskCredentials([]TaskCredential{{Username: "alice", Password: "fixture"}})
			} else {
				check = &Web{Service: service, Scheme: "http", Url: []urlData{{Path: "/"}}}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := startAttempt(ctx, check)
			receive(t, started)
			cancel()
			requireAttemptCanceled(t, done)
			receive(t, stopped)
		})
	}
}

func TestAttemptCancelsCustomProcessGroup(t *testing.T) {
	ln := fixtureListener(t)
	name := fmt.Sprintf("cancel-contract-%d", os.Getpid())
	command := "CHECK_FIXTURE_ADDR=" + shellescape.Quote(ln.Addr().String()) + " " + shellescape.Quote(os.Args[0]) + " -test.run=^TestCustomProcessFixture$ & wait"
	check := &Custom{Service: Service{Name: name, Timeout: 10}, Command: command}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := startAttempt(ctx, check)
	conn := fixtureAccept(t, ln)
	pattern := fmt.Sprintf("/tmp/custom-check-1-1-%s-*", name)
	files, err := filepath.Glob(pattern)
	require.NoError(t, err)
	require.Len(t, files, 1, "fixture should be running with its output file open")
	cancel()
	requireAttemptCanceled(t, done, conn)
	_, err = os.Stat(files[0])
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestCustomProcessFixture(t *testing.T) {
	addr := os.Getenv("CHECK_FIXTURE_ADDR")
	if addr == "" {
		return
	}
	conn, err := net.DialTimeout("tcp", addr, fixtureTimeout)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*fixtureTimeout)))
	_, err = io.Copy(io.Discard, conn)
	require.NoError(t, err)
}
