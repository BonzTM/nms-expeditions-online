package proxy_test

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
)

const (
	login = `{"zeta":1,"id":76561198000000001234,"r":1.10,"settings":{"seasonData":{"currentSeason":1,"Hash":2,` +
		`"StartDate":3,"EndDate":4,"nextSeason":5,"nextStartDate":6,"other":1e2}},"n":"\u00e9"}`
	patchedLogin = `{"zeta":1,"id":76561198000000001234,"r":1.10,"settings":{"seasonData":{"currentSeason":7,"Hash":9007199254740995,` +
		`"StartDate":1000,"EndDate":2000,"nextSeason":0,"nextStartDate":0,"other":1e2}},"n":"\u00e9"}`
	emptyLogin = "POST /Steam HTTP/1.1\r\nHost: " + core.HostAuth + "\r\nContent-Length: 0\r\n\r\n"
)

func compress(t *testing.T, newWriter func(io.Writer) io.WriteCloser, text string) string {
	t.Helper()
	var out bytes.Buffer
	w := newWriter(&out)
	if _, err := io.WriteString(w, text); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func gzipped(t *testing.T, text string) string {
	t.Helper()
	return compress(t, func(w io.Writer) io.WriteCloser { return gzip.NewWriter(w) }, text)
}

func zlibbed(t *testing.T, text string) string {
	t.Helper()
	return compress(t, func(w io.Writer) io.WriteCloser { return zlib.NewWriter(w) }, text)
}

func deflated(t *testing.T, text string) string {
	t.Helper()
	return compress(t, func(w io.Writer) io.WriteCloser {
		fw, err := flate.NewWriter(w, flate.BestSpeed)
		if err != nil {
			t.Fatal(err)
		}
		return fw
	}, text)
}

func wantBody(t *testing.T, g got, body string) {
	t.Helper()
	if g.status != http.StatusOK || g.body != body {
		t.Fatalf("answer = %d %.200q, want 200 %.200q", g.status, g.body, body)
	}
	if length := strconv.Itoa(len(body)); g.header.Get("Transfer-Encoding") == "" && g.header.Get("Content-Length") != length {
		t.Errorf("Content-Length = %q, want %s", g.header.Get("Content-Length"), length)
	}
}

// AC-9: the other header lines of the real server stay, byte for byte.
func TestSeasonReplacesTheRealAnswer(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	tail := fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(expeditionBody), expeditionBody)
	tests := []struct{ name, target, real, want string }{
		{
			"error with a coding", "/season",
			"HTTP/1.1 403 Forbidden\r\nx-real: yes\r\nETag:abc\r\ncontent-encoding: gzip\r\nCONTENT-length: 2\r\nContent-Type: text/x\r\nx-real: 2\r\n\r\n{}",
			"HTTP/1.1 200 OK\r\nx-real: yes\r\nETag:abc\r\nContent-Type: text/x\r\nx-real: 2\r\n" + tail,
		},
		{
			"query and chunked", "/season?platform=steam", chunks("X-Real: yes\r\n", "old").first,
			"HTTP/1.1 200 OK\r\nContent-Type: application/json; charset=utf-8\r\nX-Real: yes\r\n" + tail,
		},
		{
			"304", "/season?304", "HTTP/1.1 304 Not Modified\r\nETag: a\r\n\r\n",
			"HTTP/1.1 200 OK\r\nContent-Type: application/json; charset=utf-8\r\nETag: a\r\n" + tail,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u.set(tt.target, raw(tt.real))
			if g := p.ask(t, core.HostStatic, request("GET", tt.target, core.HostStatic)); g.raw != tt.want {
				t.Errorf("answer %q\nwant   %q", g.raw, tt.want)
			}
		})
	}
	p.wait(t, "[INTERCEPTED] /season")
}

func TestSeasonAnswersAloneWhenTheRealServerFails(t *testing.T) {
	t.Parallel()
	want := fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: application/json; charset=utf-8\r\nContent-Length: %d\r\n\r\n%s",
		len(expeditionBody), expeditionBody)
	for name, a := range map[string]*answer{
		"silent": {stall: true}, "slow": {first: "HTTP/1.1 200 OK\r\n\r\n", drip: true},
		"closed": {}, "bad": {first: "nonsense\r\n\r\n"}, "down": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := newUpstream(t)
			p := startProxy(t, u, func(c *proxy.GameConfig) { c.Upstream.Timeouts.Season = 200 * time.Millisecond })
			if a == nil {
				u.close()
			} else {
				u.set("/season", *a)
			}
			if g := p.ask(t, core.HostStatic, request("GET", "/season", core.HostStatic)); g.raw != want {
				t.Errorf("answer %q\nwant   %q", g.raw, want)
			}
			if problems := p.problems(); len(problems) != 1 || !strings.HasPrefix(problems[0], "[WARN] /season") {
				t.Errorf("lines = %q", problems)
			}
		})
	}
}

func TestOnlyTheTwoAnswersChange(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	for _, tt := range []struct{ name, target string }{
		{core.HostStatic, "/seasons"},
		{core.HostStatic, "/x/season"},
		{core.HostStatic, "/Season"},
		{core.HostStatic, "/season/"},
		{core.HostStatic, "//season"},
		{core.HostDiscovery, "/season"},
		{core.HostAuth, "/season"},
		{core.HostStatic, "/Steam"},
		{core.HostAuth, "/steam"},
		{core.HostAuth, "/x?/Steam"},
	} {
		u.set(tt.target, reply(login))
		wantBody(t, p.ask(t, tt.name, request("GET", tt.target, tt.name)), login)
	}
}

