package session

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

const (
	gamePort = 443

	// portWait is how long a start on Windows waits for a busy port. A start without an
	// address ends within 15 seconds (AC-8), and the DNS takes 10 of them.
	portWait  = 4 * time.Second
	portPause = 250 * time.Millisecond
)

// attempt holds what one run has done to the computer, so that undo can take it back.
// Only the goroutine of the run uses it before the run is ready.
type attempt struct {
	adapters   Adapters
	system     System
	expedition core.Expedition

	portDeadline     time.Time // of both ports together
	game, revocation net.Listener
	addresses        map[string]netip.Addr
	roots            *x509.CertPool
	certificates     *Certificates
	// servers has each server that can still run, also one that an earlier run could not end.
	servers []Server

	mu sync.Mutex // guards trusted, because a Stop that waits in vain reads it
	// trusted has each CA that can be in the store, also one that an earlier run could not
	// remove.
	trusted [][]byte
}

// start does the steps in their order. The ports come first: that is quick, and it proves
// that no other copy of the program runs, so a CA in the store is a leftover. The CA
// becomes trusted last, when nothing else can fail.
func (a *attempt) start(ctx context.Context) *Error {
	a.portDeadline = time.Now()
	if a.system.Windows {
		a.portDeadline = a.portDeadline.Add(portWait)
	}
	for _, step := range []func(context.Context) *Error{
		a.openGamePort, a.openRevocationPort, a.warnOfLeftovers, a.findServers, a.loadRoots,
		a.makeCertificates, a.serveGame, a.serveRevocation, a.trust,
	} {
		if err := ctx.Err(); err != nil {
			return &Error{Problem: ProblemStopped, Err: err}
		}
		if err := step(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (a *attempt) openGamePort(ctx context.Context) (failure *Error) {
	a.game, failure = a.open(ctx, gamePort)
	return failure
}

func (a *attempt) openRevocationPort(ctx context.Context) (failure *Error) {
	if a.system.Windows {
		a.revocation, failure = a.open(ctx, netip.MustParseAddrPort(core.RevocationListAddress).Port())
	}
	return failure
}

// open tries again until the deadline while the port is busy. Windows keeps an exclusive
// port busy while a connection of an earlier run is open on the side of the game, also
// when that run was in another process.
func (a *attempt) open(ctx context.Context, port uint16) (net.Listener, *Error) {
	for {
		listener, err := a.system.Listen(ctx, port)
		if err == nil {
			return listener, nil
		}
		if !errors.Is(err, ErrPortBusy) {
			return nil, &Error{Problem: ProblemPort, Port: port, Err: err}
		}
		if ctx.Err() != nil || !time.Now().Before(a.portDeadline) {
			return nil, &Error{Problem: ProblemPortBusy, Port: port, Err: err}
		}
		select {
		case <-ctx.Done():
		case <-time.After(portPause):
		}
	}
}

// warnOfLeftovers does not stop the start. A CA that the program cannot remove would
// otherwise stop every later start too.
func (a *attempt) warnOfLeftovers(ctx context.Context) *Error {
	if err := a.removeLeftovers(ctx); err != nil {
		for line := range strings.Lines("WARNING: " + err.Message()) {
			a.adapters.Console.Log(strings.TrimSuffix(line, "\n"))
		}
	}
	return nil
}

func (a *attempt) removeLeftovers(context.Context) *Error {
	commands, err := a.adapters.TrustStore.RemoveLeftovers()
	if err != nil {
		return &Error{Problem: ProblemLeftover, Commands: commands, Err: err}
	}
	a.setTrusted(nil)
	return nil
}

func (a *attempt) findServers(ctx context.Context) *Error {
	a.adapters.Console.Log("Resolving NMS server IPs...")
	addresses, err := a.adapters.Resolver.Lookup(ctx, core.GameHosts())
	if err != nil {
		return &Error{Problem: ProblemAddresses, Err: err}
	}
	for _, host := range core.GameHosts() {
		a.adapters.Console.Log(fmt.Sprintf("%s -> %s", host, addresses[host]))
	}
	a.addresses = addresses
	return nil
}

func (a *attempt) loadRoots(context.Context) *Error {
	roots, err := a.system.Roots()
	if err != nil {
		return &Error{Problem: ProblemNoRoots, Err: err}
	}
	a.roots = roots
	return nil
}

func (a *attempt) makeCertificates(context.Context) *Error {
	made, err := a.adapters.Certificates(time.Now())
	if err != nil {
		return &Error{Problem: ProblemServers, Err: fmt.Errorf("create the certificates: %w", err)}
	}
	a.certificates = made
	return nil
}

// serveGame starts the server for the game. No server ends with ctx, because the CA must
// go first.
func (a *attempt) serveGame(ctx context.Context) *Error {
	server, err := a.adapters.Proxy.StartGame(context.WithoutCancel(ctx), GameServer{
		Listener: a.game, Certificate: a.certificates.Server, Expedition: a.expedition, Upstream: a.upstream(),
	})
	if err != nil {
		return &Error{Problem: ProblemServers, Err: err}
	}
	a.servers = append(a.servers, server)
	return nil
}

func (a *attempt) serveRevocation(ctx context.Context) *Error {
	if a.revocation == nil {
		return nil
	}
	server, err := a.adapters.Proxy.StartRevocation(context.WithoutCancel(ctx), RevocationServer{
		Listener: a.revocation, Path: a.certificates.RevocationPath, List: a.certificates.RevocationList,
	})
	if err != nil {
		return &Error{Problem: ProblemServers, Err: err}
	}
	a.servers = append(a.servers, server)
	return nil
}

func (a *attempt) upstream() Upstream { return Upstream{Addresses: a.addresses, Roots: a.roots} }

func (a *attempt) trust(context.Context) *Error {
	// Before the call, because a call that reports a failure can still have added it.
	a.setTrusted(append(a.canBeTrusted(), a.certificates.CA))
	if err := a.adapters.TrustStore.Add(a.certificates.CA); err != nil {
		return &Error{Problem: ProblemTrust, Err: err}
	}
	return nil
}

// undo takes back what start did, in the state that it reached. A second call tries again
// what failed.
func (a *attempt) undo() *Error {
	commands, trustErr := a.distrust()
	serverErr := a.close()
	switch {
	case trustErr != nil:
		return &Error{Problem: ProblemRemoval, Commands: commands, Err: errors.Join(trustErr, serverErr)}
	case serverErr != nil:
		return &Error{Problem: ProblemConnections, Err: serverErr}
	default:
		return nil
	}
}

func (a *attempt) distrust() (commands []string, err error) {
	var left [][]byte
	for _, ca := range a.canBeTrusted() {
		byHand, failure := a.adapters.TrustStore.Remove(ca)
		if failure != nil {
			commands, err, left = append(commands, byHand...), errors.Join(err, failure), append(left, ca)
		}
	}
	a.setTrusted(left)
	return commands, err
}

// canBeTrusted returns a copy.
func (a *attempt) canBeTrusted() [][]byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.trusted)
}

func (a *attempt) setTrusted(cas [][]byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.trusted = cas
}

// removalCommands is for a Stop that did not get a result in time.
func (a *attempt) removalCommands() []string {
	if !a.system.Windows {
		return nil
	}
	var commands []string
	for _, ca := range a.canBeTrusted() {
		commands = append(commands, a.adapters.TrustStore.RemovalCommand(ca))
	}
	return commands
}

func (a *attempt) isClean() bool { return len(a.canBeTrusted()) == 0 && len(a.servers) == 0 }

// close ends the servers at the same time, because each can take two seconds. It keeps
// those that did not end.
func (a *attempt) close() error {
	failed := make([]error, len(a.servers))
	var group sync.WaitGroup
	for i, server := range a.servers {
		group.Go(func() { failed[i] = server.Stop() })
	}
	group.Wait()
	var left []Server
	for i, server := range a.servers {
		if failed[i] != nil {
			left = append(left, server)
		}
	}
	a.servers = left
	for _, listener := range []net.Listener{a.game, a.revocation} {
		if listener == nil {
			continue
		}
		// A server that started has already closed its listener.
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}
