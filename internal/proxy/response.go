package proxy

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// MaxInformational is the number of 1xx answers that may come before the final one.
const MaxInformational = 8

// Response is a complete final answer from upstream.
type Response struct {
	StatusCode int
	// Body is the decoded body.
	Body []byte
	// Close tells that the client connection must close after this answer, because its lines
	// say so.
	Close bool

	head    head
	chunked bool
}

// ReadResponse reads the final answer to request. It drops informational answers,
// because the client already got its "100 Continue" from RequestHead.ReadBody.
//
// An answer with a length and chunked loses the length. An answer without a length gets
// one. No other line changes. Read nothing more from the connection afterwards.
//
// Every error is an *UpstreamError.
func ReadResponse(r *bufio.Reader, request *Request) (*Response, error) {
	response, err := readFinalResponse(r, request)
	if err != nil {
		return nil, &UpstreamError{Err: err}
	}
	return response, nil
}

func readFinalResponse(r *bufio.Reader, request *Request) (*Response, error) {
	for range MaxInformational + 1 {
		response, err := readAnyResponse(r, request)
		if errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF
		}
		if err != nil {
			return nil, err
		}
		if response.StatusCode == http.StatusSwitchingProtocols {
			return nil, ErrInformational
		}
		if response.StatusCode >= http.StatusOK {
			return response, nil
		}
	}
	return nil, ErrInformational
}

// readAnyResponse reads one answer, final or informational.
func readAnyResponse(r *bufio.Reader, request *Request) (*Response, error) {
	h, size, err := nextHead(r)
	if err != nil {
		return nil, err
	}
	status, version, err := parseStatusLine(h.start)
	if err != nil {
		return nil, err
	}
	f, err := h.framing(version)
	if err != nil {
		return nil, err
	}
	if f.chunked && request.version == http10 {
		return nil, ErrTransferCoding // the client cannot read it
	}
	if hasBody(request.Method, status) && !f.chunked && f.length > MaxBodyBytes {
		return nil, ErrBodyTooLarge
	}
	response := &Response{StatusCode: status, head: h}
	if err := response.read(r, size, request.Method, f); err != nil {
		return nil, err
	}
	if f.chunked {
		response.head.remove(contentLength)
	}
	return response, nil
}

// hasBody implements rule 1 of RFC 9112 section 6.3. The other lines of the head do not
// matter for these answers.
func hasBody(method string, status int) bool {
	return method != http.MethodHead && status >= http.StatusOK &&
		status != http.StatusNoContent && status != http.StatusNotModified
}

func parseStatusLine(line string) (status int, version string, err error) {
	version, rest, _ := strings.Cut(line, " ")
	if err = checkVersion(version); err != nil {
		return 0, "", err
	}
	code, reason, _ := strings.Cut(rest, " ")
	if len(code) != 3 || strings.Trim(code, "0123456789") != "" || code[0] == '0' || !isText(reason) {
		return 0, "", ErrStartLine
	}
	status, err = strconv.Atoi(code)
	if err != nil {
		return 0, "", ErrStartLine
	}
	return status, version, nil
}

// read lets net/http read the same head from source, and proves that it consumed the same
// bytes and understood the same message. Then it reads the body.
func (r *Response) read(source *bufio.Reader, size int, method string, f framing) error {
	before := source.Buffered()
	parsed, err := http.ReadResponse(source, &http.Request{Method: method})
	if err != nil || before-source.Buffered() != size || !r.agrees(parsed, method, f) {
		return ErrFraming
	}
	r.Close = parsed.Close
	if hasBody(method, r.StatusCode) {
		if r.Body, err = readBody(source, parsed.Body); err != nil {
			return err
		}
		r.chunked = f.chunked
		if !f.chunked && f.length < 0 {
			r.addLength()
			// The body now ends without the connection, so only the lines can end it (AC-11).
			r.Close = parsed.ProtoMinor == 0 && parsed.Close || r.head.asksForClose()
		}
	}
	return parsed.Body.Close() // the body is at its end, so this reads nothing
}

// agrees compares the kept lines with what net/http understood.
func (r *Response) agrees(parsed *http.Response, method string, f framing) bool {
	length := f.length
	switch {
	case method == http.MethodHead: // the length of the body that GET would get
	case !hasBody(method, r.StatusCode):
		length = 0
	case f.chunked:
		length = -1
	}
	return parsed.StatusCode == r.StatusCode && f.matches(parsed.TransferEncoding, parsed.ContentLength, length)
}

func (r *Response) addLength() {
	r.head.fields = append(r.head.fields, newField("Content-Length", strconv.Itoa(len(r.Body))))
}

// WriteTo writes the received lines and the body. A chunked body has no extensions and
// no trailers.
func (r *Response) WriteTo(w io.Writer) (int64, error) {
	return writeMessage(w, &r.head, r.Body, r.chunked)
}
