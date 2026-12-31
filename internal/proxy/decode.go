package proxy

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"strings"
)

var (
	errCompressed   = errors.New("the compressed answer is damaged or incomplete")
	errDecompressed = errors.New("the decompressed answer is too large")
	errCoding       = errors.New("the content encoding is not supported")
)

// decodeContent undoes a content encoding. The result has at most MaxBodyBytes.
func decodeContent(body []byte, encoding string) ([]byte, error) {
	switch strings.ToLower(encoding) {
	case "", "identity":
		return body, nil
	case "gzip", "x-gzip":
		return inflate(body, func(r io.Reader) (io.Reader, error) { return gzip.NewReader(r) })
	case "deflate":
		if hasZlibHeader(body) {
			return inflate(body, func(r io.Reader) (io.Reader, error) { return zlib.NewReader(r) })
		}
		return inflate(body, func(r io.Reader) (io.Reader, error) { return flate.NewReader(r), nil })
	}
	return nil, errCoding
}

// hasZlibHeader implements RFC 1950 section 2.2. Some servers send deflate without it.
func hasZlibHeader(body []byte) bool {
	return len(body) >= 2 && body[0]&0x0f == 8 && (int(body[0])<<8|int(body[1]))%31 == 0
}

// inflate decompresses all of the body, and never more than the limit. Data after the
// end is an error, because nobody knows what the game does with it.
func inflate(body []byte, open func(io.Reader) (io.Reader, error)) ([]byte, error) {
	source := bytes.NewReader(body)
	r, err := open(source)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errCompressed, err)
	}
	content, err := io.ReadAll(io.LimitReader(r, MaxBodyBytes+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %w", errCompressed, err)
	case len(content) > MaxBodyBytes:
		return nil, errDecompressed
	case source.Len() > 0:
		return nil, errCompressed
	}
	return content, nil
}
