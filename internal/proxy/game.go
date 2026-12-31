package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

const (
	alpnHTTP1 = "http/1.1"

	// clientTimeout limits the handshake, the wait for the next request, and each read and
	// write of the game.
	clientTimeout = 30 * time.Second
	// drainTimeout is how long the client can finish its data after the last answer.
	drainTimeout = time.Second
)

// GameConfig is what the server for the game needs. Every field is necessary. Do not
// change the values after the start.
type GameConfig struct {
	// Listener accepts plain TCP connections. After a successful start the server owns it.
	Listener net.Listener
	// Certificate is valid for the game hosts, and has its key.
	Certificate tls.Certificate
	Expedition  core.Expedition
	Upstream    Upstream
	Console     Console
}

func (c *GameConfig) check() error {
	switch {
	case c.Listener == nil:
		return errors.New("proxy: the game server has no listener")
	case len(c.Certificate.Certificate) == 0 || c.Certificate.PrivateKey == nil:
		return errors.New("proxy: the game server has no certificate")
	case len(c.Expedition.Body) == 0:
		return errors.New("proxy: the game server has no expedition")
	case c.Console == nil:
		return errors.New("proxy: the game server has no console")
	}
	for _, host := range core.GameHosts() {
		if !c.Upstream.Addresses[host].IsValid() {
			return fmt.Errorf("proxy: there is no address for %s", host)
		}
	}
	return nil
}

// game answers the requests of the game.
type game struct {
	tls        *tls.Config
	expedition core.Expedition
	upstream   Upstream
	console    Console
}

// StartGame serves the game until Stop or the end of ctx. After an error the listener
// still belongs to the caller.
func StartGame(ctx context.Context, config GameConfig) (*Server, error) {
	if err := config.check(); err != nil {
		return nil, err
	}
	g := &game{
		tls:        serverTLS(config.Certificate),
		expedition: config.Expedition,
		upstream:   config.Upstream,
		console:    config.Console,
	}
	g.upstream.Timeouts = config.Upstream.Timeouts.withDefaults()
	return start(ctx, config.Listener, config.Console, g.serve), nil
}

// namedConn carries the server name out of the handshake. hello is false when the client
// sent no complete greeting.
type namedConn struct {
	net.Conn

	hello bool
	name  string
}

func (c *namedConn) isKnown() bool { return slices.Contains(core.GameHosts(), c.name) }

// serverTLS returns settings that fail a handshake for any other server name.
func serverTLS(certificate tls.Certificate) *tls.Config {
	// Without a certificate crypto/tls sends the alert "unrecognized name". A resumed
	// session needs no certificate, so this one also has no sessions.
	refuse := &tls.Config{MinVersion: tls.VersionTLS12, SessionTicketsDisabled: true}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{alpnHTTP1},
		Certificates: []tls.Certificate{certificate},
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			conn, ok := hello.Conn.(*namedConn)
			if !ok {
				return refuse, nil
			}
			conn.hello, conn.name = true, strings.ToLower(hello.ServerName)
			if !conn.isKnown() {
				return refuse, nil
			}
			return nil, nil //nolint:nilnil // crypto/tls then uses the outer settings
		},
	}
}

func (g *game) serve(ctx context.Context, raw net.Conn) {
	named := &namedConn{Conn: raw}
	secure := tls.Server(named, g.tls)
	if err := shakeHands(ctx, secure); err != nil || !named.isKnown() {
		log(ctx, g.console, handshakeProblem(named, err))
		return
	}
	conn := &timedConn{Conn: secure, step: clientTimeout}
	r := NewReader(conn)
	for g.serveRequest(ctx, conn, r, named.name) {
	}
	drain(secure, raw)
}

func shakeHands(ctx context.Context, conn *tls.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, clientTimeout)
	defer cancel()
	return conn.HandshakeContext(ctx)
}

func handshakeProblem(conn *namedConn, err error) string {
	switch {
	case !conn.hello || conn.isKnown():
		return fmt.Sprintf("[TLS ERROR] %v", err)
	case conn.name == "":
		return "[WARN] No server name, closing"
	default:
		return fmt.Sprintf("[WARN] Unknown server name %q, closing", conn.name)
	}
}

// serveRequest answers one request. It returns false when the connection must close, which
// is so after each failure.
func (g *game) serveRequest(ctx context.Context, conn io.Writer, r *bufio.Reader, host string) bool {
	request, err := readRequest(conn, r, host)
	if err != nil {
		g.fail(ctx, conn, "[WARN] Refused a request", host, err)
		return false
	}
	line := fmt.Sprintf("%s https://%s%s", request.Method, host, request.path())
	log(ctx, g.console, line)
	response, err := g.answer(ctx, host, request)
	if err != nil {
		g.fail(ctx, conn, "[ERROR] The real server failed", line, err)
		return false
	}
	return send(conn, response) == nil && !request.Close && !response.Close
}

func readRequest(conn io.Writer, r *bufio.Reader, host string) (*Request, error) {
	received, err := ReadRequestHead(r, host)
	if err != nil {
		return nil, err
	}
	return received.ReadBody(conn)
}

// fail tells the player and the game about a failure. A client that left or fell silent
// gets nothing, and that is no news for the player. The reason comes before the request,
// because a long path cuts the end of the line off.
func (g *game) fail(ctx context.Context, conn io.Writer, what, request string, err error) {
	if status := ClientStatus(err); status != 0 {
		log(ctx, g.console, fmt.Sprintf("%s (%s): %s", what, failureReason(err), request))
		sendStatus(conn, status)
	}
}

// sendStatus sends an answer without a body, so that it is also right for HEAD. The
// connection closes after it, so a failure to send changes nothing.
func sendStatus(conn io.Writer, status int) {
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		status, http.StatusText(status))
}

// drain ends the answers and reads what the client still sends. A close with unread data
// would delete the last answer on its way.
func drain(secure *tls.Conn, raw net.Conn) {
	if secure.CloseWrite() != nil {
		return
	}
	if half, ok := raw.(interface{ CloseWrite() error }); ok && half.CloseWrite() != nil {
		return
	}
	if raw.SetReadDeadline(time.Now().Add(drainTimeout)) != nil {
		return
	}
	_, _ = io.Copy(io.Discard, raw) //nolint:errcheck // the data does not matter, and the deadline ends it
}
