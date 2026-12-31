package session

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

// stopLimit is the longest time that Stop takes. Windows ends the process 5 seconds after
// the player closed its console.
const stopLimit = 3500 * time.Millisecond

// Resolver finds the addresses of the real servers without the hosts file.
type Resolver interface {
	// Lookup returns an address for each host, or an error.
	Lookup(ctx context.Context, hosts []string) (map[string]netip.Addr, error)
}

// TrustStore is the certificate store that the game uses. It does nothing on a system
// without one. A removal returns the command for each certificate that the player must
// remove by hand. It has no commands when the error is nil.
type TrustStore interface {
	Add(ca []byte) error
	// Remove removes this CA. An absent CA is not an error.
	Remove(ca []byte) (commands []string, err error)
	// RemoveLeftovers removes each CA of an earlier run.
	RemoveLeftovers() (commands []string, err error)
	// RemovalCommand returns the command for this CA. It does not use the store, because a
	// session needs it when Remove does not return. The session asks only on Windows.
	RemovalCommand(ca []byte) string
}

// Certificates is the key material of one run.
type Certificates struct {
	Server tls.Certificate
	// CA and RevocationList are in DER form.
	CA, RevocationList []byte
	// RevocationPath is the path in the address that Server has for the list.
	RevocationPath string
}

// Upstream is where the real servers are, and which authorities may vouch for them.
type Upstream struct {
	Addresses map[string]netip.Addr
	Roots     *x509.CertPool
}

// GameServer is what the server for the game needs. The server owns the listener.
type GameServer struct {
	Listener    net.Listener
	Certificate tls.Certificate
	Expedition  core.Expedition
	Upstream    Upstream
}

// RevocationServer is what the server for the revocation list needs. The server owns the
// listener.
type RevocationServer struct {
	Listener net.Listener
	Path     string
	List     []byte
}

// Server is a running server.
type Server interface {
	// Stop closes the port and all connections, and waits for them for at most two seconds.
	// It is safe more than once.
	Stop() error
}

// Proxy starts the servers. A server ends when ctx ends or Stop is called.
type Proxy interface {
	StartGame(ctx context.Context, config GameServer) (Server, error)
	StartRevocation(ctx context.Context, config RevocationServer) (Server, error)
	// Check connects to a real server and checks its certificate, without a request.
	Check(ctx context.Context, upstream Upstream, host string) error
}

// Console receives one line for each call.
type Console interface{ Log(line string) }

// Adapters are the parts that cmd connects. Every field is necessary.
type Adapters struct {
	Resolver     Resolver
	TrustStore   TrustStore
	Certificates func(now time.Time) (*Certificates, error)
	Proxy        Proxy
	Console      Console
}

// Session starts and stops the proxy of one process. Use one Session for the life of the
// process: it remembers a CA or a server that it could not remove. Several goroutines can
// use it at the same time.
type Session struct {
	adapters Adapters
	system   System

	mu      sync.Mutex // guards the next field, and nobody waits while holding it
	current *run
}

// New returns a Session that does nothing yet. The program uses ThisSystem. Only a test
// gives other values.
func New(adapters Adapters, system System) *Session {
	return &Session{adapters: adapters, system: system}
}

// run is one start with its stop. One goroutine does both, so they cannot overlap.
type run struct {
	// cancel asks for the stop. afterCancel calls a function when that happens.
	cancel      context.CancelFunc
	afterCancel func(func()) (forget func() bool)
	ready       chan struct{} // closed when the start succeeded
	ended       chan struct{} // closed when everything is undone

	attempt *attempt // for others only after ready or ended
	failure *Error   // of the start, for others only after ended
	problem *Error   // of the undo, for others only after ended
}

func newRun(ctx context.Context, a *attempt) (*run, context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	return &run{
		cancel:      cancel,
		afterCancel: func(f func()) func() bool { return context.AfterFunc(ctx, f) },
		ready:       make(chan struct{}),
		ended:       make(chan struct{}),
		attempt:     a,
	}, ctx
}