// AC-9 and AC-10: HEAD has the headers and no body, and the connection stays usable.
func TestInterceptedHeadHasNoBody(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	u.set("/next", reply("next"))
	u.set("/season", raw("HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\n"))
	u.set("/Steam", raw("HTTP/1.1 200 OK\r\nX: 1\r\nContent-Length: 5\r\n\r\n"))
	for name, tt := range map[string]struct{ target, want string }{
		core.HostStatic: {"/season", fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: application/json; charset=utf-8\r\nContent-Length: %d\r\n\r\n", len(expeditionBody))},
		core.HostAuth:   {"/Steam", "HTTP/1.1 200 OK\r\nX: 1\r\nContent-Length: 5\r\n\r\n"},
	} {
		c := p.dial(t, name)
		if g := c.ask(request("HEAD", tt.target, name)); g.raw != tt.want {
			t.Errorf("answer %q\nwant   %q", g.raw, tt.want)
		}
		wantBody(t, c.ask(request("GET", "/next", name)), "next")
	}
	if problems := p.problems(); len(problems) != 0 {
		t.Errorf("lines = %q", problems)
	}
}

// AC-10 and AC-29.
func TestLoginIsPatched(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	zip := gzipped(t, login)
	for name, a := range map[string]answer{
		"plain":          reply(login, "X-Real: yes"),
		"identity":       reply(login, "X-Real: yes", "Content-Encoding: Identity"),
		"chunked":        chunks("X-Real: yes\r\n", login[:50], login[50:]),
		"gzip":           reply(zip, "X-Real: yes", "Content-Encoding: gzip"),
		"x-gzip":         reply(zip, "X-Real: yes", "Content-Encoding: x-gzip"),
		"gzip members":   reply(gzipped(t, login[:9])+gzipped(t, login[9:]), "X-Real: yes", "content-encoding: GZip"),
		"chunked gzip":   chunks("X-Real: yes\r\nContent-Encoding: gzip\r\n", zip),
		"deflate":        reply(zlibbed(t, login), "X-Real: yes", "Content-Encoding: deflate"),
		"raw deflate":    reply(deflated(t, login), "X-Real: yes", "Content-Encoding: deflate"),
		"without length": raw("HTTP/1.1 200 OK\r\nX-Real: yes\r\n\r\n" + login),
		"status 201":     raw("HTTP/1.1 201 Created\r\nX-Real: yes\r\n\r\n" + login),
	} {
		t.Run(name, func(t *testing.T) {
			u.set("/Steam?a=1", a)
			sent := request("POST", "/Steam?a=1", core.HostAuth, "accept-ENCODING: gzip, br", "Content-Length: 2") + "{}"
			g := p.ask(t, core.HostAuth, sent)
			wantBody(t, g, patchedLogin)
			if g.header.Get("X-Real") != "yes" || g.header.Get("Content-Encoding") != "" || g.header.Get("Transfer-Encoding") != "" {
				t.Errorf("headers = %v", g.header)
			}
			if got := u.received(); got[len(got)-1] != sent {
				t.Errorf("upstream got %q\nwant         %q", got[len(got)-1], sent)
			}
		})
	}
}

func TestLoginThatCannotBePatchedStaysOriginal(t *testing.T) {
	t.Parallel()
	zip := gzipped(t, login)
	tests := []struct{ name, body, encoding, status string }{
		{"no JSON", "not json", "", "200 OK"},
		{"no season", `{"settings":{}}`, "", "200 OK"},
		{"list", "[1]", "", "200 OK"},
		{"error", `{"error":1}`, "", "401 Unauthorized"},
		{"brotli", login, "br", "200 OK"},
		{"two codings", zip, "gzip, gzip", "200 OK"},
		{"truncated", zip[:len(zip)-9], "gzip", "200 OK"},
		{"damaged", "damaged", "gzip", "200 OK"},
		{"data after gzip", zip + "x", "gzip", "200 OK"},
		{"data after deflate", zlibbed(t, login) + "x", "deflate", "200 OK"},
		{"empty gzip", "", "gzip", "200 OK"},
		{"bomb", gzipped(t, login+strings.Repeat(" ", proxy.MaxBodyBytes)), "gzip", "200 OK"},
		{"bomb in two members", gzipped(t, login) + gzipped(t, strings.Repeat(" ", proxy.MaxBodyBytes)), "gzip", "200 OK"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u := newUpstream(t)
			p := startProxy(t, u)
			real := fmt.Sprintf("HTTP/1.1 %s\r\nContent-Encoding: %s\r\nx: 1\r\nContent-Length: %d\r\n\r\n%s", tt.status, tt.encoding, len(tt.body), tt.body)
			u.set("/Steam", raw(real))
			if g := p.ask(t, core.HostAuth, emptyLogin); g.raw != real {
				t.Errorf("answer %.300q\nwant   %.300q", g.raw, real)
			}
			if problems := p.problems(); len(problems) != 1 || !strings.HasPrefix(problems[0], "[WARN] The login answer") {
				t.Errorf("lines = %q", problems)
			}
		})
	}
}

