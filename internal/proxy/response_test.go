package proxy_test

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
)

func readResponse(t *testing.T, method, version, raw string) (*proxy.Response, error) {
	t.Helper()
	req := mustRequest(t, method+" / "+version+"\r\n"+hostLine+"\r\n")
	return proxy.ReadResponse(proxy.NewReader(strings.NewReader(raw)), req)
}

// AC-27 and AC-11. An empty want means that the bytes do not change.
func TestResponseBytes(t *testing.T) {
	const ok = "HTTP/1.1 200 OK\r\n"
	const odd = "server: x\r\nSet-Cookie: b\r\nx-lower_Name:  1 \r\nset-cookie: a\r\nDate:\r\n"
	const early = "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 103 Early Hints\r\nLink: x\r\n\r\n"
	tests := []struct{ name, method, raw, want string }{
		{"length", "GET", ok + odd + "content-LENGTH: 2\r\n\r\nhi", ""},
		{"no reason", "GET", "HTTP/1.1 404\r\nContent-Length: 0\r\n\r\n", ""},
		{"chunked", "GET", ok + "transfer-encoding: Chunked\r\n" + odd + "\r\n2\r\nhi\r\n0\r\n\r\n", ""},
		{"chunk data CRLF 0 CRLF", "GET", ok + chunked + "\r\n9\r\nA\r\n0\r\n\r\nB\r\n0\r\n\r\n", ""},
		{"extension and trailer", "GET", ok + chunked + "\r\n1;x=y\r\nh\r\n1\r\ni\r\n0\r\nX: 1\r\n\r\n", ok + chunked + "\r\n2\r\nhi\r\n0\r\n\r\n"},
		{"length and chunked", "GET", ok + "A: 1\r\nContent-Length: 99\r\n" + chunked + "B: 2\r\n\r\n2\r\nhi\r\n0\r\n\r\n", ok + "A: 1\r\n" + chunked + "B: 2\r\n\r\n2\r\nhi\r\n0\r\n\r\n"},
		{"no length", "GET", ok + odd + "\r\nfirst\r\n\r\nsecond", ok + odd + "Content-Length: 15\r\n\r\nfirst\r\n\r\nsecond"},
		{"no length, no body", "GET", ok + "\r\n", ok + "Content-Length: 0\r\n\r\n"},
		{"informational", "GET", early + ok + "Content-Length: 2\r\n\r\nhi", ok + "Content-Length: 2\r\n\r\nhi"},
		{"HEAD", "HEAD", ok + odd + "Content-Length: 99999999\r\n\r\n", ""},
		{"HEAD chunked", "HEAD", ok + chunked + "\r\n", ""},
		{"HEAD without a length", "HEAD", ok + odd + "\r\n", ""},
		{"HEAD length and chunked", "HEAD", ok + "Content-Length: 5\r\n" + chunked + "\r\n", ok + chunked + "\r\n"},
		{"204", "GET", "HTTP/1.1 204 No Content\r\n" + odd + "\r\n", ""},
		{"304 with a length", "GET", "HTTP/1.1 304 Not Modified\r\nContent-Length: 5\r\n\r\n", ""},
		{"304 chunked", "GET", "HTTP/1.1 304 Not Modified\r\n" + chunked + "\r\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response, err := readResponse(t, tt.method, "HTTP/1.1", tt.raw)
			if err != nil {
				t.Fatal(err)
			}
			want := tt.want
			if want == "" {
				want = tt.raw
			}
			if got := written(t, response); got != want {
				t.Errorf("wrote %q\nwant  %q", got, want)
			}
		})
	}
}

