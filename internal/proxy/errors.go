package proxy

import (
	"errors"
	"io"
	"net"
	"net/http"
)

// refusal is a message that breaks a rule. Its text is fixed, so it never carries a
// query string or a control character of the message to the console (AC-14).
type refusal struct {
	status int
	reason string
}

func (r *refusal) Error() string { return "proxy: " + r.reason }

func badRequest(reason string) error { return &refusal{http.StatusBadRequest, reason} }

func tooLarge(reason string) error { return &refusal{http.StatusRequestEntityTooLarge, reason} }

// The reasons to refuse a message. ClientStatus gives the answer to the client.
// In an UpstreamError they describe the answer of the server, and the client gets 502.
var (
	ErrHeadTooLarge    = tooLarge("the head is too large")
	ErrBodyTooLarge    = tooLarge("the body is too large")
	ErrLineBreak       = badRequest("the head has a CR or LF outside a line end")
	ErrNUL             = badRequest("the head has a NUL")
	ErrStartLine       = badRequest("the first line is malformed")
	ErrVersion         = badRequest("the version is not HTTP/1.0 or HTTP/1.1")
	ErrTarget          = badRequest("the request target is not a path")
	ErrFoldedLine      = badRequest("a header line starts with white space")
	ErrFieldName       = badRequest("a header line has no valid name")
	ErrFieldValue      = badRequest("a header value has a control character")
	ErrHost            = badRequest("the head has no single Host equal to the TLS server name")
	ErrLength          = badRequest("Content-Length is repeated or not a number")
	ErrLengthAndCoding = badRequest("the head has Content-Length and Transfer-Encoding")
	ErrTransferCoding  = badRequest("the transfer coding is not one chunked, or HTTP/1.0 does not allow it")
	ErrBody            = badRequest("the chunked body is malformed")
	// ErrFraming means that net/http refuses a head that passed every check, or that it
	// understood something else.
	ErrFraming = badRequest("net/http does not agree about the message")
	// ErrInformational occurs only for an answer from upstream.
	ErrInformational = badRequest("too many informational answers, or a switch of the protocol")
)

// UpstreamError is a failure on the side of the upstream server. ReadResponse returns
// only this type. A caller can also use it for a failed connection to that server.
type UpstreamError struct{ Err error }

func (e *UpstreamError) Error() string { return "upstream: " + e.Err.Error() }

func (e *UpstreamError) Unwrap() error { return e.Err }

func (e *UpstreamError) status() int {
	if failure, ok := errors.AsType[net.Error](e.Err); ok && failure.Timeout() {
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}

// ClientStatus returns the status that the client gets after err: 400 or 413 for its own
// request, and 502 or 504 for an UpstreamError. It returns 0 when the connection of the
// client is over and nobody waits for an answer.
func ClientStatus(err error) int {
	if upstream, ok := errors.AsType[*UpstreamError](err); ok {
		return upstream.status()
	}
	if refused, ok := errors.AsType[*refusal](err); ok {
		return refused.status
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return http.StatusBadRequest
	}
	return 0
}