// AC-10: 200 MiB of zeros must not reach the memory. The answer has less than 1 MiB.
func TestCompressedAnswerCannotFillTheMemory(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	bomb := strings.Repeat(gzipped(t, strings.Repeat("\x00", 1<<20)), 200)
	u.set("/Steam", reply(bomb, "Content-Encoding: gzip"))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	wantBody(t, p.ask(t, core.HostAuth, emptyLogin), bomb)
	runtime.ReadMemStats(&after)
	if used := (after.TotalAlloc - before.TotalAlloc) >> 20; used > 80 {
		t.Errorf("allocated %d MiB in total", used)
	}
}

// rawCase is one exchange without interception. An empty want means unchanged bytes.
type rawCase struct{ name, sent, wantSent, real, wantReal string }

func rawCases() []rawCase {
	const odd = "user-agent: Test/1\r\nX-Zed:1\r\nx-lower_Name: \t2 \r\nAccept: */*\r\nX-Zed: again\r\nX-Latin: \xe9\r\nX-Empty:  \r\nx-ZED:\r\n"
	const oddAnswer = "server: x\r\nSet-Cookie: b\r\nx-lower_Name:  1 \r\nset-cookie: a\r\nDate:\r\nX-Latin: \xe9\r\n"
	post := func(headers string) string {
		return "POST /x?q=%20&b=1 HTTP/1.1\r\n" + odd + "hOST:" + core.HostDiscovery + "\r\n" + headers + "\r\n"
	}
	return []rawCase{
		{name: "order, case and repeated names", sent: post("content-LENGTH: 6\r\n") + "\x00\r\n\xff0\n", real: "HTTP/1.1 299 Odd  Reason\r\n" + oddAnswer + "content-length: 2\r\n\r\nhi"},
		{name: "no reason", sent: "GET //a/../b?q=%20&x=1 HTTP/1.1\r\nHost: " + core.HostDiscovery + "\r\n\r\n", real: "HTTP/1.1 404\r\nContent-Length: 0\r\n\r\n"},
		{name: "chunked", sent: post("TRANSFER-encoding: Chunked\r\nX-After: 1\r\n") + "3\r\nabc\r\n0\r\n\r\n", real: "HTTP/1.1 200 OK\r\ntransfer-ENCODING: chunked\r\n" + oddAnswer + "\r\n9\r\nA\r\n0\r\n\r\nB\r\n0\r\n\r\n"},
		{
			name: "extensions and trailers go away",
			sent: post(chunked) + "9;ext=1\r\nA\r\n0\r\n\r\nB\r\n1\r\nC\r\n0\r\nX-T: 1\r\n\r\n", wantSent: post(chunked) + "a\r\nA\r\n0\r\n\r\nBC\r\n0\r\n\r\n",
			real: "HTTP/1.1 200 OK\r\n" + chunked + "\r\n1;a=b\r\nh\r\n1\r\ni\r\n0\r\nX-T: 1\r\n\r\n", wantReal: "HTTP/1.1 200 OK\r\n" + chunked + "\r\n2\r\nhi\r\n0\r\n\r\n",
		},
		{name: "answer without a length", sent: post(""), real: "HTTP/1.1 200 OK\r\n" + oddAnswer + "\r\nno length", wantReal: "HTTP/1.1 200 OK\r\n" + oddAnswer + "Content-Length: 9\r\n\r\nno length"},
		{name: "answer with length and chunked", sent: post(""), real: "HTTP/1.1 200 OK\r\nA: 1\r\nContent-Length: 9\r\n" + chunked + "B: 2\r\n\r\n2\r\nhi\r\n0\r\n\r\n", wantReal: "HTTP/1.1 200 OK\r\nA: 1\r\n" + chunked + "B: 2\r\n\r\n2\r\nhi\r\n0\r\n\r\n"},
		{name: "HEAD", sent: "HEAD /x HTTP/1.1\r\nhost: " + core.HostDiscovery + "\r\n\r\n", real: "HTTP/1.1 200 OK\r\nContent-Length: 5\r\nx: 1\r\n\r\n"},
		{name: "204", sent: post("Content-Length: 0\r\n"), real: "HTTP/1.1 204 No Content\r\nx: 1\r\n\r\n"},
		{name: "304", sent: post(""), real: "HTTP/1.1 304 Not Modified\r\neTag: \"a\"\r\nContent-Length: 5\r\n\r\n"},
	}
}

// The Python version refused or changed some of these.
func unusualRequests() []string {
	parts := "--b\r\nContent-Type: text/plain\r\n\r\none\r\n--b--\r\n"
	inner := "Subject: x\r\n\r\nbody"
	withBody := func(contentType, body string) string {
		return request("POST", "/x", core.HostDiscovery, "Content-Type: "+contentType, fmt.Sprintf("Content-Length: %d", len(body))) + body
	}
	many := make([]string, 1000)
	for i := range many {
		many[i] = fmt.Sprintf("x-%d: %d", i, i)
	}
	return []string{
		withBody("multipart/form-data; boundary=b", parts), withBody("multipart/mixed; boundary=b", parts),
		withBody("multipart/form-data", "no boundary"), withBody("message/rfc822", inner),
		request("PROPFIND", "/x", core.HostDiscovery), request("M-SEARCH", "/x", core.HostDiscovery),
		request("get", "/x", core.HostDiscovery), request("X!#$%&'*+.^_`|~1", "/x", core.HostDiscovery),
		request("GET", "/x", core.HostDiscovery, many...), request("GET", "/x\xe9\xc2\x9b", core.HostDiscovery),
	}
}

