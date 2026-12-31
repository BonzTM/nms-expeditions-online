package proxy_test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
)

const (
	host     = "merged-nms-auth.nomanssky.com"
	hostLine = "Host: " + host + "\r\n"
	post     = "POST /a HTTP/1.1\r\n" + hostLine
	chunked  = "Transfer-Encoding: chunked\r\n"
)

// readRequest reads one complete request. The 100 answers go nowhere.
func readRequest(r *bufio.Reader) (*proxy.Request, error) {
	head, err := proxy.ReadRequestHead(r, host)
	if err != nil {
		return nil, err
	}
	return head.ReadBody(io.Discard)
}

func mustRequest(t *testing.T, raw string) *proxy.Request {
	t.Helper()
	req, err := readRequest(proxy.NewReader(strings.NewReader(raw)))
	if err != nil {
		t.Fatalf("request %.80q: %v", raw, err)
	}
	return req
}

func written(t *testing.T, message io.WriterTo) string {
	t.Helper()
	var out bytes.Buffer
	n, err := message.WriteTo(&out)
	if err != nil || n != int64(out.Len()) {
		t.Fatalf("WriteTo = %d, %v; wrote %d bytes", n, err, out.Len())
	}
	return out.String()
}

// AC-28. Each refusal has its own error, and the error has the status for the client.
func TestReadRequestHeadRefuses(t *testing.T) {
	get := func(lines string) string { return "GET /a HTTP/1.1\r\n" + lines + "\r\n" }
	line := func(start string) string { return start + "\r\n" + hostLine + "\r\n" }
	tests := []struct {
		name, raw string
		want      error
	}{
		{"two equal lengths", get(hostLine + "Content-Length: 3\r\ncontent-length: 3\r\n"), proxy.ErrLength},
		{"two different lengths", get(hostLine + "Content-Length: 3\r\nContent-Length: 4\r\n"), proxy.ErrLength},
		{"length list", get(hostLine + "Content-Length: 3, 3\r\n"), proxy.ErrLength},
		{"signed length", get(hostLine + "Content-Length: +3\r\n"), proxy.ErrLength},
		{"negative length", get(hostLine + "Content-Length: -3\r\n"), proxy.ErrLength},
		{"empty length", get(hostLine + "Content-Length:\r\n"), proxy.ErrLength},
		{"length and chunked", get(hostLine + "Content-Length: 3\r\n" + chunked), proxy.ErrLengthAndCoding},
		{"chunked and length", get(hostLine + chunked + "content-LENGTH: 3\r\n"), proxy.ErrLengthAndCoding},
		{"other coding", get(hostLine + "Transfer-Encoding: gzip\r\n"), proxy.ErrTransferCoding},
		{"coding list", get(hostLine + "Transfer-Encoding: gzip, chunked\r\n"), proxy.ErrTransferCoding},
		{"identity", get(hostLine + "Transfer-Encoding: identity\r\n"), proxy.ErrTransferCoding},
		{"empty coding", get(hostLine + "Transfer-Encoding:\r\n"), proxy.ErrTransferCoding},
		{"two codings", get(hostLine + chunked + chunked), proxy.ErrTransferCoding},
		{"Kelvin sign in chunked", get(hostLine + "Transfer-Encoding: chun\u212aed\r\n"), proxy.ErrTransferCoding},
		{"chunked in HTTP/1.0", "POST /a HTTP/1.0\r\n" + hostLine + chunked + "\r\n", proxy.ErrTransferCoding},
		{"folded line", get(hostLine + "X: 1\r\n 2\r\n"), proxy.ErrFoldedLine},
		{"line folded with a tab", get(hostLine + "X: 1\r\n\t2\r\n"), proxy.ErrFoldedLine},
		{"folded first line", get(" X: 1\r\n" + hostLine), proxy.ErrFoldedLine},
		{"bare LF", get(hostLine + "X: 1\nY: 2\r\n"), proxy.ErrLineBreak},
		{"bare CR", get(hostLine + "X: 1\rY: 2\r\n"), proxy.ErrLineBreak},
		{"CR CR LF", get(hostLine + "X: 1\r\r\n"), proxy.ErrLineBreak},
		{"only LF", "GET /a HTTP/1.1\nHost: " + host + "\n\n", proxy.ErrLineBreak},
		{"NUL in a value", get(hostLine + "X: \x00\r\n"), proxy.ErrNUL},
		{"NUL in the target", line("GET /\x00 HTTP/1.1"), proxy.ErrNUL},
		{"space before the colon", get(hostLine + "Content-Length : 3\r\n"), proxy.ErrFieldName},
		{"no colon", get(hostLine + "X\r\n"), proxy.ErrFieldName},
		{"no name", get(hostLine + ": 1\r\n"), proxy.ErrFieldName},
		{"control character", get(hostLine + "X: \x1b[2J\r\n"), proxy.ErrFieldValue},
		{"DEL", get(hostLine + "X: \x7f\r\n"), proxy.ErrFieldValue},
		{"no Host", get("X: 1\r\n"), proxy.ErrHost},
		{"no header", get(""), proxy.ErrHost},
		{"empty Host", get("Host:\r\n"), proxy.ErrHost},
		{"two equal Hosts", get(hostLine + hostLine), proxy.ErrHost},
		{"foreign Host", get("Host: example.com\r\n"), proxy.ErrHost},
		{"another game host of the same length", get("Host: merged-nms-buth.nomanssky.com\r\n"), proxy.ErrHost},
		{"foreign port", get("Host: " + host + ":444\r\n"), proxy.ErrHost},
		{"Host with a longer name", get("Host: " + host + ".example.com\r\n"), proxy.ErrHost},
		{"long s in Host", get("Host: merged-nm\u017f-auth.nomanssky.com\r\n"), proxy.ErrHost},
		{"three empty lines first", "\r\n\r\n\r\n" + get(hostLine), proxy.ErrStartLine},
		{"LF first", "\n" + get(hostLine), proxy.ErrLineBreak},
		{"CR first", "\r" + get(hostLine), proxy.ErrLineBreak},
		{"space first", " \r\n" + get(hostLine), proxy.ErrFieldName},
		{"two parts", line("GET /a"), proxy.ErrStartLine},
		{"two spaces", line("GET  /a HTTP/1.1"), proxy.ErrVersion},
		{"space in the target", line("GET /a b HTTP/1.1"), proxy.ErrVersion},
		{"bad method", line("G(T /a HTTP/1.1"), proxy.ErrStartLine},
		{"HTTP/2.0", line("PRI * HTTP/2.0"), proxy.ErrVersion},
		{"HTTP/1.2", line("GET /a HTTP/1.2"), proxy.ErrVersion},
		{"lower case version", line("GET /a http/1.1"), proxy.ErrVersion},
		{"absolute target", line("GET https://example.com/ HTTP/1.1"), proxy.ErrTarget},
		{"CONNECT", line("CONNECT " + host + ":443 HTTP/1.1"), proxy.ErrTarget},
		{"CONNECT with a path", line("CONNECT /a HTTP/1.1"), proxy.ErrTarget},
		{"star without OPTIONS", line("GET * HTTP/1.1"), proxy.ErrTarget},
		{"fragment", line("GET /a#b HTTP/1.1"), proxy.ErrTarget},
		{"bad escape", line("GET /%zz HTTP/1.1"), proxy.ErrTarget},
		{"percent sign alone", line("GET /100% HTTP/1.1"), proxy.ErrTarget},
		{"DEL in the target", line("GET /\x7f HTTP/1.1"), proxy.ErrTarget},
		{"control character in the target", line("GET /\x1b HTTP/1.1"), proxy.ErrTarget},
		{"tab in the target", line("GET /\t HTTP/1.1"), proxy.ErrTarget},
		{"forbidden trailer name", get(hostLine + chunked + "Trailer: Content-Length\r\n"), proxy.ErrFraming},
		{"length over the limit", get(hostLine + "Content-Length: 10485761\r\n"), proxy.ErrBodyTooLarge},
		{"length over 64 bits", get(hostLine + "Content-Length: 18446744073709551619\r\n"), proxy.ErrBodyTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := proxy.ReadRequestHead(proxy.NewReader(strings.NewReader(tt.raw)), host)
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			status := http.StatusBadRequest
			if errors.Is(err, proxy.ErrBodyTooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			if got := proxy.ClientStatus(err); got != status {
				t.Errorf("status = %d, want %d", got, status)
			}
		})
	}
}