func TestReadResponseRefuses(t *testing.T) {
	const ok = "HTTP/1.1 200 OK\r\n"
	early := strings.Repeat("HTTP/1.1 103 Early Hints\r\n\r\n", proxy.MaxInformational)
	final := ok + "Content-Length: 0\r\n\r\n"
	if _, err := readResponse(t, "GET", "HTTP/1.1", early+final); err != nil {
		t.Errorf("the allowed number of informational answers: %v", err)
	}
	tests := []struct {
		name, version, raw string
		want               error
	}{
		{"too many informational", "HTTP/1.1", "HTTP/1.1 100 Continue\r\n\r\n" + early + final, proxy.ErrInformational},
		{"switching protocols", "HTTP/1.1", "HTTP/1.1 101 Switching Protocols\r\n\r\n", proxy.ErrInformational},
		{"nothing", "HTTP/1.1", "", io.ErrUnexpectedEOF},
		{"nothing after 100", "HTTP/1.1", "HTTP/1.1 100 Continue\r\n\r\n", io.ErrUnexpectedEOF},
		{"half a body", "HTTP/1.1", ok + "Content-Length: 3\r\n\r\nab", io.ErrUnexpectedEOF},
		{"half a chunked body", "HTTP/1.1", ok + chunked + "\r\n3\r\nabc\r\n", io.ErrUnexpectedEOF},
		{"two lengths", "HTTP/1.1", ok + "Content-Length: 1\r\nContent-Length: 1\r\n\r\na", proxy.ErrLength},
		{"other coding", "HTTP/1.1", ok + "Transfer-Encoding: gzip, chunked\r\n\r\n", proxy.ErrTransferCoding},
		{"chunked in HTTP/1.0", "HTTP/1.1", "HTTP/1.0 200 OK\r\n" + chunked + "\r\n0\r\n\r\n", proxy.ErrTransferCoding},
		{"chunked for an HTTP/1.0 client", "HTTP/1.0", ok + chunked + "\r\n0\r\n\r\n", proxy.ErrTransferCoding},
		{"forbidden trailer name", "HTTP/1.1", ok + chunked + "Trailer: Content-Length\r\n\r\n0\r\n\r\n", proxy.ErrFraming},
		{"bare LF", "HTTP/1.1", "HTTP/1.1 200 OK\nX: 1\r\n\r\n", proxy.ErrLineBreak},
		{"folded line", "HTTP/1.1", ok + "X: 1\r\n 2\r\n\r\n", proxy.ErrFoldedLine},
		{"head too large", "HTTP/1.1", ok + "X: " + strings.Repeat("x", proxy.MaxHeadBytes) + "\r\n\r\n", proxy.ErrHeadTooLarge},
		{"version", "HTTP/1.1", "HTTP/2.0 200 OK\r\n\r\n", proxy.ErrVersion},
		{"no status", "HTTP/1.1", "HTTP/1.1\r\n\r\n", proxy.ErrStartLine},
		{"two spaces", "HTTP/1.1", "HTTP/1.1  200 OK\r\n\r\n", proxy.ErrStartLine},
		{"four digits", "HTTP/1.1", "HTTP/1.1 2000 OK\r\n\r\n", proxy.ErrStartLine},
		{"status 099", "HTTP/1.1", "HTTP/1.1 099 X\r\n\r\n", proxy.ErrStartLine},
		{"signed status", "HTTP/1.1", "HTTP/1.1 +20 X\r\n\r\n", proxy.ErrStartLine},
		{"control character", "HTTP/1.1", "HTTP/1.1 200 \x1b\r\n\r\n", proxy.ErrStartLine},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := readResponse(t, "GET", tt.version, tt.raw); !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestResponseClose(t *testing.T) {
	for raw, want := range map[string]bool{
		// The client gets a length, so its connection stays usable (AC-11).
		"HTTP/1.1 200 OK\r\n\r\nends with the connection":                        false,
		"HTTP/1.1 200 OK\r\nConnection: x, Close\r\n\r\nends":                    true,
		"HTTP/1.0 200 OK\r\n\r\nends":                                            true,
		"HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n":                           false,
		"HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: 0\r\n\r\n":      true,
		"HTTP/1.0 200 OK\r\nContent-Length: 0\r\n\r\n":                           true,
		"HTTP/1.0 200 OK\r\nConnection: keep-alive\r\nContent-Length: 0\r\n\r\n": false,
	} {
		response, err := readResponse(t, "GET", "HTTP/1.1", raw)
		if err != nil || response.Close != want || response.StatusCode != http.StatusOK {
			t.Errorf("%q: %+v, %v", raw, response, err)
		}
	}
}