func TestUnusualRequestsAreForwarded(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	u.set("/x", reply("ok"))
	u.set("/x\xe9\xc2\x9b", reply("ok"))
	c := p.dial(t, core.HostDiscovery)
	for i, sent := range unusualRequests() {
		wantBody(t, c.ask(sent), "ok")
		if got := u.received(); len(got) != i+1 || got[i] != sent {
			t.Errorf("upstream got %.300q\nwant         %.300q", got[len(got)-1], sent)
		}
	}
	// An empty line before a request is ignored, and the real server does not get it.
	next := request("GET", "/x", core.HostDiscovery)
	wantBody(t, c.ask("\r\n"+next), "ok")
	if got := u.received(); got[len(got)-1] != next {
		t.Errorf("upstream got %q", got[len(got)-1])
	}
}

func TestInformationalAnswerIsNeverTheFinalOne(t *testing.T) {
	const early = "HTTP/1.1 103 Early Hints\r\nLink: x\r\n\r\n"
	u := newUpstream(t)
	p := startProxy(t, u)
	real := reply("ok", "x: 1").first
	u.set("/x", raw("HTTP/1.1 100 Continue\r\n\r\n"+early+early+real))
	u.set("/season", raw(early+"HTTP/1.1 200 OK\r\nx: 1\r\nContent-Length: 0\r\n\r\n"))
	u.set("/only", raw(early))
	c := p.dial(t, core.HostStatic)
	if g := c.ask(request("GET", "/x", core.HostStatic)); g.raw != real {
		t.Errorf("answer = %q", g.raw)
	}
	if g := c.ask(request("GET", "/season", core.HostStatic)); g.body != expeditionBody || g.header.Get("X") != "1" {
		t.Errorf("answer = %q", g.raw)
	}
	if g := c.ask(request("GET", "/only", core.HostStatic)); g.status != http.StatusBadGateway {
		t.Errorf("answer = %q", g.raw)
	}
}

// dataRecords counts the TLS records with data that arrive. In TLS 1.2 each write makes at
// least one.
type dataRecords struct {
	net.Conn
	header []byte
	skip   int
	count  int
}

func (d *dataRecords) Read(data []byte) (int, error) {
	n, err := d.Conn.Read(data)
	for _, b := range data[:n] {
		if d.skip > 0 {
			d.skip--
			continue
		}
		if d.header = append(d.header, b); len(d.header) == 5 {
			if d.header[0] == 23 {
				d.count++
			}
			d.skip, d.header = int(d.header[3])<<8|int(d.header[4]), nil
		}
	}
	return n, err
}

// Two small writes on a connection that stays open can cost 40 ms: the second one waits
// for the delayed acknowledgement of the first.
func TestSmallAnswerIsOneWrite(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	u.set("/x", reply("ok"))
	u.set("/chunked", chunks("", "ok"))
	records := &dataRecords{Conn: dialRaw(t, p.address)}
	c := newClient(t, tls.Client(records, &tls.Config{ServerName: core.HostStatic, RootCAs: p.roots, MaxVersion: tls.VersionTLS12}))
	for i, path := range []string{"/x", "/chunked", "/season"} {
		c.ask(request("GET", path, core.HostStatic))
		if records.count != i+1 {
			t.Errorf("%s: %d records after %d answers", path, records.count, i+1)
		}
	}
}

// Many requests with a full body must not stay in the memory while the servers are slow.
func TestSentBodyLeavesTheMemory(t *testing.T) {
	const count = 8
	u := newUpstream(t)
	u.discard = true
	u.set("/x", answer{stall: true})
	p := startProxy(t, u)
	sent := request("POST", "/x", core.HostStatic, fmt.Sprintf("Content-Length: %d", proxy.MaxBodyBytes)) + strings.Repeat("a", proxy.MaxBodyBytes)
	for range count {
		p.dial(t, core.HostStatic).send(sent)
	}
	eventually(t, "all requests", func() bool { return len(u.received()) == count })
	var memory runtime.MemStats
	eventually(t, "a small heap", func() bool {
		runtime.GC()
		runtime.ReadMemStats(&memory)
		return memory.HeapAlloc < 3*proxy.MaxBodyBytes
	})
	runtime.KeepAlive(sent)
}

// rawDifferences sends the cases through a proxy at address and compares both sides.
func rawDifferences(t *testing.T, u *fakeUpstream, dial func() *client) []string {
	t.Helper()
	var different []string
	for _, tt := range rawCases() {
		wantSent, wantReal := tt.wantSent, tt.wantReal
		if wantSent == "" {
			wantSent = tt.sent
		}
		if wantReal == "" {
			wantReal = tt.real
		}
		u.set(target(tt.sent), raw(tt.real))
		c := dial()
		answer := c.ask(tt.sent).raw
		_ = c.conn.Close()
		if requests := u.received(); requests[len(requests)-1] != wantSent {
			different = append(different, fmt.Sprintf("%s: upstream got %q\nwant %q", tt.name, requests[len(requests)-1], wantSent))
		}
		if answer != wantReal {
			different = append(different, fmt.Sprintf("%s: client got %q\nwant %q", tt.name, answer, wantReal))
		}
	}
	return different
}

// AC-27 and AC-11.
func TestForwardedBytesDoNotChange(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	for _, difference := range rawDifferences(t, u, func() *client { return p.dial(t, core.HostDiscovery) }) {
		t.Error(difference)
	}
	if u.connected() != len(rawCases()) {
		t.Errorf("%d connections for %d requests", u.connected(), len(rawCases()))
	}
	for i, name := range u.names {
		if name != core.HostDiscovery || u.protocols[i] != "http/1.1" {
			t.Errorf("connection %d has the name %q and the protocol %q", i, name, u.protocols[i])
		}
	}
}

