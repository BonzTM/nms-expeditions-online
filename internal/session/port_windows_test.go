package session_test

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"testing"

	"github.com/BonzTM/nms-expeditions-online/internal/session"
)

// listenShared opens a port with SO_REUSEADDR. On Windows two such programs can share it.
func listenShared(ctx context.Context, address string) (net.Listener, error) {
	config := net.ListenConfig{Control: func(_, _ string, socket syscall.RawConn) error {
		var failure error
		err := socket.Control(func(handle uintptr) {
			failure = syscall.SetsockoptInt(syscall.Handle(handle), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
		})
		if err != nil {
			return err
		}
		return failure
	}}
	return config.Listen(ctx, "tcp4", address)
}

// isExclusive reads the option back. Wine shares no port in any case, so it cannot show
// the effect of the option.
func isExclusive(t *testing.T, listener net.Listener) bool {
	t.Helper()
	tcp, ok := listener.(*net.TCPListener)
	if !ok {
		t.Fatalf("listener = %T", listener)
	}
	socket, err := tcp.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	const exclusiveAddrUse = -5 // SO_EXCLUSIVEADDRUSE
	value := 0
	var failure error
	err = socket.Control(func(handle uintptr) {
		value, failure = syscall.GetsockoptInt(syscall.Handle(handle), syscall.SOL_SOCKET, exclusiveAddrUse)
	})
	if err != nil || failure != nil {
		t.Fatal(err, failure)
	}
	return value != 0
}

// Another program must not take the connections of the game while the proxy runs.
func TestNobodyCanShareThePort(t *testing.T) {
	own, err := session.ThisSystem().Listen(t.Context(), freePort(t))
	if err != nil {
		t.Fatal(err)
	}
	defer own.Close()
	if !isExclusive(t, own) {
		t.Error("the port is not exclusive")
	}
	port := netip.MustParseAddrPort(own.Addr().String()).Port()
	if other, err := listenShared(t.Context(), own.Addr().String()); err == nil {
		_ = other.Close()
		t.Errorf("another program can also listen on port %d", port)
	}
}

// isWine finds a function that only Wine has.
func isWine() bool { return syscall.NewLazyDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil }

// A VPN that listens only on its own address does not disturb the proxy. A program on all
// addresses does. Wine asks the kernel of Linux, which refuses both.
func TestPortOnAnotherAddress(t *testing.T) {
	if isWine() {
		t.Skip("Wine does not have the rules of Windows for a shared port")
	}
	for address, busy := range map[string]bool{"127.0.0.2:0": false, "0.0.0.0:0": true} {
		other, err := net.Listen("tcp4", address)
		if err != nil {
			t.Fatal(err)
		}
		own, err := session.ThisSystem().Listen(t.Context(), netip.MustParseAddrPort(other.Addr().String()).Port())
		if errors.Is(err, session.ErrPortBusy) != busy || err != nil != busy {
			t.Errorf("with a program on %s: Listen = %v, want busy = %v", address, err, busy)
		}
		if err == nil {
			_ = own.Close()
		}
		_ = other.Close()
	}
}

func TestPortThatAnotherProgramShares(t *testing.T) {
	for _, address := range []string{"127.0.0.1:0", "0.0.0.0:0"} {
		other, err := listenShared(t.Context(), address)
		if err != nil {
			t.Fatal(err)
		}
		requireListenError(t, netip.MustParseAddrPort(other.Addr().String()).Port())
		if err := other.Close(); err != nil {
			t.Error(err)
		}
	}
}
