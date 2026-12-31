package proxy_test

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
)

// headEnd is a second way to find the end of a head. It shares no code with the package.
func headEnd(raw []byte) int { return bytes.Index(raw, []byte("\r\n\r\n")) + len("\r\n\r\n") }

// checkHeadBytes proves that an accepted head has no CR, LF or NUL outside a line end.
func checkHeadBytes(t *testing.T, head []byte) {
	t.Helper()
	if len(head) > proxy.MaxHeadBytes {
		t.Fatalf("accepted a head of %d bytes", len(head))
	}
	if rest := bytes.ReplaceAll(head, []byte("\r\n"), nil); bytes.ContainsAny(rest, "\r\n\x00") {
		t.Fatalf("accepted %q", head)
	}
}

// consumed is the number of bytes of raw that the message took.
func consumed(raw []byte, source *bytes.Reader, r *bufio.Reader) int {
	return len(raw) - source.Len() - r.Buffered()
}

func FuzzRequest(f *testing.F) {
	for _, seed := range []string{
		"GET /a?b=c HTTP/1.1\r\nuser-agent: x\r\nX-Zed:1\r\nx-lower_Name: 2\r\n" + hostLine + "X-Zed: 3\r\n\r\n",
		"GET / HTTP/1.0\r\nHost: " + host + ":443\r\nConnection: keep-alive\r\nPragma: no-cache\r\n\r\n",
		"OPTIONS * HTTP/1.1\r\n" + hostLine + "Connection: close\r\n\r\n",
		post + "Expect: 100-continue\r\nContent-Length: 3\r\n\r\nabcGET / HTTP/1.1\r\n" + hostLine + "\r\n",
		post + chunked + "\r\n1;a=b\r\nA\r\n7\r\n\r\n0\r\n\r\n\r\n0\r\nX: 1\r\n\r\nGET / HTTP/1.1\r\n" + hostLine + "\r\n",
		post + chunked + "Trailer: X\r\n\r\n0\r\n\nGET / HTTP/1.1\r\n" + hostLine + "\r\n",
		post + chunked + "\r\n1a\r\nabcdefghijklmnopqrstuvwxyz\r\n0\r\n\r\n",
		post + chunked + "Content-Length: 3\r\n\r\n0\r\n\r\n",
		post + "Content-Length: 3\r\nContent-Length: 4\r\n\r\nabcd",
		post + "Transfer-Encoding: gzip, chunked\r\n\r\n0\r\n\r\n",
		post + "X: 1\r\n folded\r\n\r\n",
		post + "Content-Length : 3\r\n\r\nabc",
		"\r\n" + post + "Content-Length: 2\r\n\r\n\r\n\r\n\r\nGET /\xc3\xa9 HTTP/1.1\r\n" + hostLine + "\r\n\r\n",
		"GET / HTTP/1.1\n" + hostLine + "X: \x00\r\r\n\r\n",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		source := bytes.NewReader(raw)
		r := proxy.NewReader(source)
		slow := proxy.NewReader(iotest.OneByteReader(bytes.NewReader(raw)))
		for start := 0; ; {
			req, err := readRequest(r)
			slowly, slowErr := readRequest(slow)
			if (err == nil) != (slowErr == nil) {
				t.Fatalf("at once: %v, byte by byte: %v", err, slowErr)
			}
			if err != nil {
				return
			}
			end := consumed(raw, source, r)
			out := written(t, req)
			if written(t, slowly) != out || slowly.Close != req.Close {
				t.Fatal("the result depends on the size of the reads")
			}
			checkRequest(t, withoutEmptyLines(raw[start:end]), []byte(out), req)
			if req.Close {
				return
			}
			start = end
		}
	})
}

// withoutEmptyLines drops the at most two empty lines that may come before a request.
func withoutEmptyLines(raw []byte) []byte {
	for range 2 {
		raw = bytes.TrimPrefix(raw, []byte("\r\n"))
	}
	return raw
}

// checkRequest compares the received bytes, the written bytes, and what net/http reads
// from the written bytes.
func checkRequest(t *testing.T, raw, out []byte, req *proxy.Request) {
	t.Helper()
	size := headEnd(raw)
	checkHeadBytes(t, raw[:size])
	if headEnd(out) != size || !bytes.Equal(out[:size], raw[:size]) {
		t.Fatalf("head %q was written as %q", raw[:size], out)
	}
	r := bufio.NewReader(bytes.NewReader(out))
	parsed, err := http.ReadRequest(r)
	if err != nil {
		t.Fatalf("net/http refuses %q: %v", out, err)
	}
	body, err := io.ReadAll(parsed.Body)
	if err != nil || !bytes.Equal(body, req.Body) {
		t.Fatalf("body of %q = %q, %v; want %q", out, body, err, req.Body)
	}
	if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("bytes after the message in %q", out)
	}
	if parsed.Method != req.Method || parsed.RequestURI != req.Target || strings.TrimSuffix(strings.ToLower(parsed.Host), ":443") != host {
		t.Fatalf("%q was read as %s %s for %s", out, parsed.Method, parsed.RequestURI, parsed.Host)
	}
	if !req.Close && parsed.TransferEncoding != nil && !bytes.HasSuffix(raw, []byte("\r\n\r\n")) {
		t.Fatalf("the connection stays open after %q", raw)
	}
	if parsed.TransferEncoding == nil && !bytes.Equal(out, raw) {
		t.Fatalf("%q was written as %q", raw, out)
	}
}

