package session_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/identity"
	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
	"github.com/BonzTM/nms-expeditions-online/internal/session"
	"github.com/BonzTM/nms-expeditions-online/internal/truststore"
)

// These adapters connect the real packages, as cmd does.

func certify(now time.Time) (*session.Certificates, error) {
	made, err := identity.Generate(now)
	if err != nil {
		return nil, err
	}
	return &session.Certificates{
		Server: made.Server, CA: made.CA, RevocationList: made.RevocationList, RevocationPath: made.RevocationPath,
	}, nil
}

type storeAdapter struct{ store truststore.Store }

func (a storeAdapter) Add(ca []byte) error { return a.store.Add(ca) }

func (a storeAdapter) Remove(ca []byte) ([]string, error) {
	return commandsOf(a.store.Remove(truststore.ThumbprintOf(ca)))
}

func (a storeAdapter) RemoveLeftovers() ([]string, error) {
	return commandsOf(a.store.RemoveLeftovers())
}

func commandsOf(result truststore.Result, err error) ([]string, error) {
	var commands []string
	for _, thumbprint := range result.Remaining {
		commands = append(commands, thumbprint.RemovalCommand())
	}
	return commands, err
}

type proxyAdapter struct {
	console proxy.Console
	port    uint16 // of the real servers
}

func (a proxyAdapter) upstream(u session.Upstream) proxy.Upstream {
	return proxy.Upstream{Addresses: u.Addresses, Roots: u.Roots, Port: a.port}
}

func (a proxyAdapter) StartGame(ctx context.Context, c session.GameServer) (session.Server, error) {
	return proxy.StartGame(ctx, proxy.GameConfig{
		Listener: c.Listener, Certificate: c.Certificate, Expedition: c.Expedition,
		Upstream: a.upstream(c.Upstream), Console: a.console,
	})
}

func (a proxyAdapter) StartRevocation(ctx context.Context, c session.RevocationServer) (session.Server, error) {
	return proxy.StartRevocation(ctx, proxy.RevocationConfig{
		Listener: c.Listener, Path: c.Path, List: c.List, Console: a.console,
	})
}

func (a proxyAdapter) Check(ctx context.Context, u session.Upstream, host string) error {
	upstream := a.upstream(u)
	return upstream.Check(ctx, host)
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

func (l *lines) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.text, "\n")
}

// memoryStore keeps the CAs in memory.
type memoryStore struct {
	mu  sync.Mutex
	cas [][]byte
}

func (m *memoryStore) Add(ca []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cas = append(m.cas, ca)
	return nil
}

func (m *memoryStore) Remove(ca []byte) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cas = slices.DeleteFunc(m.cas, func(other []byte) bool { return slices.Equal(ca, other) })
	return nil, nil
}

func (m *memoryStore) RemoveLeftovers() ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cas = nil
	return nil, nil
}

// only returns the CA that is trusted now.
func (m *memoryStore) only(t *testing.T) []byte {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.cas) != 1 {
		t.Fatalf("%d CAs are trusted, want 1", len(m.cas))
	}
	return m.cas[0]
}

func (m *memoryStore) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.cas)
}

type fixedAddress struct{ netip.Addr }

func (f fixedAddress) Lookup(_ context.Context, hosts []string) (map[string]netip.Addr, error) {
	addresses := map[string]netip.Addr{}
	for _, host := range hosts {
		addresses[host] = f.Addr
	}
	return addresses, nil
}

func localhost() netip.Addr { return netip.MustParseAddr(core.RedirectAddress) }

// setup is a session with the real packages. Only the ports, the store and the lookup
// are not those of the computer.
type setup struct {
	adapters session.Adapters
	system   session.System
	console  *lines
	store    *memoryStore
	// ports has the free port for each port of the program.
	ports map[uint16]uint16
}

func (s *setup) session() *session.Session { return session.New(s.adapters, s.system) }

func (s *setup) address(port uint16) string {
	return netip.AddrPortFrom(localhost(), s.ports[port]).String()
}

func newSetup(t *testing.T, windows bool) *setup {
	t.Helper()
	roots, port := newGameServers(t)
	s := &setup{console: &lines{}, store: &memoryStore{}, ports: map[uint16]uint16{443: freePort(t), 18625: freePort(t)}}
	s.adapters = session.Adapters{
		Resolver: fixedAddress{localhost()}, TrustStore: s.store, Certificates: certify,
		Proxy: proxyAdapter{s.console, port}, Console: s.console,
	}
	real := session.ThisSystem()
	s.system = session.System{
		Windows: windows,
		Listen: func(ctx context.Context, port uint16) (net.Listener, error) {
			return real.Listen(ctx, s.ports[port])
		},
		Roots:      func() (*x509.CertPool, error) { return roots, nil },
		LookupHost: func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{localhost()}, nil },
	}
	return s
}

func freePort(t *testing.T) uint16 {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return netip.MustParseAddrPort(listener.Addr().String()).Port()
}

// newGameServers plays the real servers. They have no season.
func newGameServers(t *testing.T) (*x509.CertPool, uint16) {
	t.Helper()
	made, err := identity.Generate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.TLS = &tls.Config{Certificates: []tls.Certificate{made.Server}}
	server.Config.ErrorLog = log.New(t.Output(), "real server: ", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	return poolOf(t, made.CA), netip.MustParseAddrPort(server.Listener.Addr().String()).Port()
}

func poolOf(t *testing.T, ca []byte) *x509.CertPool {
	t.Helper()
	parsed, err := x509.ParseCertificate(ca)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	return pool
}
