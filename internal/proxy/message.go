package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
)

// NewReader returns a reader that can hold a head of MaxHeadBytes. Use one for the life
// of a connection, because it can already hold the next request.
func NewReader(source io.Reader) *bufio.Reader {
	return bufio.NewReaderSize(source, MaxHeadBytes)
}

// readBody reads a body that net/http framed, up to the limit. It does not close the
// body: Close reads the rest of a body that is too large.
func readBody(body io.Reader) ([]byte, error) {
	content, err := io.ReadAll(io.LimitReader(body, MaxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("proxy: read a body: %w", bodyError(err))
	}
	if len(content) > MaxBodyBytes {
		return nil, ErrBodyTooLarge
	}
	return content, nil
}

// writeMessage writes the kept lines and the body. A chunked body becomes one chunk.
func writeMessage(w io.Writer, h *head, body []byte, chunked bool) (int64, error) {
	first, last := h.appendTo(nil), ""
	if chunked {
		last = "0\r\n\r\n"
		if len(body) > 0 {
			first = fmt.Appendf(first, "%x\r\n", len(body))
			last = "\r\n" + last
		}
	}
	parts := net.Buffers{first}
	if len(body) > 0 {
		parts = append(parts, body)
	}
	if last != "" {
		parts = append(parts, []byte(last))
	}
	n, err := parts.WriteTo(w)
	if err != nil {
		return n, fmt.Errorf("proxy: write a message: %w", err)
	}
	return n, nil
}