// AC-27 must fail on a proxy of net/http. This is the control for the test above.
func TestReverseProxyChangesTheBytes(t *testing.T) {
	u := newUpstream(t)
	roots, certificate := issue(t, core.GameHosts()...)
	real := &url.URL{Scheme: "https", Host: fmt.Sprintf("127.0.0.1:%d", u.port)}
	server := &http.Server{
		ReadHeaderTimeout: waitLimit,
		Handler: &httputil.ReverseProxy{
			Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(real); r.Out.Host = r.In.Host },
			Transport: &http.Transport{
				TLSClientConfig:   &tls.Config{RootCAs: u.roots, ServerName: core.HostDiscovery},
				DisableKeepAlives: true, DisableCompression: true,
			},
		},
	}
	listener := listen(t)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if err := server.Serve(tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{certificate}})); !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("Serve: %v", err)
		}
	}()
	defer func() { _ = server.Close(); <-stopped }()
	different := rawDifferences(t, u, func() *client {
		return dialTLS(t, listener.Addr().String(), &tls.Config{ServerName: core.HostDiscovery, RootCAs: roots})
	})
	for _, want := range []string{"order, case and repeated names: upstream", "order, case and repeated names: client"} {
		if !slices.ContainsFunc(different, func(line string) bool { return strings.HasPrefix(line, want) }) {
			t.Errorf("no difference for %q in %d differences", want, len(different))
		}
	}
}

func TestKeepAlive(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	u.set("/a", reply("first"))
	u.set("/b", raw("HTTP/1.1 200 OK\r\n\r\nno length"))
	u.set("/c", chunks("", "A\r\n0\r\n\r\nB", "end"))
	u.set("/204", raw("HTTP/1.1 204 No Content\r\n\r\n"))
	u.set("/304", raw("HTTP/1.1 304 Not Modified\r\nContent-Length: 5\r\n\r\n"))
	c := p.dial(t, core.HostStatic)
	get := func(target string) string { return request("GET", target, core.HostStatic) }
	for range 2 {
		wantBody(t, c.ask(request("POST", "/a", core.HostStatic, "Content-Length: 3")+"abc"), "first")
		wantBody(t, c.ask(get("/b")), "no length")
		if g := c.ask(get("/c")); g.body != "A\r\n0\r\n\r\nBend" {
			t.Errorf("chunked body = %q", g.body)
		}
		if a, b := c.ask(get("/204")), c.ask(get("/304")); a.status != 204 || b.status != 304 {
			t.Errorf("status = %d, %d", a.status, b.status)
		}
	}
	// Two requests in one write.
	c.send(request("POST", "/a", core.HostStatic, "Content-Length: 4") + "body" + get("/b"))
	wantBody(t, c.receive("POST"), "first")
	wantBody(t, c.receive("GET"), "no length")
	if requests := u.received(); len(requests) != u.connected() || len(requests) != 12 {
		t.Errorf("%d requests on %d connections", len(requests), u.connected())
	}
}

func TestConnectionCloseEndsTheConnection(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	u.set("/open", reply("bye", "Connection: keep-alive"))
	u.set("/closed", reply("bye", "Connection: x, Close"))
	u.set("/closed-without-length", raw("HTTP/1.1 200 OK\r\nConnection: close\r\n\r\nbye"))
	u.set("/season", reply("", "Connection: close"))
	for sent, end := range map[string]string{
		request("GET", "/open", core.HostStatic, "Connection: close"):           "\r\n\r\nbye",
		"GET /open HTTP/1.0\r\nHost: " + core.HostStatic + "\r\n\r\n":           "\r\n\r\nbye",
		request("GET", "/closed", core.HostStatic):                              "\r\n\r\nbye",
		request("GET", "/closed-without-length", core.HostStatic):               "\r\n\r\nbye",
		request("GET", "/season", core.HostStatic):                              expeditionBody,
		request("GET", "/season", core.HostStatic, "Connection: close", "a: b"): expeditionBody,
	} {
		c := p.dial(t, core.HostStatic)
		c.send(sent)
		if got := c.readToEnd(); !strings.HasSuffix(got, end) {
			t.Errorf("%q: got %q", sent, got)
		}
	}
}

func TestExpectContinueOverTheWire(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	u.set("/x", reply("done"))
	head := request("POST", "/x", core.HostStatic, "Expect: 100-continue", "Content-Length: 3")
	c := p.dial(t, core.HostStatic)
	c.send(head)
	const interim = "HTTP/1.1 100 Continue\r\n\r\n"
	first := make([]byte, len(interim))
	if _, err := io.ReadFull(c.r, first); err != nil || string(first) != interim {
		t.Fatalf("first answer = %q, %v", first, err)
	}
	c.send("abc")
	wantBody(t, c.receive("POST"), "done")
	if got := u.received(); !slices.Equal(got, []string{head + "abc"}) {
		t.Errorf("upstream got %q", got)
	}
}

