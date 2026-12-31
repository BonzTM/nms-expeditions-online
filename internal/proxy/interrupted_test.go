package proxy_test

import (
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
)

// interruptions are the ways in which a connection fails inside a message.
var interruptions = []struct {
	name             string
	err, want        error
	client, upstream int // the statuses of ClientStatus
}{
	{"timeout", &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, os.ErrDeadlineExceeded, 0, http.StatusGatewayTimeout},
	{"reset", &net.OpError{Op: "read", Err: syscall.ECONNRESET}, syscall.ECONNRESET, 0, http.StatusBadGateway},
	{"other error", errOther, errOther, 0, http.StatusBadGateway},
	{"end", io.EOF, io.ErrUnexpectedEOF, http.StatusBadRequest, http.StatusBadGateway},
}

var errOther = errors.New("no type of net")

// net/http drops the read error in a trailer section. The caller needs it: a timeout is
// not a malformed body.
func TestInterruptedBodyKeepsTheReadError(t *testing.T) {
	bodies := map[string]string{
		"length":             "Content-Length: 3\r\n\r\nab",
		"chunk size":         chunked + "\r\n3",
		"chunk data":         chunked + "\r\n3\r\nab",
		"chunk end":          chunked + "\r\n3\r\nabc\r",
		"after last chunk":   chunked + "\r\n0\r\n",
		"half an empty line": chunked + "\r\n0\r\n\r",
		"trailer":            chunked + "\r\n0\r\nX: 1\r\n",
		"half a trailer":     chunked + "\r\n0\r\nX",
	}
	get := mustRequest(t, "GET / HTTP/1.1\r\n"+hostLine+"\r\n")
	for place, body := range bodies {
		for _, tt := range interruptions {
			t.Run(place+"/"+tt.name, func(t *testing.T) {
				source := func(start string) io.Reader {
					return io.MultiReader(strings.NewReader(start+body), iotest.ErrReader(tt.err))
				}
				_, err := readRequest(proxy.NewReader(source(post)))
				if !errors.Is(err, tt.want) || errors.Is(err, proxy.ErrBody) || proxy.ClientStatus(err) != tt.client {
					t.Errorf("request: %v, status %d", err, proxy.ClientStatus(err))
				}
				_, err = proxy.ReadResponse(proxy.NewReader(source("HTTP/1.1 200 OK\r\n")), get)
				if !errors.Is(err, tt.want) || errors.Is(err, proxy.ErrBody) || proxy.ClientStatus(err) != tt.upstream {
					t.Errorf("answer: %v, status %d", err, proxy.ClientStatus(err))
				}
			})
		}
	}
}

// An answer without a length has no other end than the end of the connection.
func TestInterruptedAnswerWithoutALength(t *testing.T) {
	get := mustRequest(t, "GET / HTTP/1.1\r\n"+hostLine+"\r\n")
	source := io.MultiReader(strings.NewReader("HTTP/1.1 200 OK\r\n\r\nab"), iotest.ErrReader(os.ErrDeadlineExceeded))
	if _, err := proxy.ReadResponse(proxy.NewReader(source), get); proxy.ClientStatus(err) != http.StatusGatewayTimeout {
		t.Errorf("error = %v, status %d", err, proxy.ClientStatus(err))
	}
}

type mustNotRead struct{ t *testing.T }

func (r mustNotRead) Read([]byte) (int, error) {
	r.t.Error("the search for a read error read from the connection")
	return 0, io.EOF
}

// The client of a malformed body can be silent. Its answer must not wait for it.
func TestMalformedBodyIsRefusedWithoutAnotherRead(t *testing.T) {
	for _, body := range []string{"x\r\n", "1\r\nabc", "0\r\n:\r\n\r\n"} {
		source := io.MultiReader(strings.NewReader(post+chunked+"\r\n"+body), mustNotRead{t})
		if _, err := readRequest(proxy.NewReader(source)); !errors.Is(err, proxy.ErrBody) {
			t.Errorf("body %q: %v", body, err)
		}
	}
}

// A caller can wait again after a timeout. The old error says nothing about a later body.
func TestReadErrorIsForgotten(t *testing.T) {
	r := proxy.NewReader(iotest.TimeoutReader(io.MultiReader(strings.NewReader(post[:1]), strings.NewReader(post[1:]+chunked+"\r\nx\r\n"))))
	if _, err := proxy.ReadRequestHead(r, host); !errors.Is(err, iotest.ErrTimeout) {
		t.Fatalf("first read: %v", err)
	}
	if _, err := readRequest(r); !errors.Is(err, proxy.ErrBody) {
		t.Errorf("after the timeout: %v", err)
	}
}

func TestUpstreamStatus(t *testing.T) {
	get := mustRequest(t, "GET / HTTP/1.1\r\n"+hostLine+"\r\n")
	read := func(source io.Reader) error {
		_, err := proxy.ReadResponse(proxy.NewReader(source), get)
		return err
	}
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"malformed head", read(strings.NewReader("HTTP/1.1 200 OK\n\n")), http.StatusBadGateway},
		{"too large", read(strings.NewReader("HTTP/1.1 200 OK\r\nContent-Length: 10485761\r\n\r\n")), http.StatusBadGateway},
		{"no answer", read(strings.NewReader("")), http.StatusBadGateway},
		{"switch", read(strings.NewReader("HTTP/1.1 101 X\r\n\r\n")), http.StatusBadGateway},
		{"too many informational", read(strings.NewReader(strings.Repeat("HTTP/1.1 103 X\r\n\r\n", 9))), http.StatusBadGateway},
		{"silent", read(iotest.ErrReader(os.ErrDeadlineExceeded)), http.StatusGatewayTimeout},
		{"error of the caller", &proxy.UpstreamError{Err: &net.DNSError{IsTimeout: true}}, http.StatusGatewayTimeout},
	}
	for _, tt := range tests {
		if _, ok := errors.AsType[*proxy.UpstreamError](tt.err); !ok || proxy.ClientStatus(tt.err) != tt.want {
			t.Errorf("%s: %T %v, status %d, want %d", tt.name, tt.err, tt.err, proxy.ClientStatus(tt.err), tt.want)
		}
	}
}