func isClosed(signal <-chan struct{}) bool {
	select {
	case <-signal:
		return true
	default:
		return false
	}
}

// Start starts the proxy and returns when it is ready. After an error nothing is left, or
// the error says what is. The error is an *Error.
//
// The end of ctx stops a start that is not finished. After the start only Stop ends the
// proxy, because the CA must go before the connections.
func (s *Session) Start(ctx context.Context, expedition core.Expedition) error {
	if err := ctx.Err(); err != nil {
		return &Error{Problem: ProblemStopped, Err: err}
	}
	r, runCtx, err := s.claim(context.WithoutCancel(ctx), expedition)
	if err != nil {
		return err
	}
	forget := context.AfterFunc(ctx, r.cancel)
	go func() {
		defer close(r.ended)
		defer r.cancel()
		r.live(runCtx, forget)
	}()
	select {
	case <-r.ready:
		return nil
	case <-r.ended:
	}
	return r.failure.orNil() // nil when it was ready and a Stop has already ended it
}

// claim makes a new run the current one. Only one can exist.
func (s *Session) claim(ctx context.Context, expedition core.Expedition) (*run, context.Context, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := &attempt{adapters: s.adapters, system: s.system, expedition: expedition}
	if s.current != nil {
		if !isClosed(s.current.ended) {
			return nil, nil, &Error{Problem: ProblemRunning}
		}
		a.trusted, a.servers = s.current.attempt.trusted, s.current.attempt.servers
	}
	r, ctx := newRun(ctx, a)
	s.current = r
	return r, ctx, nil
}

// live is the whole life of a run. forget ends the influence of the context of the caller,
// and returns false when that has already asked for the stop.
func (r *run) live(ctx context.Context, forget func() bool) {
	err := r.attempt.start(ctx)
	if !forget() || ctx.Err() != nil {
		err = &Error{Problem: ProblemStopped, Err: err.orNil()}
	}
	if err == nil {
		close(r.ready)
		<-ctx.Done()
	}
	r.problem = r.attempt.undo()
	if err != nil {
		err.Cleanup = r.problem
		r.failure = err
	}
}

// Stop removes the CA, and then ends the connections and closes the ports. It also ends a
// start that is not finished. It returns nil when nothing is left, also when nothing ran.
//
// It is safe in each state, from several goroutines and more than once. It takes at most
// 3.5 seconds. The error is an *Error, and its Message has the command that removes the CA
// by hand. The next Stop tries again.
func (s *Session) Stop() error {
	r := s.last()
	if r == nil {
		return nil
	}
	r.cancel()
	select {
	case <-r.ended:
	case <-time.After(stopLimit):
		return &Error{Problem: ProblemStopTimeout, Commands: r.attempt.removalCommands()}
	}
	return r.problem.orNil()
}

// RemoveLeftovers removes each CA that a crash left. Only an uninstall needs it: Start does
// it itself, after the port has proved that no other copy runs. This call has no such
// proof, so it also removes the CA of a proxy in another window. Do not call it for an
// install. The error is an *Error, and it is ProblemRunning when this session runs.
func (s *Session) RemoveLeftovers() error {
	r, ctx, err := s.claim(context.Background(), core.Expedition{})
	if err != nil {
		return err
	}
	defer close(r.ended)
	defer r.cancel()
	r.problem = r.attempt.removeLeftovers(ctx)
	return r.problem.orNil()
}

// last returns the run that a Stop must wait for. If the last one left something, it is a
// new one that only tries the undo again.
func (s *Session) last() *run {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || !isClosed(s.current.ended) || s.current.problem == nil && s.current.attempt.isClean() {
		return s.current
	}
	r, _ := newRun(context.Background(), s.current.attempt)
	s.current = r
	go func() {
		defer close(r.ended)
		r.problem = r.attempt.undo()
	}()
	return r
}

// running returns the run that is ready, or nil.
func (s *Session) running() *run {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || !isClosed(s.current.ready) || isClosed(s.current.ended) {
		return nil
	}
	return s.current
}