// AC-28. The client reads the refusal although its request was not read completely.
func TestRefusedRequestReachesNoServer(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	u.set("/ok", reply("ok"))
	post := func(headers ...string) string { return request("POST", "/x?t=SECRET", core.HostStatic, headers...) }
	over := strings.Repeat("a", proxy.MaxBodyBytes+1)
	tests := []struct {
		name, sent string
		status     string
	}{
		{"two lengths", post("Content-Length: 1", "Content-Length: 2") + "ab", "400 Bad Request"},
		{"length and chunked", post("Content-Length: 1", "Transfer-Encoding: chunked") + "0\r\n\r\n", "400 Bad Request"},
		{"negative length", post("Content-Length: -1"), "400 Bad Request"},
		{"other coding", post("Transfer-Encoding: gzip"), "400 Bad Request"},
		{"negative chunk", post("Transfer-Encoding: chunked") + "-1\r\n", "400 Bad Request"},
		{"long chunk", post("Transfer-Encoding: chunked") + "2\r\nabc\r\n0\r\n\r\n", "400 Bad Request"},
		{"no colon", post("no colon here", "X: 1"), "400 Bad Request"},
		{"HTTP/0.9", "GET /x\r\n\r\n", "400 Bad Request"},
		{"bare LF", post("X: 1\nY: 2"), "400 Bad Request"},
		{"NUL", post("X: \x00"), "400 Bad Request"},
		{"foreign Host", request("GET", "/x", core.HostAuth), "400 Bad Request"},
		{"second Host", post("Host: " + core.HostStatic), "400 Bad Request"},
		{"space in the target", request("GET", "/a b?t=SECRET", core.HostStatic), "400 Bad Request"},
		{"large head", post("X: " + strings.Repeat("x", proxy.MaxHeadBytes)), "413 Request Entity Too Large"},
		{"large body", post(fmt.Sprintf("Content-Length: %d", len(over))) + over, "413 Request Entity Too Large"},
		{"large chunked body", post("Transfer-Encoding: chunked") + fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(over), over), "413 Request Entity Too Large"},
	}
	for i, tt := range tests {
		c := p.dial(t, core.HostStatic)
		c.send(tt.sent + strings.Repeat("rest", 10))
		if got, want := c.readToEnd(), "HTTP/1.1 "+tt.status+"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"; got != want {
			t.Errorf("%s: got %q, want %q", tt.name, got, want)
		}
		if lines := p.all(); len(lines) != i+1 || !strings.HasPrefix(lines[i], "[WARN] Refused a request (") || !strings.HasSuffix(lines[i], "): "+core.HostStatic) {
			t.Errorf("%s: lines = %q", tt.name, lines[min(i, len(lines)):])
		}
	}
	if u.connected() != 0 {
		t.Errorf("%d connections to the real server", u.connected())
	}
	wantBody(t, p.ask(t, core.HostStatic, request("GET", "/ok", core.HostStatic)), "ok")
}

func TestLargestBodies(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	full := strings.Repeat("a", proxy.MaxBodyBytes)
	u.set("/x", reply(full))
	u.set("/over", reply(full+"a"))
	sent := request("POST", "/x", core.HostStatic, fmt.Sprintf("Content-Length: %d", len(full))) + full
	wantBody(t, p.ask(t, core.HostStatic, sent), full)
	if got := u.received(); len(got) != 1 || got[0] != sent {
		t.Error("the largest request changed")
	}
	if g := p.ask(t, core.HostStatic, request("GET", "/over", core.HostStatic)); g.status != http.StatusBadGateway {
		t.Errorf("status = %d", g.status)
	}
}

// AC-12.
func TestUpstreamFailure(t *testing.T) {
	t.Parallel()
	const badGateway = "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	const timeout = "HTTP/1.1 504 Gateway Timeout\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	partial := chunks("", "abc").first
	step := proxy.UpstreamTimeouts{Step: 200 * time.Millisecond}
	total := proxy.UpstreamTimeouts{Total: 200 * time.Millisecond}
	tests := []struct {
		name     string
		answer   *answer
		timeouts proxy.UpstreamTimeouts
		want     string
		reason   string
	}{
		{"closed", &answer{}, proxy.UpstreamTimeouts{}, badGateway, "incomplete"},
		{"bad", &answer{first: "nonsense\r\n\r\n"}, proxy.UpstreamTimeouts{}, badGateway, "version"},
		{"short", &answer{first: "HTTP/1.1 200 OK\r\nContent-Length: 9\r\n\r\nshort"}, proxy.UpstreamTimeouts{}, badGateway, "incomplete"},
		{"short chunked", &answer{first: partial[:len(partial)-7]}, proxy.UpstreamTimeouts{}, badGateway, "incomplete"},
		{"switch of the protocol", &answer{first: "HTTP/1.1 101 Switching Protocols\r\n\r\n"}, proxy.UpstreamTimeouts{}, badGateway, "protocol"},
		{"down", nil, proxy.UpstreamTimeouts{}, badGateway, "refused"},
		{"silent", &answer{first: "HTTP/1.1 200 OK\r\n", stall: true}, step, timeout, "no answer in time"},
		{"silent in the body", &answer{first: "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\na", stall: true}, step, timeout, "no answer in time"},
		{"slow", &answer{first: "HTTP/1.1 200 OK\r\n\r\n", drip: true}, total, timeout, "no answer in time"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			u := newUpstream(t)
			p := startProxy(t, u, func(c *proxy.GameConfig) { c.Upstream.Timeouts = tt.timeouts })
			if tt.answer == nil {
				u.close()
			} else {
				u.set("/Steam?a=1", *tt.answer)
			}
			c := p.dial(t, core.HostAuth)
			c.send(request("POST", "/Steam?a=1", core.HostAuth, "Content-Length: 0") + "GET / HTTP/1.1\r\n") // an unread rest must not delete the answer
			if got := c.readToEnd(); got != tt.want {
				t.Errorf("answer = %q, want %q", got, tt.want)
			}
			problems := p.problems()
			if len(problems) != 1 || !strings.Contains(problems[0], tt.reason) || !strings.HasPrefix(problems[0], "[ERROR] The real server failed (") || !strings.HasSuffix(problems[0], "): POST https://"+core.HostAuth+"/Steam") {
				t.Errorf("lines = %q, want one with %q", problems, tt.reason)
			}
		})
	}
}