func TestEmptyServerNameMatchesNothing(t *testing.T) {
	for _, value := range []string{"", ":443", host} {
		raw := "GET / HTTP/1.1\r\nHost: " + value + "\r\n\r\n"
		if _, err := proxy.ReadRequestHead(proxy.NewReader(strings.NewReader(raw)), ""); !errors.Is(err, proxy.ErrHost) {
			t.Errorf("Host %q: error = %v", value, err)
		}
	}
}

// The other tests use the constants. This one pins the values of the specification.
func TestLimits(t *testing.T) {
	if proxy.MaxHeadBytes != 65536 || proxy.MaxBodyBytes != 10485760 || proxy.MaxInformational != 8 {
		t.Errorf("limits = %d, %d, %d", proxy.MaxHeadBytes, proxy.MaxBodyBytes, proxy.MaxInformational)
	}
}

func TestHeadLimit(t *testing.T) {
	const frame = len("GET /a HTTP/1.1\r\n" + hostLine + "X: \r\n\r\n")
	head := func(size int) string {
		return "GET /a HTTP/1.1\r\n" + hostLine + "X: " + strings.Repeat("x", size-frame) + "\r\n\r\n"
	}
	if raw := head(proxy.MaxHeadBytes); written(t, mustRequest(t, raw)) != raw {
		t.Error("a head of exactly the limit changed")
	}
	source := strings.NewReader(head(proxy.MaxHeadBytes+1) + strings.Repeat("y", 1000))
	_, err := proxy.ReadRequestHead(proxy.NewReader(source), host)
	if !errors.Is(err, proxy.ErrHeadTooLarge) || proxy.ClientStatus(err) != http.StatusRequestEntityTooLarge {
		t.Errorf("one byte over the limit: %v, status %d", err, proxy.ClientStatus(err))
	}
	if read := int(source.Size()) - source.Len(); read > proxy.MaxHeadBytes {
		t.Errorf("read %d bytes of a head that is too large", read)
	}
}