func FuzzResponse(f *testing.F) {
	const ok = "HTTP/1.1 200 OK\r\n"
	for _, seed := range []string{
		ok + "server: x\r\nSet-Cookie: b\r\nset-cookie: a\r\nContent-Length: 2\r\n\r\nhi",
		ok + chunked + "\r\n9;a=b\r\nA\r\n0\r\n\r\nB\r\n0\r\nX: 1\r\n\r\n",
		ok + "Content-Length: 9\r\n" + chunked + "\r\n1\r\nA\r\n0\r\n\r\n",
		ok + "Connection: close\r\n\r\nfirst\r\n\r\nsecond",
		"HTTP/1.0 200\r\nPragma: no-cache\r\n\r\nx",
		"HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 103 Early Hints\r\nLink: x\r\n\r\n" + ok + "\r\nx",
		"HTTP/1.1 204 No Content\r\nContent-Length: 5\r\n\r\n",
		"HTTP/1.1 304 Not Modified\r\nContent-Length: 5\r\n" + chunked + "\r\n",
		"HTTP/1.1 101 Switching Protocols\r\nUpgrade: x\r\n\r\n",
		ok + "Content-Length: 1\r\nContent-Length: 1\r\n\r\nx",
		"HTTP/1.1 200 OK\nX: \x00\r\n 1\r\r\n\r\n",
	} {
		f.Add([]byte(seed), false)
		f.Add([]byte(seed), true)
	}
	f.Fuzz(func(t *testing.T, raw []byte, isHead bool) {
		method := http.MethodGet
		if isHead {
			method = http.MethodHead
		}
		req := mustRequest(t, method+" / HTTP/1.1\r\n"+hostLine+"\r\n")
		response, err := proxy.ReadResponse(proxy.NewReader(bytes.NewReader(raw)), req)
		slowly, slowErr := proxy.ReadResponse(proxy.NewReader(iotest.OneByteReader(bytes.NewReader(raw))), req)
		if (err == nil) != (slowErr == nil) {
			t.Fatalf("at once: %v, byte by byte: %v", err, slowErr)
		}
		if err != nil {
			return
		}
		out := written(t, response)
		if written(t, slowly) != out {
			t.Fatal("the result depends on the size of the reads")
		}
		checkResponse(t, finalAnswer(t, raw), []byte(out), method, response)
	})
}

// finalAnswer drops the informational answers in front of the final one.
func finalAnswer(t *testing.T, raw []byte) []byte {
	t.Helper()
	for {
		size := headEnd(raw)
		checkHeadBytes(t, raw[:size])
		if raw[len("HTTP/1.1 ")] != '1' {
			return raw
		}
		raw = raw[size:]
	}
}

// linesWithoutLength returns the lines of a head, and those of them that are not a
// Content-Length.
func linesWithoutLength(head []byte) (all, others []string) {
	all = strings.Split(strings.TrimSuffix(string(head), "\r\n\r\n"), "\r\n")
	for _, line := range all {
		if !strings.HasPrefix(strings.ToLower(line), "content-length:") {
			others = append(others, line)
		}
	}
	return all, others
}

// checkResponse compares the received lines, the written lines, and what net/http reads
// from the written bytes.
func checkResponse(t *testing.T, raw, out []byte, method string, response *proxy.Response) {
	t.Helper()
	gotAll, got := linesWithoutLength(out[:headEnd(out)])
	wantAll, want := linesWithoutLength(raw[:headEnd(raw)])
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("lines %q were written as %q", want, got)
	}
	r := bufio.NewReader(bytes.NewReader(out))
	parsed, err := http.ReadResponse(r, &http.Request{Method: method})
	if err != nil {
		t.Fatalf("net/http refuses %q: %v", out, err)
	}
	body, err := io.ReadAll(parsed.Body)
	if err != nil || !bytes.Equal(body, response.Body) || parsed.StatusCode != response.StatusCode {
		t.Fatalf("%q was read as %d %q, %v", out, parsed.StatusCode, body, err)
	}
	if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("bytes after the message in %q", out)
	}
	isChunked := parsed.TransferEncoding != nil
	hadLength := len(wantAll) > len(want)
	mayHaveBody := method != http.MethodHead && parsed.StatusCode != http.StatusNoContent && parsed.StatusCode != http.StatusNotModified
	if hasLength := len(gotAll) > len(got); hasLength != (!isChunked && (hadLength || mayHaveBody)) {
		t.Fatalf("Content-Length: received %t, written %t in %q", hadLength, hasLength, out)
	}
	if hadLength && !isChunked && strings.Join(gotAll, "\n") != strings.Join(wantAll, "\n") {
		t.Fatalf("lines %q were written as %q", wantAll, gotAll)
	}
}
