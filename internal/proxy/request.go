package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// RequestHead is a checked request whose body is still in the connection. Call ReadBody
// before the next read from the connection.
type RequestHead struct {
	head    head
	framing framing
	request Request
	parsed  *http.Request
	source  *bufio.Reader
	// expects is true when the client waits for a 100 answer before it sends the body.
	expects bool
}

// Request is a complete request. Only a request that passed every check has this type.
type Request struct {
	Method string
	// Target is the received text, with the query. It starts with a slash, or it is the
	// star of OPTIONS.
	Target string
	// Body is the decoded body.
	Body []byte
	// Close tells that no other request may be read from the connection.
	Close bool

	version string
	head    head
	chunked bool
}

// ReadRequestHead reads and checks the next request head. serverName is the name of the
// TLS handshake, and Host must be equal to it. The port 443 is allowed.
//
// The error is io.EOF when the client closed the connection between two requests. After
// every error the connection must close, with the answer that ClientStatus names.
func ReadRequestHead(r *bufio.Reader, serverName string) (*RequestHead, error) {
	if err := skipEmptyLines(r); err != nil {
		return nil, err
	}
	h, size, err := nextHead(r)
	if err != nil {
		return nil, err
	}
	received := &RequestHead{head: h, source: r}
	if err = received.request.parseLine(h.start); err != nil {
		return nil, err
	}
	if err = checkHost(h.values("host"), serverName); err != nil {
		return nil, err
	}
	if received.framing, err = requestFraming(&h, received.request.version); err != nil {
		return nil, err
	}
	if err = received.parse(r, size); err != nil {
		return nil, err
	}
	received.expects = received.expectsContinue()
	return received, nil
}

// maxEmptyLines is the number of empty lines that a client may send before a request.
const maxEmptyLines = 2

// skipEmptyLines implements the robustness rule of RFC 9112 section 2.2: old clients send
// a line end after the body of a POST. It drops only complete line ends in front of a
// request line, so no byte of a request can disappear. They are not part of the kept head.
func skipEmptyLines(r *bufio.Reader) error {
	for range maxEmptyLines {
		first, err := r.Peek(1)
		if err != nil {
			return peekError(err, len(first))
		}
		if first[0] != '\r' {
			return nil
		}
		pair, err := r.Peek(2)
		if err != nil {
			return peekError(err, len(pair))
		}
		if pair[1] != '\n' {
			return ErrLineBreak
		}
		if _, err := r.Discard(2); err != nil {
			return peekError(err, len(pair))
		}
	}
	return nil
}

func (r *Request) parseLine(line string) error {
	method, rest, _ := strings.Cut(line, " ")
	target, version, found := strings.Cut(rest, " ")
	if !found || !isToken(method) {
		return ErrStartLine
	}
	if err := checkVersion(version); err != nil {
		return err
	}
	if !isTarget(method, target) {
		return ErrTarget
	}
	r.Method, r.Target, r.version = method, target, version
	return nil
}

// isTarget accepts the forms that a client sends to an origin server. The absolute form
// names a second host, and CONNECT asks for a tunnel.
//
// Bytes above ASCII are not allowed by RFC 9112, but curl sends them and 1.1.x forwards
// them. net/http decodes the escapes, so it refuses a bad one such as /100%.
func isTarget(method, target string) bool {
	if target == "*" {
		return method == http.MethodOptions
	}
	if method == http.MethodConnect || !strings.HasPrefix(target, "/") {
		return false
	}
	for i := range len(target) {
		if target[i] <= ' ' || target[i] == 0x7f || target[i] == '#' {
			return false
		}
	}
	_, err := url.ParseRequestURI(target)
	return err == nil
}

func checkHost(hosts []string, serverName string) error {
	if len(hosts) != 1 || serverName == "" || !equalFold(strings.TrimSuffix(hosts[0], ":443"), serverName) {
		return ErrHost
	}
	return nil
}

func requestFraming(h *head, version string) (framing, error) {
	f, err := h.framing(version)
	switch {
	case err != nil:
		return framing{}, err
	case f.chunked && f.length >= 0:
		return framing{}, ErrLengthAndCoding
	case f.length > MaxBodyBytes:
		return framing{}, ErrBodyTooLarge
	}
	return f, nil
}

func (h *RequestHead) expectsContinue() bool {
	expect := h.head.values("expect")
	hasBody := h.framing.chunked || h.framing.length > 0
	return hasBody && h.request.version == http11 && len(expect) == 1 && equalFold(expect[0], "100-continue")
}

// parse lets net/http read the same head from r, and proves that it consumed the same
// bytes and understood the same message.
func (h *RequestHead) parse(r *bufio.Reader, size int) error {
	before := r.Buffered()
	parsed, err := http.ReadRequest(r)
	if err != nil {
		return ErrFraming
	}
	if before-r.Buffered() != size || !h.agrees(parsed) {
		return ErrFraming
	}
	h.parsed = parsed
	return nil
}

// agrees compares the kept lines with what net/http understood.
func (h *RequestHead) agrees(parsed *http.Request) bool {
	length := h.framing.length
	if !h.framing.chunked {
		length = max(length, 0) // a request without a length has no body
	}
	return parsed.Method == h.request.Method &&
		parsed.RequestURI == h.request.Target &&
		parsed.Host == h.head.values("host")[0] &&
		h.framing.matches(parsed.TransferEncoding, parsed.ContentLength, length)
}

// matches compares the kept lines with what net/http found.
func (f framing) matches(codings []string, length, want int64) bool {
	return f.chunked == (len(codings) > 0) && length == want
}

// ReadBody reads the body. When the client waits for permission to send it, client gets
// "100 Continue" first. The kept Expect line still goes to the upstream server.
func (h *RequestHead) ReadBody(client io.Writer) (*Request, error) {
	if h.expects {
		if _, err := io.WriteString(client, "HTTP/1.1 100 Continue\r\n\r\n"); err != nil {
			return nil, fmt.Errorf("proxy: send 100 Continue: %w", err)
		}
	}
	body, err := readBody(h.source, h.parsed.Body)
	if err != nil {
		return nil, err
	}
	request := h.request
	request.head, request.chunked, request.Body = h.head, h.framing.chunked, body
	// net/http ends a trailer section also at a bare LF. What follows is then ambiguous.
	// Trailer is nil only when the last chunk was followed by the empty line at once.
	request.Close = h.parsed.Close || h.parsed.Trailer != nil
	return &request, nil
}

// WriteTo writes the received lines and the body. A chunked body has no extensions and
// no trailers.
func (r *Request) WriteTo(w io.Writer) (int64, error) {
	return writeMessage(w, &r.head, r.Body, r.chunked)
}