// A client that sends a broken head and then waits gets its answer at once.
func TestRefusesBeforeTheHeadIsComplete(t *testing.T) {
	stalled := iotest.ErrReader(errors.New("the reader waited for more"))
	source := io.MultiReader(strings.NewReader("GET /a HTTP/1.1\n"), stalled)
	if _, err := proxy.ReadRequestHead(proxy.NewReader(source), host); !errors.Is(err, proxy.ErrLineBreak) {
		t.Errorf("error = %v", err)
	}
}

func TestInterruptedRequest(t *testing.T) {
	broken := errors.New("connection reset")
	tests := []struct {
		name   string
		source io.Reader
		want   error
		status int
	}{
		{"nothing", strings.NewReader(""), io.EOF, 0},
		{"half a head", strings.NewReader("GET /a HT"), io.ErrUnexpectedEOF, http.StatusBadRequest},
		{"half a body", strings.NewReader(post + "Content-Length: 3\r\n\r\nab"), io.ErrUnexpectedEOF, http.StatusBadRequest},
		{"half a chunk", strings.NewReader(post + chunked + "\r\n3\r\nab"), io.ErrUnexpectedEOF, http.StatusBadRequest},
		{"a broken connection", io.MultiReader(strings.NewReader("GET"), iotest.ErrReader(broken)), broken, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := readRequest(proxy.NewReader(tt.source))
			if !errors.Is(err, tt.want) || proxy.ClientStatus(err) != tt.status {
				t.Errorf("error = %v, status %d; want %v, %d", err, proxy.ClientStatus(err), tt.want, tt.status)
			}
		})
	}
}

// AC-27 and AC-11.
func TestRequestKeepsItsBytes(t *testing.T) {
	odd := "user-agent: x\r\nX-Zed:1\r\nx-lower_Name: \t 2 \t\r\nX-Zed: \xff\r\nAccept:\r\nACCEPT: */*\r\n"
	for _, raw := range []string{
		"GET /a?b=%20c HTTP/1.1\r\n" + odd + hostLine + "\r\n",
		"GET / HTTP/1.0\r\nhOST:" + strings.ToUpper(host) + ":443\r\n\r\n",
		"OPTIONS * HTTP/1.1\r\n" + hostLine + "\r\n",
		"GET /caf\xc3\xa9/\x80\xff?q=\xe9 HTTP/1.1\r\n" + hostLine + "\r\n",
		post + odd + "cOntent-length: 003\r\n\r\na\x00\n",
		post + "tRansfer-encoding:  CHUNKED \r\n" + odd + "\r\n3\r\nabc\r\n0\r\n\r\n",
		post + chunked + "\r\n0\r\n\r\n",
		post + chunked + "\r\n1a\r\nabcdefghijklmnopqrstuvwxyz\r\n0\r\n\r\n",
	} {
		if got := written(t, mustRequest(t, raw)); got != raw {
			t.Errorf("wrote %q\nwant  %q", got, raw)
		}
	}
}

