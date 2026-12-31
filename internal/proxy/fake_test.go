package proxy_test

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
)

// waitLimit is for a result that must come. A test that reaches it has failed.
const waitLimit = 10 * time.Second

// expeditionFile has white space, a byte order mark, a large integer and 1.10 (AC-29).
const (
	expeditionFile = "\xef\xbb\xbf{ \"SeasonId\": 7, \"Hash\": 9007199254740995, \"StartTimeUTC\": 1000,\n \"EndTimeUTC\": 2000, \"x\": 1.10 }\n"
	expeditionBody = `{"SeasonId":7,"Hash":9007199254740995,"StartTimeUTC":1000,"EndTimeUTC":2000,"x":1.10}`
)

// issue makes a CA and one server certificate.
func issue(t *testing.T, names ...string) (*x509.CertPool, tls.Certificate) {
	t.Helper()
	caKey, caErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	key, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if caErr != nil || keyErr != nil {
		t.Fatal(caErr, keyErr)
	}
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Unix(0, 0), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature,
	}
	caDER, caErr := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	leafDER, leafErr := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	if caErr != nil || leafErr != nil {
		t.Fatal(caErr, leafErr)
	}
	parsed, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	return pool, tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: key}
}

// ignore marks a result that a broken connection can make useless. The test then fails at
// what it compares.
func ignore[T any](T, error) {}

func setLimit(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := conn.SetDeadline(time.Now().Add(waitLimit)); err != nil {
		t.Error(err)
	}
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

// answer is what the fake server sends. A server that stalls sends nothing after first,
// and one that drips sends a byte again and again.
type answer struct {
	first       string
	stall, drip bool
}

func raw(text string) answer { return answer{first: text} }

func reply(body string, headers ...string) answer {
	return raw("HTTP/1.1 200 OK\r\n" + strings.Join(append(headers, ""), "\r\n") +
		fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body))
}

func chunks(headers string, parts ...string) answer {
	text := []byte("HTTP/1.1 200 OK\r\n" + headers + chunked + "\r\n")
	for _, part := range parts {
		text = fmt.Appendf(text, "%x\r\n%s\r\n", len(part), part)
	}
	return raw(string(text) + "0\r\n\r\n")
}

// fakeUpstream plays the real servers. It keeps the raw bytes that it receives.
type fakeUpstream struct {
	roots    *x509.CertPool
	port     uint16
	listener net.Listener
	done     sync.WaitGroup
	stopped  chan struct{}
	discard  bool // keep only the heads

	mu          sync.Mutex
	answers     map[string]answer
	requests    []string
	names       []string
	protocols   []string
	connections int
}

func newUpstream(t *testing.T, names ...string) *fakeUpstream {
	t.Helper()
	if names == nil {
		names = core.GameHosts()
	}
	roots, certificate := issue(t, names...)
	u := &fakeUpstream{roots: roots, listener: listen(t), answers: map[string]answer{}, stopped: make(chan struct{})}
	u.port = netip.MustParseAddrPort(u.listener.Addr().String()).Port()
	config := &tls.Config{Certificates: []tls.Certificate{certificate}, NextProtos: []string{"h2", "http/1.1"}}
	u.done.Go(func() {
		for {
			conn, err := u.listener.Accept()
			if err != nil {
				return
			}
			u.mu.Lock()
			u.connections++
			u.mu.Unlock()
			u.done.Go(func() { u.serve(tls.Server(conn, config)) })
		}
	})
	t.Cleanup(u.close)
	return u
}

func (u *fakeUpstream) close() {
	_ = u.listener.Close()
	select {
	case <-u.stopped:
	default:
		close(u.stopped)
	}
	u.done.Wait()
}

func (u *fakeUpstream) serve(conn *tls.Conn) {
	defer conn.Close()
	if conn.SetDeadline(time.Now().Add(waitLimit)) != nil {
		return
	}
	var received bytes.Buffer
	request, err := http.ReadRequest(bufio.NewReader(io.TeeReader(conn, &limited{&received, u.discard})))
	if err == nil {
		_, err = io.Copy(io.Discard, request.Body)
	}
	if received.Len() == 0 {
		return
	}
	state := conn.ConnectionState()
	u.mu.Lock()
	u.requests = append(u.requests, received.String())
	u.names = append(u.names, state.ServerName)
	u.protocols = append(u.protocols, state.NegotiatedProtocol)
	reply, known := u.answers[target(received.String())]
	u.mu.Unlock()
	if !known || err != nil {
		reply = raw("HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n")
	}
	ignore(io.WriteString(conn, reply.first))
	for reply.stall || reply.drip {
		select {
		case <-u.stopped:
			return
		case <-time.After(10 * time.Millisecond):
		}
		if reply.drip {
			if _, err := io.WriteString(conn, " "); err != nil {
				return
			}
		}
	}
}

// limited keeps all data, or about the first 4 KiB.
type limited struct {
	*bytes.Buffer
	isSmall bool
}

func (l *limited) Write(data []byte) (int, error) {
	if l.isSmall && l.Len() > 0 {
		return len(data), nil
	}
	return l.Buffer.Write(data)
}