// A server that accepts and then never answers the handshake.
func TestUpstreamHandshakeTimeout(t *testing.T) {
	u := newUpstream(t)
	silent := listen(t)
	p := startProxy(t, u, func(c *proxy.GameConfig) {
		c.Upstream.Port = netip.MustParseAddrPort(silent.Addr().String()).Port()
		c.Upstream.Timeouts.Step = 100 * time.Millisecond
	})
	if g := p.ask(t, core.HostStatic, request("GET", "/x", core.HostStatic)); g.status != http.StatusGatewayTimeout {
		t.Errorf("status = %d", g.status)
	}
}

// AC-12: no request byte before the certificate is verified.
func TestWrongCertificateGetsNoRequest(t *testing.T) {
	other, _ := issue(t, core.GameHosts()...)
	for name, tt := range map[string]struct {
		names []string
		roots func(*x509.CertPool) *x509.CertPool
	}{
		"other name":             {[]string{"other.nomanssky.com"}, func(own *x509.CertPool) *x509.CertPool { return own }},
		"another game host":      {[]string{core.HostAuth}, func(own *x509.CertPool) *x509.CertPool { return own }},
		"unknown authority":      {core.GameHosts(), func(*x509.CertPool) *x509.CertPool { return other }},
		"not in the system list": {core.GameHosts(), func(*x509.CertPool) *x509.CertPool { return nil }},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUpstream(t, tt.names...)
			p := startProxy(t, u, func(c *proxy.GameConfig) { c.Upstream.Roots = tt.roots(u.roots) })
			g := p.ask(t, core.HostDiscovery, request("GET", "/x", core.HostDiscovery))
			if g.status != http.StatusBadGateway || u.connected() != 1 || len(u.received()) != 0 {
				t.Errorf("status %d, %d connections, requests %q", g.status, u.connected(), u.received())
			}
			if problems := p.problems(); len(problems) != 1 || !strings.Contains(problems[0], "certificate") {
				t.Errorf("lines = %q", problems)
			}
			wantBody(t, p.ask(t, core.HostStatic, request("GET", "/season", core.HostStatic)), expeditionBody)
			if len(u.received()) != 0 {
				t.Errorf("requests = %q", u.received())
			}
		})
	}
}

func TestCheck(t *testing.T) {
	good, bad := newUpstream(t), newUpstream(t, "other.nomanssky.com")
	for u, valid := range map[*fakeUpstream]bool{good: true, bad: false} {
		config, _, _ := gameConfig(t, u)
		if err := config.Upstream.Check(t.Context(), core.HostAuth); (err == nil) != valid {
			t.Errorf("Check = %v, want success: %t", err, valid)
		}
		if err := config.Upstream.Check(t.Context(), "example.com"); err == nil {
			t.Error("a host without an address passed")
		}
	}
	config, _, _ := gameConfig(t, good)
	config.Upstream.Port = netip.MustParseAddrPort(listen(t).Addr().String()).Port()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := config.Upstream.Check(ctx, core.HostAuth); err == nil || err.Error() != "no answer in time" {
		t.Errorf("silent server: %v", err)
	}
	if len(good.received()) != 0 {
		t.Errorf("Check sent %q", good.received())
	}
}

// AC-13.
func TestUnknownServerNameGetsNothing(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		for name, want := range map[string]string{
			"":                    "[WARN] No server name, closing",
			"example.com":         `[WARN] Unknown server name "example.com", closing`,
			"nomanssky.com":       `[WARN] Unknown server name "nomanssky.com", closing`,
			"x." + core.HostAuth:  `[WARN] Unknown server name "x.` + core.HostAuth + `", closing`,
			"bad\x1b[31m\nname":   `[WARN] Unknown server name "bad\x1b[31m\nname", closing`,
			core.HostAuth + ".xy": `[WARN] Unknown server name "` + core.HostAuth + `.xy", closing`,
		} {
			before := len(p.all())
			_, err := (&tls.Dialer{Config: &tls.Config{
				ServerName: name, InsecureSkipVerify: true, MinVersion: version, MaxVersion: version,
			}}).DialContext(t.Context(), "tcp", p.address)
			if err == nil || !strings.Contains(err.Error(), "unrecognized name") {
				t.Errorf("%q: handshake = %v", name, err)
			}
			eventually(t, "a line", func() bool { return len(p.all()) > before })
			if lines := p.all()[before:]; !slices.Equal(lines, []string{want}) {
				t.Errorf("%q: lines = %q", name, lines)
			}
		}
	}
	if u.connected() != 0 {
		t.Errorf("%d connections to the real server", u.connected())
	}
	u.set("/x", reply("ok"))
	wantBody(t, p.ask(t, strings.ToUpper(core.HostStatic), request("GET", "/x", core.HostStatic)), "ok")
}

// fixedSession gives the same TLS session for each server name.
type fixedSession struct{ state *tls.ClientSessionState }

