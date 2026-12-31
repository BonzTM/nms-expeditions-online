package dns

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"
)

const (
	serverTimeout = 5 * time.Second
	// repeatAfter is when the same query goes again, because UDP can lose a packet.
	repeatAfter = 2 * time.Second

	// A UDP message is never larger. A smaller buffer cuts a large message on Linux, but
	// gives an error on Windows, and then a wrong reply could end the wait.
	maxMessage = 1 << 16
)

// Resolver asks two DNS servers for IPv4 addresses. Several goroutines can use it at the
// same time.
type Resolver struct {
	servers [2]netip.AddrPort
	dial    func(ctx context.Context, network, address string) (net.Conn, error)
}

// PublicServers returns the servers that the program asks: Google, then Cloudflare.
func PublicServers() (primary, fallback netip.AddrPort) {
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{8, 8, 8, 8}), 53),
		netip.AddrPortFrom(netip.AddrFrom4([4]byte{1, 1, 1, 1}), 53)
}

// New returns a Resolver that asks fallback when primary gives no usable address.
func New(primary, fallback netip.AddrPort) *Resolver {
	return &Resolver{
		servers: [2]netip.AddrPort{primary, fallback},
		dial:    (&net.Dialer{}).DialContext,
	}
}

// NoAddressError means that neither server gave a usable address. Error returns the text for
// a log and Message the text for the player.
type NoAddressError struct {
	Host    string
	Servers [2]netip.AddrPort
	Err     error
}

func (e *NoAddressError) Error() string { return e.Err.Error() }

func (e *NoAddressError) Unwrap() error { return e.Err }

// Message is the text of 1.1.3.
func (e *NoAddressError) Message() string {
	return fmt.Sprintf("No address for %s. The DNS servers %s and %s did not give one.",
		e.Host, e.Servers[0].Addr(), e.Servers[1].Addr())
}

// Lookup returns one address for each host, or an error if one host has none. It asks for
// all hosts at the same time and waits at most 5 seconds for each server, so it takes at
// most 10 seconds. It stops when ctx ends.
func (r *Resolver) Lookup(ctx context.Context, hosts []string) (map[string]netip.Addr, error) {
	found := make([]netip.Addr, len(hosts))
	failed := make([]error, len(hosts))
	var group sync.WaitGroup
	for i, host := range hosts {
		group.Go(func() { found[i], failed[i] = r.lookup(ctx, host) })
	}
	group.Wait()

	addresses := make(map[string]netip.Addr, len(hosts))
	for i, host := range hosts {
		if failed[i] != nil {
			return nil, fmt.Errorf("look up %s: %w", host, failed[i])
		}
		addresses[host] = found[i]
	}
	return addresses, nil
}

func (r *Resolver) lookup(ctx context.Context, host string) (netip.Addr, error) {
	name, err := encodeName(host)
	if err != nil {
		return netip.Addr{}, err
	}
	var failed [len(r.servers)]error
	for i, server := range r.servers {
		address, err := r.ask(ctx, server, name)
		if err == nil {
			return address, nil
		}
		if ctx.Err() != nil {
			return netip.Addr{}, ctx.Err()
		}
		failed[i] = fmt.Errorf("server %v: %w", server, err)
	}
	return netip.Addr{}, &NoAddressError{Host: host, Servers: r.servers, Err: fmt.Errorf("%w; %w", failed[0], failed[1])}
}

// ask sends one query. The socket is connected, so the system drops a message from any
// other address. Each query has a new socket and a new ID, and so a new source port.
func (r *Resolver) ask(ctx context.Context, server netip.AddrPort, name string) (netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, serverTimeout)
	defer cancel()
	conn, err := r.dial(ctx, "udp4", server.String())
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	address, err := exchange(conn, query{id: randomID(), name: name})
	if err != nil && ctx.Err() != nil {
		return netip.Addr{}, fmt.Errorf("no valid reply within %v: %w", serverTimeout, ctx.Err())
	}
	return address, err
}

// exchange repeats the query until its reply arrives or the connection closes. A late
// reply to an earlier packet counts too, because the query is the same.
func exchange(conn net.Conn, asked query) (netip.Addr, error) {
	buffer := make([]byte, maxMessage)
	for {
		if _, err := conn.Write(asked.encode()); err != nil {
			return netip.Addr{}, err
		}
		if err := conn.SetReadDeadline(time.Now().Add(repeatAfter)); err != nil {
			return netip.Addr{}, err
		}
		address, err := readReply(conn, asked, buffer)
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			return address, err
		}
	}
}

// readReply reads until the reply to the query arrives or the read fails.
func readReply(conn net.Conn, asked query, buffer []byte) (netip.Addr, error) {
	for {
		size, err := conn.Read(buffer)
		if err != nil {
			return netip.Addr{}, err
		}
		address, err := parseReply(buffer[:size], asked)
		if !errors.Is(err, errForeignReply) {
			return address, err
		}
	}
}

func randomID() uint16 {
	var id [2]byte
	rand.Read(id[:]) // it never returns an error
	return binary.BigEndian.Uint16(id[:])
}
