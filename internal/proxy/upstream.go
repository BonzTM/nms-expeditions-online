package proxy

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"time"
)

const httpsPort = 443

// Upstream is where the real servers are. Each request uses its own connection.
// Several goroutines can use it at the same time when nobody changes it.
type Upstream struct {
	// Addresses has the real address of each game host.
	Addresses map[string]netip.Addr
	// Port is the port of the real servers. 0 means 443.
	Port uint16
	// Roots are the trusted authorities. nil means those of the system.
	Roots *x509.CertPool
	// Timeouts limit the traffic. A zero value means the default.
	Timeouts UpstreamTimeouts
}

// UpstreamTimeouts limit how long the real servers can take.
type UpstreamTimeouts struct {
	// Step limits the connect, the handshake, and each read and write. Default: 15 s.
	Step time.Duration
	// Total limits one request with its answer. Default: 120 s.
	Total time.Duration
	// Season replaces Total for /season, which the proxy can answer alone. Default: 5 s.
	Season time.Duration
}

func (t UpstreamTimeouts) withDefaults() UpstreamTimeouts {
	return UpstreamTimeouts{
		Step:   cmp.Or(t.Step, 15*time.Second),
		Total:  cmp.Or(t.Total, 120*time.Second),
		Season: cmp.Or(t.Season, 5*time.Second),
	}
}

// upstreamFailure describes err. When ctx has ended, the connection was closed because of
// that, and err only tells about the close.
func upstreamFailure(ctx context.Context, err error) *UpstreamError {
	if failure, ok := errors.AsType[*UpstreamError](err); ok {
		err = failure.Err
	}
	return &UpstreamError{Err: cmp.Or(ctx.Err(), err)}
}

// failureReason is the text about a failure for the player. The caller cleans it, because
// an error about a certificate quotes names of the server.
func failureReason(err error) string {
	refused, isRefusal := errors.AsType[*refusal](err)
	upstream, isUpstream := errors.AsType[*UpstreamError](err)
	switch {
	case isRefusal:
		return refused.reason
	case ClientStatus(err) == http.StatusGatewayTimeout:
		return "no answer in time"
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "the message is incomplete"
	case isUpstream:
		return upstream.Err.Error()
	default:
		return err.Error()
	}
}

// Check connects to a real server and checks its certificate, without a request. The text
// of the error is one line for the player, such as "no answer in time".
func (u *Upstream) Check(ctx context.Context, host string) error {
	conn, err := u.connect(ctx, host)
	if err != nil {
		return &checkError{clean(failureReason(upstreamFailure(ctx, err))), err}
	}
	closeQuietly(conn)
	return nil
}

// checkError has a text for the console. The cause can have control characters of the server,
// so it is only for a caller that looks for its type.
type checkError struct {
	text  string
	cause error
}

func (e *checkError) Error() string { return e.text }

func (e *checkError) Unwrap() error { return e.cause }

// exchange sends the request on a new connection and reads the answer within the time.
// It drops the body of the request when it is sent, because many of them fill the memory.
// Every error is an *UpstreamError.
func (u *Upstream) exchange(ctx context.Context, host string, request *Request, total time.Duration) (*Response, error) {
	ctx, cancel := context.WithTimeout(ctx, total)
	defer cancel()
	conn, err := u.connect(ctx, host)
	if err != nil {
		return nil, upstreamFailure(ctx, err)
	}
	defer closeQuietly(conn)
	// This is the total limit. timedConn knows only the limit of one step.
	defer context.AfterFunc(ctx, func() { closeQuietly(conn) })()
	err = send(conn, request)
	request.Body = nil
	if err != nil {
		return nil, upstreamFailure(ctx, err)
	}
	response, err := ReadResponse(NewReader(conn), request)
	if err != nil {
		return nil, upstreamFailure(ctx, err)
	}
	return response, nil
}

// upstreamConn is a verified connection. Close does not wait for the server, as the close
// of TLS can.
type upstreamConn struct {
	timedConn

	raw net.Conn
}

func (c *upstreamConn) Close() error { return c.raw.Close() }

// connect returns a connection to the fixed address whose certificate is valid for host.
func (u *Upstream) connect(ctx context.Context, host string) (*upstreamConn, error) {
	address, known := u.Addresses[host]
	if !known {
		return nil, fmt.Errorf("there is no address for %q", host)
	}
	step := u.Timeouts.withDefaults().Step
	dialer := net.Dialer{Timeout: step}
	raw, err := dialer.DialContext(ctx, "tcp", netip.AddrPortFrom(address, cmp.Or(u.Port, httpsPort)).String())
	if err != nil {
		return nil, err
	}
	secure := tls.Client(raw, &tls.Config{
		ServerName: host, RootCAs: u.Roots, MinVersion: tls.VersionTLS12, NextProtos: []string{alpnHTTP1},
	})
	handshake, cancel := context.WithTimeout(ctx, step)
	defer cancel()
	if err := secure.HandshakeContext(handshake); err != nil {
		closeQuietly(raw)
		return nil, err
	}
	return &upstreamConn{timedConn{Conn: secure, step: step}, raw}, nil
}
