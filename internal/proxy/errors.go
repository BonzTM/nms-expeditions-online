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

// The reasons to refuse a message. ClientStatus gives the answer to a bad request.
// After a bad answer from upstream the client gets 502, whatever the reason.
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

// ClientStatus returns the status for the client after a request failed with err: 400 or
// 413. It returns 0 when the connection is over and nobody waits for an answer.
func ClientStatus(err error) int {
	if refused, ok := errors.AsType[*refusal](err); ok {
		return refused.status
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return http.StatusBadRequest
	}
	return 0
}

// bodyError separates a broken connection from a malformed body. net/http has no types
// for the second one, and its text can quote the message.
func bodyError(err error) error {
	if _, ok := errors.AsType[net.Error](err); ok || errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	return ErrBody
}