func (f *fixedSession) Get(string) (*tls.ClientSessionState, bool) { return f.state, f.state != nil }

func (f *fixedSession) Put(_ string, state *tls.ClientSessionState) { f.state = state }

// AC-13: a resumed session has no certificate, so the name check must not depend on one.
func TestSessionOfAGoodNameDoesNotOpenAnotherName(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	u.set("/x", reply("ok"))
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		config := &tls.Config{ServerName: core.HostStatic, InsecureSkipVerify: true, ClientSessionCache: &fixedSession{}, MaxVersion: version}
		for _, resumed := range []bool{false, true} { // the control: the session is good for its own name
			c := dialTLS(t, p.address, config)
			wantBody(t, c.ask(request("GET", "/x", core.HostStatic)), "ok")
			if c.conn.ConnectionState().DidResume != resumed {
				t.Errorf("version %x: resumed = %t, want %t", version, !resumed, resumed)
			}
		}
		config = config.Clone()
		config.ServerName = "example.com"
		if conn, err := (&tls.Dialer{Config: config}).DialContext(t.Context(), "tcp", p.address); err == nil {
			_ = conn.Close()
			t.Errorf("version %x: the handshake for example.com succeeded", version)
		}
	}
}

func TestProtocols(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	dial := func(change func(*tls.Config)) (string, error) {
		config := &tls.Config{ServerName: core.HostStatic, RootCAs: p.roots}
		change(config)
		conn, err := (&tls.Dialer{Config: config}).DialContext(t.Context(), "tcp", p.address)
		if err != nil {
			return "", err
		}
		c := &tls.Conn{}
		if secure, ok := conn.(*tls.Conn); ok {
			c = secure
		}
		defer c.Close()
		return c.ConnectionState().NegotiatedProtocol, nil
	}
	if got, err := dial(func(c *tls.Config) { c.NextProtos = []string{"h2", "http/1.1"} }); got != "http/1.1" || err != nil {
		t.Errorf("h2 and http/1.1: %q, %v", got, err)
	}
	if got, err := dial(func(*tls.Config) {}); got != "" || err != nil {
		t.Errorf("no protocol: %q, %v", got, err)
	}
	if got, err := dial(func(c *tls.Config) { c.NextProtos = []string{"h2"} }); err == nil {
		t.Errorf("only h2: %q", got)
	}
	if _, err := dial(func(c *tls.Config) { c.MinVersion, c.MaxVersion = tls.VersionTLS10, tls.VersionTLS11 }); err == nil {
		t.Error("TLS 1.1 was accepted")
	}
	if _, err := dial(func(c *tls.Config) { c.MaxVersion = tls.VersionTLS12 }); err != nil {
		t.Errorf("TLS 1.2: %v", err)
	}
}

// AC-14.
func TestLinesHaveNoQueryAndNoControlCharacter(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u, func(c *proxy.GameConfig) { c.Upstream.Timeouts.Step = 200 * time.Millisecond })
	u.set("/Steam?ticket=SECRET", reply(`{"settings":{"seasonData":{"currentSeason":"\u001b[31m\nFAKE"}}}`))
	p.ask(t, core.HostAuth, request("POST", "/Steam?ticket=SECRET", core.HostAuth, "Content-Length: 0"))
	u.set("/Steam?ticket=SECRET", reply("\x1b[31mSECRET"))
	p.ask(t, core.HostAuth, request("POST", "/Steam?ticket=SECRET", core.HostAuth, "Content-Length: 0"))
	u.set("/x?ticket=SECRET", raw("\x1b[31mSECRET\r\n\r\n"))
	p.ask(t, core.HostStatic, request("GET", "/x?ticket=SECRET", core.HostStatic))
	long := "/" + strings.Repeat("a", 5000) + "?ticket=SECRET"
	u.set(long, answer{stall: true})
	p.ask(t, core.HostStatic, request("GET", long, core.HostStatic))
	all := p.all()
	for _, want := range []string{"POST https://" + core.HostAuth + "/Steam", "[INTERCEPTED] /Steam: the season is now 7"} {
		if !slices.Contains(all, want) { // the control
			t.Errorf("no line %q", want)
		}
	}
	if last := all[len(all)-1]; !strings.HasPrefix(last, "[ERROR] The real server failed (no answer in time): GET ") {
		t.Errorf("a long path hides the reason: %q", last)
	}
	for _, line := range all {
		if strings.Contains(line, "SECRET") || len(line) > 303 || strings.ContainsFunc(line, func(c rune) bool { return !unicode.IsPrint(c) }) {
			t.Errorf("line %q", line)
		}
	}
}

func TestStartGameRefusesAnIncompleteConfig(t *testing.T) {
	u := newUpstream(t)
	for name, breakIt := range map[string]func(*proxy.GameConfig){
		"listener":    func(c *proxy.GameConfig) { c.Listener = nil },
		"certificate": func(c *proxy.GameConfig) { c.Certificate = tls.Certificate{} },
		"expedition":  func(c *proxy.GameConfig) { c.Expedition = core.Expedition{} },
		"console":     func(c *proxy.GameConfig) { c.Console = nil },
		"address":     func(c *proxy.GameConfig) { delete(c.Upstream.Addresses, core.HostContentReport) },
	} {
		config, _, _ := gameConfig(t, u)
		breakIt(&config)
		if server, err := proxy.StartGame(t.Context(), config); err == nil {
			t.Errorf("without a %s: %v", name, server.Stop())
		}
	}
}
