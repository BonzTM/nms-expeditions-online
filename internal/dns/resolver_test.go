package dns

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

const goodAddress = "203.0.113.7"

func goodReply(request []byte) []byte {
	return answerTo(request, recordA(pointerToQuestion, goodAddress))
}

func badReply(request []byte) []byte {
	return answerTo(request, recordA(pointerToQuestion, "203.0.113.66"))
}

// startServer runs a UDP server on loopback. It calls handle for each query.
func startServer(t *testing.T, handle func(conn *net.UDPConn, client netip.AddrPort, request []byte)) netip.AddrPort {
	t.Helper()
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatal(err)
	}
	var done sync.WaitGroup
	done.Go(func() {
		buffer := make([]byte, 512)
		for {
			n, client, err := conn.ReadFromUDPAddrPort(buffer)
			if err != nil {
				return
			}
			handle(conn, client, slices.Clone(buffer[:n]))
		}
	})
	t.Cleanup(func() {
		conn.Close()
		done.Wait()
	})
	return netip.MustParseAddrPort(conn.LocalAddr().String())
}

func send(t *testing.T, conn *net.UDPConn, client netip.AddrPort, reply []byte) {
	t.Helper()
	if _, err := conn.WriteToUDPAddrPort(reply, client); err != nil {
		t.Errorf("send a reply: %v", err)
	}
}

func unusedServer(t *testing.T) netip.AddrPort {
	t.Helper()
	return startServer(t, func(*net.UDPConn, netip.AddrPort, []byte) {
		t.Error("this server must not get a query")
	})
}

func checkAll(t *testing.T, got map[string]netip.Addr, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Errorf("got %d addresses, want 4", len(got))
	}
	for _, host := range core.GameHosts() {
		if got[host] != netip.MustParseAddr(goodAddress) {
			t.Errorf("%s = %v, want %s", host, got[host], goodAddress)
		}
	}
}

func TestPublicServers(t *testing.T) {
	primary, fallback := PublicServers()
	if primary.String() != "8.8.8.8:53" || fallback.String() != "1.1.1.1:53" {
		t.Errorf("servers = %v and %v", primary, fallback)
	}
}

// AC-8: a reply with a wrong ID, source or question is ignored.
func TestLookupIgnoresWrongReplies(t *testing.T) {
	stranger, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatal(err)
	}
	defer stranger.Close()
	server := startServer(t, func(conn *net.UDPConn, client netip.AddrPort, request []byte) {
		bad := badReply(request)
		send(t, stranger, client, bad)
		send(t, conn, client, nil)
		send(t, conn, client, edited(bad, 0, bad[0]^0xFF))
		send(t, conn, client, edited(bad, 13, 'x'))
		send(t, conn, client, bytes.Repeat([]byte{0xFF}, 9000))
		send(t, conn, client, goodReply(request))
	})
	got, err := New(server, unusedServer(t)).Lookup(t.Context(), core.GameHosts())
	checkAll(t, got, err)
}

func TestLookupReadsALargeReply(t *testing.T) {
	text := record(pointerToQuestion, 16, 1, strings.Repeat("\x01t", 100))
	server := startServer(t, func(conn *net.UDPConn, client netip.AddrPort, request []byte) {
		records := slices.Repeat([]string{text}, 40) // 8480 bytes
		records = append(records, recordA(pointerToQuestion, goodAddress))
		send(t, conn, client, answerTo(request, records...))
	})
	got, err := New(server, unusedServer(t)).Lookup(t.Context(), core.GameHosts())
	checkAll(t, got, err)
}

func TestLookupAsksTheFallbackAfterABadAnswer(t *testing.T) {
	primary := startServer(t, func(conn *net.UDPConn, client netip.AddrPort, request []byte) {
		send(t, conn, client, answerTo(request, recordA(pointerToQuestion, "127.0.0.1")))
	})
	fallback := startServer(t, func(conn *net.UDPConn, client netip.AddrPort, request []byte) {
		send(t, conn, client, goodReply(request))
	})
	got, err := New(primary, fallback).Lookup(t.Context(), core.GameHosts())
	checkAll(t, got, err)
}

func TestLookupGivesNoPartialResult(t *testing.T) {
	server := startServer(t, func(conn *net.UDPConn, client netip.AddrPort, request []byte) {
		if bytes.Contains(request, []byte("discovery")) {
			send(t, conn, client, answerTo(request))
			return
		}
		send(t, conn, client, goodReply(request))
	})
	got, err := New(server, server).Lookup(t.Context(), core.GameHosts())
	if err == nil || got != nil {
		t.Fatalf("Lookup = %v, %v, want only an error", got, err)
	}
	if !strings.Contains(err.Error(), core.HostDiscovery) || !strings.Contains(err.Error(), server.String()) {
		t.Errorf("the error names neither host nor server: %v", err)
	}
}

func TestLookupRefusesAnInvalidName(t *testing.T) {
	if got, err := New(unusedServer(t), unusedServer(t)).Lookup(t.Context(), []string{"a..b"}); err == nil {
		t.Errorf("Lookup = %v, want an error", got)
	}
}

