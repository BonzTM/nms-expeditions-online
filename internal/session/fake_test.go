package session_test

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/session"
)

// The steps of the fakes. Each one is an event, and each one can fail or wait.
const (
	stepListen     = "listen 443"
	stepListenCRL  = "listen 18625"
	stepLeftovers  = "remove leftovers"
	stepLookup     = "look up"
	stepRoots      = "roots"
	stepCertify    = "certificates"
	stepGame       = "start game"
	stepRevocation = "start revocation"
	stepAdd        = "trust"
	stepRemove     = "distrust"
	stepStopGame   = "stop game"
	stepStopCRL    = "stop revocation"
)

func startSteps() []string {
	return []string{
		stepListen, stepListenCRL, stepLeftovers, stepLookup, stepRoots, stepCertify, stepGame, stepRevocation, stepAdd,
	}
}

var (
	errPlanned = errors.New("a planned failure")
	errBusy    = fmt.Errorf("bind: %w", session.ErrPortBusy)
)

const manualCommand = "certutil -delstore Root "

// computer is a fake of everything that a session changes. The maps are the state that a
// player would find.
type computer struct {
	mu     sync.Mutex
	events []string
	fail   map[string]error
	block  map[string]chan struct{}
	slow   map[string]time.Duration

	ports   map[uint16]bool
	store   map[string]bool
	servers map[string]bool
	runs    int
	console *lines
}

// newComputer has a CA of a crash in the store.
func newComputer() *computer {
	return &computer{
		fail: map[string]error{}, block: map[string]chan struct{}{}, slow: map[string]time.Duration{},
		ports: map[uint16]bool{}, store: map[string]bool{"CA of a crash": true}, servers: map[string]bool{},
		console: &lines{},
	}
}

func (c *computer) session(windows bool) *session.Session {
	return session.New(session.Adapters{
		Resolver: c, TrustStore: fakeStore{c}, Certificates: c.certify, Proxy: fakeProxy{c}, Console: c.console,
	}, session.System{Windows: windows, Listen: c.listen, Roots: c.roots, LookupHost: nil})
}

// do records a step, waits if the test wants it, and returns the planned failure.
func (c *computer) do(step string) error {
	c.mu.Lock()
	c.events = append(c.events, step)
	wait, pause := c.block[step], c.slow[step]
	c.mu.Unlock()
	time.Sleep(pause)
	if wait != nil {
		<-wait
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.fail[step]
}

func (c *computer) plan(step string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail[step] = err
}

// hold makes a step wait until the returned function is called.
func (c *computer) hold(step string) (release func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	wait := make(chan struct{})
	c.block[step] = wait
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.block, step)
		close(wait)
	}
}

func (c *computer) takeEvents() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	events := c.events
	c.events = nil
	return events
}

func (c *computer) trusted() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Sorted(maps.Keys(c.store))
}

// requireClean fails if the session left a port, a server or a CA.
func (c *computer) requireClean(t *testing.T) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.ports) != 0 || len(c.servers) != 0 || len(c.store) != 0 {
		t.Errorf("left: ports %v, servers %v, CAs %v", c.ports, c.servers, c.store)
	}
}

func (c *computer) listen(_ context.Context, port uint16) (net.Listener, error) {
	if err := c.do(fmt.Sprintf("listen %d", port)); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ports[port] {
		return nil, errBusy
	}
	c.ports[port] = true
	return &fakeListener{computer: c, port: port}, nil
}

type fakeListener struct {
	net.Listener
	computer *computer
	port     uint16
}

func (l *fakeListener) Close() error {
	l.computer.mu.Lock()
	defer l.computer.mu.Unlock()
	if !l.computer.ports[l.port] {
		return net.ErrClosed
	}
	delete(l.computer.ports, l.port)
	return nil
}

func (c *computer) Lookup(ctx context.Context, hosts []string) (map[string]netip.Addr, error) {
	if err := c.do(stepLookup); err != nil {
		return nil, err
	}
	addresses := map[string]netip.Addr{}
	for _, host := range hosts {
		addresses[host] = netip.MustParseAddr("192.0.2.1")
	}
	return addresses, ctx.Err()
}