func TestRequestFields(t *testing.T) {
	req := mustRequest(t, "POST /Steam?a=1 HTTP/1.1\r\n"+hostLine+"Content-Length: 2\r\n\r\nhi")
	if req.Method != http.MethodPost || req.Target != "/Steam?a=1" || string(req.Body) != "hi" || req.Close {
		t.Errorf("request = %+v", req)
	}
	if !mustRequest(t, "GET / HTTP/1.1\r\n"+hostLine+"Connection: x, Close\r\n\r\n").Close {
		t.Error("Connection: close was not noticed")
	}
}

func TestChunkedRequestIsWrittenAgain(t *testing.T) {
	raw := post + chunked + "Trailer: X-Sum\r\n\r\n1;a=b\r\nA\r\n7;\"\x00\"\r\n\r\n0\r\n\r\n\r\n0;last\r\nX-Sum: 1\r\n\r\n"
	want := post + chunked + "Trailer: X-Sum\r\n\r\n8\r\nA\r\n0\r\n\r\n\r\n0\r\n\r\n"
	if got := written(t, mustRequest(t, raw)); got != want {
		t.Errorf("wrote %q\nwant  %q", got, want)
	}
}

func TestMalformedChunks(t *testing.T) {
	for _, body := range []string{"3\nabc\r\n0\r\n\r\n", "3\r\nabcd\r\n0\r\n\r\n", "0x3\r\nabc\r\n0\r\n\r\n", "-1\r\n", "11111111111111111\r\n", "\r\n"} {
		_, err := readRequest(proxy.NewReader(strings.NewReader(post + chunked + "\r\n" + body)))
		if !errors.Is(err, proxy.ErrBody) || proxy.ClientStatus(err) != http.StatusBadRequest {
			t.Errorf("body %q: error = %v", body, err)
		}
	}
}

// net/http ends a trailer section also at a bare LF. A request after such a section is
// ambiguous, so the connection must close.
func TestTrailersCloseTheConnection(t *testing.T) {
	const next = "GET /b HTTP/1.1\r\n" + hostLine + "\r\n"
	for end, want := range map[string]bool{"\r\n": false, "X: 1\r\n\r\n": true, "X: 1\n\n": true, "\n": true} {
		for _, declared := range []string{"", "Trailer: X\r\n"} {
			req := mustRequest(t, post+chunked+declared+"\r\n0\r\n"+end+next)
			if req.Close != (want || declared != "") {
				t.Errorf("end %q, declared %q: Close = %t", end, declared, req.Close)
			}
		}
	}
}

func TestBodyLimit(t *testing.T) {
	full := strings.Repeat("x", proxy.MaxBodyBytes)
	split := func(body string) string {
		half := len(body) / 2
		return fmt.Sprintf("\r\n%x\r\n%s\r\n%x\r\n%s\r\n0\r\n\r\n", half, body[:half], len(body)-half, body[half:])
	}
	get := mustRequest(t, "GET / HTTP/1.1\r\n"+hostLine+"\r\n")
	response := func(raw string) error {
		_, err := proxy.ReadResponse(proxy.NewReader(strings.NewReader("HTTP/1.1 200 OK\r\n"+raw)), get)
		return err
	}
	request := func(raw string) error {
		_, err := readRequest(proxy.NewReader(strings.NewReader(post + raw)))
		return err
	}
	tests := []struct {
		name string
		err  error
		want error
	}{
		{"chunked request at the limit", request(chunked + split(full)), nil},
		{"chunked request over the limit", request(chunked + split(full+"x")), proxy.ErrBodyTooLarge},
		{"length at the limit", request(fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(full), full)), nil},
		{"chunked answer over the limit", response(chunked + split(full+"x")), proxy.ErrBodyTooLarge},
		{"answer without a length at the limit", response("\r\n" + full), nil},
		{"answer without a length over the limit", response("\r\n" + full + "x"), proxy.ErrBodyTooLarge},
		{"answer with a length over the limit", response("Content-Length: 10485761\r\n\r\n"), proxy.ErrBodyTooLarge},
	}
	for _, tt := range tests {
		if !errors.Is(tt.err, tt.want) {
			t.Errorf("%s: error = %v, want %v", tt.name, tt.err, tt.want)
		}
	}
}