func TestQueryIDsAreRandom(t *testing.T) {
	var lock sync.Mutex
	seen := map[string]bool{}
	server := startServer(t, func(conn *net.UDPConn, client netip.AddrPort, request []byte) {
		lock.Lock()
		seen[string(request[:2])] = true
		lock.Unlock()
		send(t, conn, client, goodReply(request))
	})
	resolver := New(server, unusedServer(t))
	for range 8 {
		got, err := resolver.Lookup(t.Context(), core.GameHosts())
		checkAll(t, got, err)
	}
	lock.Lock()
	defer lock.Unlock()
	// 32 random IDs with fewer than 24 different values do not happen by chance.
	if len(seen) < 24 {
		t.Errorf("32 queries used %d IDs", len(seen))
	}
}

// pipeResolver replaces the network, so that a test can run in fake time. The dial
// function gets the address of the server and the other end of the connection.
func pipeResolver(serve func(server string, conn net.Conn)) *Resolver {
	resolver := New(PublicServers())
	resolver.dial = func(_ context.Context, _, address string) (net.Conn, error) {
		client, server := net.Pipe()
		go serve(address, server)
		return client, nil
	}
	return resolver
}

func readRequest(conn net.Conn) []byte {
	buffer := make([]byte, 512)
	n, err := conn.Read(buffer)
	if err != nil {
		return nil
	}
	return buffer[:n]
}

// UDP can lose a packet. The same query goes again, and one lost packet costs 2 seconds.
func TestLookupRepeatsALostQuery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		got, err := pipeResolver(func(server string, conn net.Conn) {
			lost, request := readRequest(conn), readRequest(conn)
			if request == nil {
				return // the lookup gave up, and its result fails the test
			}
			if server != "8.8.8.8:53" || !bytes.Equal(lost, request) {
				t.Errorf("%s got %x and then %x", server, lost, request)
				return
			}
			if _, err := conn.Write(goodReply(request)); err != nil {
				t.Errorf("send the reply: %v", err)
			}
		}).Lookup(t.Context(), core.GameHosts())
		checkAll(t, got, err)
		if took := time.Since(start); took != 2*time.Second {
			t.Errorf("took %v, want 2s", took)
		}
	})
}

// A slow reply to the first query still counts after the second one.
func TestLookupAcceptsALateReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		got, err := pipeResolver(func(_ string, conn net.Conn) {
			request := readRequest(conn)
			readRequest(conn)
			time.Sleep(time.Second)
			if _, err := conn.Write(goodReply(request)); err != nil {
				t.Errorf("send the reply: %v", err)
			}
		}).Lookup(t.Context(), core.GameHosts())
		checkAll(t, got, err)
		if took := time.Since(start); took != 3*time.Second {
			t.Errorf("took %v, want 3s", took)
		}
	})
}

// AC-8: four names in parallel and 5 seconds for each server give 10 seconds, not 40.
func TestLookupStopsAfterTenSecondsOfSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		_, err := pipeResolver(func(_ string, conn net.Conn) {
			readRequest(conn)
		}).Lookup(t.Context(), core.GameHosts())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error = %v, want a deadline", err)
		}
		if took := time.Since(start); took != 10*time.Second {
			t.Errorf("took %v, want 10s", took)
		}
	})
}

// Wrong replies must not extend the wait for a server.
func TestLookupLeavesAServerThatSendsOnlyWrongReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		got, err := pipeResolver(func(server string, conn net.Conn) {
			request := readRequest(conn)
			if server == "1.1.1.1:53" {
				if _, err := conn.Write(goodReply(request)); err != nil {
					t.Errorf("send the good reply: %v", err)
				}
				return
			}
			wrong := edited(badReply(request), 0, request[0]^0xFF)
			for {
				if _, err := conn.Write(wrong); err != nil {
					return
				}
				time.Sleep(time.Second)
			}
		}).Lookup(t.Context(), core.GameHosts())
		checkAll(t, got, err)
		if took := time.Since(start); took != 5*time.Second {
			t.Errorf("took %v, want 5s", took)
		}
		time.Sleep(time.Second) // the server wakes up and sees the closed connection
	})
}

func TestLookupStopsWhenTheContextIsCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(2*time.Second, cancel)
		start := time.Now()
		_, err := pipeResolver(func(server string, conn net.Conn) {
			if server != "8.8.8.8:53" {
				t.Errorf("%s got a query after the cancellation", server)
			}
			readRequest(conn)
		}).Lookup(ctx, core.GameHosts())
		if !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want a cancellation", err)
		}
		if took := time.Since(start); took != 2*time.Second {
			t.Errorf("took %v, want 2s", took)
		}
	})
}

func TestMessageNamesTheHostAndTheServers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		resolver := New(PublicServers())
		resolver.dial = func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("CAUSE") }
		_, err := resolver.Lookup(t.Context(), core.GameHosts())
		failure, ok := errors.AsType[*NoAddressError](err)
		want := "No address for merged-nms-auth.nomanssky.com. The DNS servers 8.8.8.8 and 1.1.1.1 did not give one."
		if !ok || failure.Message() != want || !strings.Contains(err.Error(), "CAUSE") {
			t.Errorf("error = %v", err)
		}
	})
}
