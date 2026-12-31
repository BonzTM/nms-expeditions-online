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

// NewReader returns a reader that can hold a head of MaxHeadBytes. Use one for the life
// of a connection, because it can already hold the next request. The functions of this
// package need a reader from here: another one hides why a read failed.
func NewReader(connection io.Reader) *bufio.Reader {
	return bufio.NewReaderSize(&source{Reader: connection}, MaxHeadBytes)
}

// sourceFinder gets the source of a bufio.Reader, which has no method for it.
// bufio.Reader.WriteTo hands its source to a writer with a ReadFrom method.
type sourceFinder struct{ err error }

func (*sourceFinder) Write(p []byte) (int, error) { return len(p), nil }

func (f *sourceFinder) ReadFrom(r io.Reader) (int64, error) {
	if s, ok := r.(*source); ok {
		f.err = s.err
	}
	return 0, nil
}

// lastReadError returns the error of the last read from the connection, or nil. It reads
// nothing, so it cannot wait. It drops the buffered bytes: call it only when the
// connection must close.
func lastReadError(r *bufio.Reader) error {
	finder := &sourceFinder{}
	if _, err := r.WriteTo(finder); err != nil {
		return err
	}
	if errors.Is(finder.err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return finder.err
}
