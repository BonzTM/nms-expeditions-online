package proxy

import (
	"bufio"
	"errors"
	"io"
)

// source remembers how the last read from a connection failed. net/http drops this error
// in a trailer section, and a timeout would then look like a malformed body.
type source struct {
	io.Reader
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.Reader.Read(p)
	s.err = err
	return n, err
}

// Reader reads the messages of one connection. Use one for the life of the connection,
// because it can already hold the next request. Only NewReader makes one.
type Reader struct {
	*bufio.Reader

	source *source
}

// NewReader returns a reader that can hold a head of MaxHeadBytes.
func NewReader(connection io.Reader) *Reader {
	s := &source{Reader: connection}
	return &Reader{Reader: bufio.NewReaderSize(s, MaxHeadBytes), source: s}
}

// lastReadError returns the error of the last read from the connection, or nil.
func (r *Reader) lastReadError() error {
	if errors.Is(r.source.err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return r.source.err
}
