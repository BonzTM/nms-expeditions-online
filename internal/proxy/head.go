package proxy

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const (
	// MaxHeadBytes limits a head, with its final empty line.
	MaxHeadBytes = 64 << 10
	// MaxBodyBytes limits a decoded body.
	MaxBodyBytes = 10 << 20
)

const (
	connection       = "connection"
	contentEncoding  = "content-encoding"
	contentLength    = "content-length"
	contentType      = "content-type"
	transferEncoding = "transfer-encoding"
	http10           = "HTTP/1.0"
	http11           = "HTTP/1.1"
	optionalSpace    = " \t"
)

// head is a checked message head. The start line and the lines of the fields are the
// received bytes, so writing them with CRLF gives the received head again.
type head struct {
	start  string
	fields []field
}

// field is one header line. Only line is written. name is in lower case, and value has
// no white space around it.
type field struct{ line, name, value string }

// framing is what the kept lines say about the body. length is -1 without a
// Content-Length.
type framing struct {
	chunked bool
	length  int64
}

// peekHead returns the next head with its empty line, and leaves it in r. It never asks
// for more than the head needs, and it refuses a forbidden byte as soon as it arrives.
func peekHead(r *bufio.Reader) ([]byte, error) {
	for scanned := 0; scanned < MaxHeadBytes; {
		window, err := r.Peek(min(max(scanned+1, r.Buffered()), MaxHeadBytes))
		if err != nil {
			return nil, peekError(err, scanned)
		}
		for ; scanned < len(window); scanned++ {
			if err := checkByte(window, scanned); err != nil {
				return nil, err
			}
			if bytes.HasSuffix(window[:scanned+1], []byte("\r\n\r\n")) {
				return window[:scanned+1], nil
			}
		}
	}
	return nil, ErrHeadTooLarge
}

func peekError(err error, received int) error {
	if errors.Is(err, io.EOF) {
		if received == 0 {
			return io.EOF
		}
		err = io.ErrUnexpectedEOF
	}
	return fmt.Errorf("proxy: read a head: %w", err)
}

// checkByte accepts CR and LF only as a pair.
func checkByte(window []byte, i int) error {
	afterCR := i > 0 && window[i-1] == '\r'
	switch {
	case window[i] == 0:
		return ErrNUL
	case (window[i] == '\n') != afterCR:
		return ErrLineBreak
	}
	return nil
}

// nextHead returns the next head and its size. Its bytes stay in r.
func nextHead(r *bufio.Reader) (h head, size int, err error) {
	raw, err := peekHead(r)
	if err != nil {
		return head{}, 0, err
	}
	h, err = parseHead(raw)
	return h, len(raw), err
}

func parseHead(raw []byte) (head, error) {
	lines := strings.Split(strings.TrimSuffix(string(raw), "\r\n\r\n"), "\r\n")
	if lines[0] == "" {
		return head{}, ErrStartLine
	}
	h := head{start: lines[0], fields: make([]field, 0, len(lines)-1)}
	for _, line := range lines[1:] {
		f, err := parseField(line)
		if err != nil {
			return head{}, err
		}
		h.fields = append(h.fields, f)
	}
	return h, nil
}

func parseField(line string) (field, error) {
	if strings.IndexAny(line, optionalSpace) == 0 {
		return field{}, ErrFoldedLine
	}
	name, value, found := strings.Cut(line, ":")
	if !found || !isToken(name) {
		return field{}, ErrFieldName
	}
	if !isText(value) {
		return field{}, ErrFieldValue
	}
	return field{line: line, name: strings.ToLower(name), value: strings.Trim(value, optionalSpace)}, nil
}

// isToken implements the token rule of RFC 9110 section 5.6.2.
func isToken(s string) bool {
	for i := range len(s) {
		c := s[i]
		isAlphanumeric := '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
		if !isAlphanumeric && strings.IndexByte("!#$%&'*+-.^_`|~", c) < 0 {
			return false
		}
	}
	return s != ""
}

// isText accepts what RFC 9110 section 5.5 allows in a value: also bytes above ASCII.
func isText(s string) bool {
	for i := range len(s) {
		if s[i] < ' ' && s[i] != '\t' || s[i] == 0x7f {
			return false
		}
	}
	return true
}

// equalFold ignores the case of ASCII letters only. strings.EqualFold also takes the
// Kelvin sign for a k, and a server does not.
func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		if lower(a[i]) != lower(b[i]) {
			return false
		}
	}
	return true
}

func lower(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func newField(name, value string) field {
	return field{line: name + ": " + value, name: strings.ToLower(name), value: value}
}

// asksForClose tells whether the lines of an HTTP/1.1 message end the connection.
func (h *head) asksForClose() bool {
	for option := range strings.SplitSeq(strings.Join(h.values(connection), ","), ",") {
		if equalFold(strings.Trim(option, optionalSpace), "close") {
			return true
		}
	}
	return false
}

func (h *head) values(name string) []string {
	var values []string
	for _, f := range h.fields {
		if f.name == name {
			values = append(values, f.value)
		}
	}
	return values
}

func (h *head) remove(name string) {
	kept := make([]field, 0, len(h.fields))
	for _, f := range h.fields {
		if f.name != name {
			kept = append(kept, f)
		}
	}
	h.fields = kept
}

func (h *head) appendTo(out []byte) []byte {
	out = append(append(out, h.start...), "\r\n"...)
	for _, f := range h.fields {
		out = append(append(out, f.line...), "\r\n"...)
	}
	return append(out, "\r\n"...)
}

// framing reads the length and the coding from the kept lines. It is stricter than
// net/http, which accepts equal lengths and ignores a coding in HTTP/1.0.
func (h *head) framing(version string) (framing, error) {
	codings, lengths := h.values(transferEncoding), h.values(contentLength)
	f := framing{chunked: len(codings) > 0, length: -1}
	if f.chunked && (len(codings) > 1 || !equalFold(codings[0], "chunked") || version == http10) {
		return framing{}, ErrTransferCoding
	}
	if len(lengths) > 1 {
		return framing{}, ErrLength
	}
	if len(lengths) == 1 {
		length, err := parseLength(lengths[0])
		if err != nil {
			return framing{}, err
		}
		f.length = length
	}
	return f, nil
}

func parseLength(value string) (int64, error) {
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return 0, ErrLength
	}
	length, err := strconv.ParseInt(value, 10, 64)
	if err != nil { // only digits, so the number is out of range
		return 0, ErrBodyTooLarge
	}
	return length, nil
}

func checkVersion(version string) error {
	if version != http10 && version != http11 {
		return ErrVersion
	}
	return nil
}