func (c *computer) roots() (*x509.CertPool, error) { return x509.NewCertPool(), c.do(stepRoots) }

func (c *computer) certify(time.Time) (*session.Certificates, error) {
	if err := c.do(stepCertify); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runs++
	return &session.Certificates{
		CA: fmt.Appendf(nil, "CA %d", c.runs), RevocationPath: "/crl/1", RevocationList: []byte("list"),
	}, nil
}

type fakeStore struct{ *computer }

// Add keeps the CA also when it reports a failure. Nobody can exclude that for a real store.
func (s fakeStore) Add(ca []byte) error {
	err := s.do(stepAdd)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.store[string(ca)] = true
	return err
}

func (s fakeStore) Remove(ca []byte) ([]string, error) {
	if err := s.do(stepRemove); err != nil {
		return []string{manualCommand + string(ca)}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.store, string(ca))
	return nil, nil
}

func (fakeStore) RemovalCommand(ca []byte) string { return manualCommand + string(ca) }

func (s fakeStore) RemoveLeftovers() ([]string, error) {
	if err := s.do(stepLeftovers); err != nil {
		return []string{manualCommand + "leftover"}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.store)
	return nil, nil
}

type fakeProxy struct{ *computer }

func (p fakeProxy) StartGame(ctx context.Context, config session.GameServer) (session.Server, error) {
	return p.start(ctx, stepGame, stepStopGame, config.Listener)
}

func (p fakeProxy) StartRevocation(ctx context.Context, config session.RevocationServer) (session.Server, error) {
	return p.start(ctx, stepRevocation, stepStopCRL, config.Listener)
}

func (p fakeProxy) start(ctx context.Context, step, stopStep string, listener net.Listener) (session.Server, error) {
	if err := p.do(step); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.servers[step] = true
	server := &fakeServer{computer: p.computer, name: step, stopStep: stopStep, listener: listener}
	// A real server also ends with its context. Then the CA would go last.
	context.AfterFunc(ctx, server.end)
	return server, nil
}

func (fakeProxy) Check(context.Context, session.Upstream, string) error { return nil }

type fakeServer struct {
	computer       *computer
	name, stopStep string
	listener       net.Listener
}

func (s *fakeServer) end() {
	_ = s.listener.Close()
	s.computer.mu.Lock()
	defer s.computer.mu.Unlock()
	if s.computer.servers[s.name] {
		s.computer.events = append(s.computer.events, "end of "+s.name)
	}
	delete(s.computer.servers, s.name)
}

func (s *fakeServer) Stop() error {
	if err := s.computer.do(s.stopStep); err != nil {
		return err
	}
	_ = s.listener.Close()
	s.computer.mu.Lock()
	defer s.computer.mu.Unlock()
	delete(s.computer.servers, s.name)
	return nil
}

type silent struct{}

func (silent) Log(string) {}

func expedition(t *testing.T) core.Expedition {
	t.Helper()
	parsed, err := core.ParseExpedition([]byte(`{"SeasonId": 7, "Hash": 9007199254740995, "x": 1.10}`))
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func mustStart(t *testing.T, s *session.Session) {
	t.Helper()
	if err := s.Start(t.Context(), expedition(t)); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

func mustStop(t *testing.T, s *session.Session) {
	t.Helper()
	if err := s.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func problemOf(err error) session.Problem {
	if failure, ok := errors.AsType[*session.Error](err); ok {
		return failure.Problem
	}
	return 0
}

// requireProblem can run in any goroutine of a test.
func requireProblem(t *testing.T, err error, want session.Problem) {
	t.Helper()
	if problemOf(err) != want {
		t.Errorf("error = %v, want the problem %d", err, want)
	}
}

// failureOf returns the error for more checks.
func failureOf(t *testing.T, err error, want session.Problem) *session.Error {
	t.Helper()
	failure, ok := errors.AsType[*session.Error](err)
	if !ok || failure.Problem != want {
		t.Fatalf("error = %v, want the problem %d", err, want)
	}
	return failure
}