func target(request string) string {
	parts := strings.SplitN(request, " ", 3)
	return parts[min(1, len(parts)-1)]
}

func (u *fakeUpstream) set(path string, a answer) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.answers[path] = a
}

func (u *fakeUpstream) received() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.requests)
}

func (u *fakeUpstream) connected() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.connections
}

// lines is a console that keeps what it gets.
type lines struct {
	mu   sync.Mutex
	text []string
}

func (l *lines) Log(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text = append(l.text, line)
}

func (l *lines) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.text)
}

// problems returns the lines that report a failure.
func (l *lines) problems() []string {
	return slices.DeleteFunc(l.all(), func(line string) bool {
		return !strings.HasPrefix(line, "[ERROR]") && !strings.HasPrefix(line, "[WARN]") && !strings.HasPrefix(line, "[TLS ERROR]")
	})
}

func (l *lines) wait(t *testing.T, part string) {
	t.Helper()
	eventually(t, fmt.Sprintf("a line with %q", part), func() bool {
		return strings.Contains(strings.Join(l.all(), "\n"), part)
	})
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(waitLimit); !condition(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited in vain for %s", what)
		}
	}
}

// runningProxy is the server for the game on a free port, in front of a fake upstream.
type runningProxy struct {
	*proxy.Server
	*lines
	address string
	roots   *x509.CertPool
}

func gameConfig(t *testing.T, u *fakeUpstream) (proxy.GameConfig, *x509.CertPool, *lines) {
	t.Helper()
	expedition, err := core.ParseExpedition([]byte(expeditionFile))
	if err != nil {
		t.Fatal(err)
	}
	roots, certificate := issue(t, core.GameHosts()...)
	console := &lines{}
	addresses := map[string]netip.Addr{}
	for _, name := range core.GameHosts() {
		addresses[name] = netip.MustParseAddr("127.0.0.1")
	}
	return proxy.GameConfig{
		Listener: listen(t), Certificate: certificate, Expedition: expedition, Console: console,
		Upstream: proxy.Upstream{Addresses: addresses, Port: u.port, Roots: u.roots},
	}, roots, console
}

func startProxy(t *testing.T, u *fakeUpstream, change ...func(*proxy.GameConfig)) *runningProxy {
	t.Helper()
	config, roots, console := gameConfig(t, u)
	for _, apply := range change {
		apply(&config)
	}
	server, err := proxy.StartGame(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Stop(); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	return &runningProxy{server, console, config.Listener.Addr().String(), roots}
}

// client plays the game: it sends exact bytes and keeps the raw bytes of each answer.
type client struct {
	t    *testing.T
	conn *tls.Conn
	seen bytes.Buffer
	r    *bufio.Reader
}

func dialTLS(t *testing.T, address string, config *tls.Config) *client {
	t.Helper()
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: waitLimit}, Config: config}
	conn, err := dialer.DialContext(t.Context(), "tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	secure, ok := conn.(*tls.Conn)
	if !ok {
		t.Fatalf("connection = %T", conn)
	}
	return newClient(t, secure)
}

func newClient(t *testing.T, conn *tls.Conn) *client {
	t.Helper()
	setLimit(t, conn)
	c := &client{t: t, conn: conn}
	c.r = bufio.NewReader(io.TeeReader(conn, &c.seen))
	return c
}

func (p *runningProxy) dial(t *testing.T, name string) *client {
	t.Helper()
	return dialTLS(t, p.address, &tls.Config{ServerName: name, RootCAs: p.roots})
}

func (c *client) send(data string) {
	c.t.Helper()
	if _, err := io.WriteString(c.conn, data); err != nil {
		c.t.Fatal(err)
	}
}

// got is one answer. raw is exact when the client waits for one answer at a time.
type got struct {
	status    int
	header    http.Header
	body, raw string
}

func (c *client) receive(method string) got {
	c.t.Helper()
	response, err := http.ReadResponse(c.r, &http.Request{Method: method})
	if err != nil {
		c.t.Fatalf("read an answer: %v", err)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		c.t.Fatalf("read a body: %v", err)
	}
	raw := c.seen.String()
	c.seen.Reset()
	return got{response.StatusCode, response.Header, string(body), raw}
}

func (c *client) ask(data string) got {
	c.t.Helper()
	c.send(data)
	method, _, _ := strings.Cut(data, " ")
	return c.receive(method)
}

func (c *client) readToEnd() string {
	c.t.Helper()
	data, err := io.ReadAll(c.r)
	if err != nil {
		c.t.Fatalf("read to the end: %v", err)
	}
	return string(data)
}

func (p *runningProxy) ask(t *testing.T, name, data string) got {
	t.Helper()
	c := p.dial(t, name)
	defer c.conn.Close()
	return c.ask(data)
}

func request(method, target, name string, headers ...string) string {
	return method + " " + target + " HTTP/1.1\r\nHost: " + name + "\r\n" + strings.Join(append(headers, ""), "\r\n") + "\r\n"
}