func TestTwoRequestsInOneWrite(t *testing.T) {
	requests := []string{
		post + chunked + "\r\n5\r\n\r\n0\r\n\r\n0\r\n\r\n",
		post + "Content-Length: 20\r\n\r\nGET /b HTTP/1.1\r\n\r\n\r",
		"GET /b HTTP/1.1\r\n" + hostLine + "\r\n",
	}
	r := proxy.NewReader(strings.NewReader(strings.Join(requests, "")))
	for _, want := range requests {
		req, err := readRequest(r)
		if err != nil {
			t.Fatal(err)
		}
		if got := written(t, req); got != want {
			t.Errorf("wrote %q\nwant  %q", got, want)
		}
	}
	if _, err := readRequest(r); !errors.Is(err, io.EOF) {
		t.Errorf("after the last request: %v", err)
	}
}

// The client sends its body only after the 100 answer. Both sides are real connections.
func TestExpectContinue(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	deadline := time.Now().Add(10 * time.Second)
	if err := errors.Join(client.SetDeadline(deadline), server.SetDeadline(deadline)); err != nil {
		t.Fatal(err)
	}
	const head = post + "eXpect: 100-Continue\r\nContent-Length: 3\r\n\r\n"
	const interim = "HTTP/1.1 100 Continue\r\n\r\n"
	failed := make(chan error, 1)
	go func() {
		_, err := io.WriteString(client, head)
		got := make([]byte, len(interim))
		_, readErr := io.ReadFull(client, got)
		if string(got) != interim {
			readErr = errors.Join(readErr, fmt.Errorf("client got %q", got))
		}
		_, bodyErr := io.WriteString(client, "abc")
		failed <- errors.Join(err, readErr, bodyErr)
	}()
	received, err := proxy.ReadRequestHead(proxy.NewReader(server), host)
	if err != nil {
		t.Fatal(err)
	}
	req, err := received.ReadBody(server)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-failed; err != nil {
		t.Fatal(err)
	}
	if got := written(t, req); got != head+"abc" {
		t.Errorf("wrote %q", got)
	}
}

type brokenWriter struct{ err error }

func (w brokenWriter) Write([]byte) (int, error) { return 0, w.err }

func TestWriteFailure(t *testing.T) {
	broken := brokenWriter{errors.New("connection reset")}
	raw := post + "Expect: 100-continue\r\nContent-Length: 1\r\n\r\na"
	head, err := proxy.ReadRequestHead(proxy.NewReader(strings.NewReader(raw)), host)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := head.ReadBody(broken); !errors.Is(err, broken.err) || proxy.ClientStatus(err) != 0 {
		t.Errorf("100 Continue: %v", err)
	}
	if _, err := mustRequest(t, raw).WriteTo(broken); !errors.Is(err, broken.err) {
		t.Errorf("WriteTo: %v", err)
	}
}

func TestContinueIsNotSentWithoutNeed(t *testing.T) {
	for _, raw := range []string{
		"POST /a HTTP/1.0\r\n" + hostLine + "Expect: 100-continue\r\nContent-Length: 1\r\n\r\na",
		"GET /a HTTP/1.1\r\n" + hostLine + "Expect: 100-continue\r\n\r\n",
		post + "Content-Length: 1\r\n\r\na",
	} {
		head, err := proxy.ReadRequestHead(proxy.NewReader(strings.NewReader(raw)), host)
		if err != nil {
			t.Fatal(err)
		}
		var client bytes.Buffer
		if _, err := head.ReadBody(&client); err != nil || client.Len() != 0 {
			t.Errorf("%q: sent %q, %v", raw, client.String(), err)
		}
	}
}

// RFC 9112 section 2.2. The empty lines go nowhere, and the bytes after them are still
// read as requests of their own.
func TestEmptyLinesBeforeARequest(t *testing.T) {
	first := post + "Content-Length: 1\r\n\r\na"
	second := "GET /b HTTP/1.1\r\n" + hostLine + "\r\n"
	r := proxy.NewReader(iotest.OneByteReader(strings.NewReader("\r\n" + first + "\r\n\r\n" + second + second + "\r\n")))
	for _, want := range []string{first, second, second} {
		req, err := readRequest(r)
		if err != nil {
			t.Fatal(err)
		}
		if got := written(t, req); got != want {
			t.Errorf("wrote %q\nwant  %q", got, want)
		}
	}
	if _, err := readRequest(r); !errors.Is(err, io.EOF) {
		t.Errorf("an empty line and the end of the connection: %v", err)
	}
	if _, err := readRequest(proxy.NewReader(strings.NewReader("\r"))); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("half an empty line: %v", err)
	}
	if _, err := readRequest(proxy.NewReader(iotest.ErrReader(os.ErrDeadlineExceeded))); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("a silent client: %v", err)
	}
}
