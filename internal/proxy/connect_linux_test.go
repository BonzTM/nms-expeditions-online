package proxy_test

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
)

// fullListener returns a port that drops each new connection, as a firewall can do. Its
// queue has one place, and nobody accepts what waits there.
func fullListener(t *testing.T) uint16 {
	t.Helper()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := syscall.Close(fd); closeErr != nil {
			t.Error(closeErr)
		}
	})
	if err = syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	if err = syscall.Listen(fd, 0); err != nil {
		t.Fatal(err)
	}
	name, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	address, ok := name.(*syscall.SockaddrInet4)
	if !ok {
		t.Fatalf("address = %T", name)
	}
	for range 10 {
		dialer := net.Dialer{Timeout: 200 * time.Millisecond}
		conn, err := dialer.DialContext(t.Context(), "tcp", fmt.Sprintf("127.0.0.1:%d", address.Port))
		if err != nil {
			return netip.MustParseAddrPort(fmt.Sprintf("127.0.0.1:%d", address.Port)).Port()
		}
		t.Cleanup(func() { _ = conn.Close() })
	}
	t.Fatal("the port still answers")
	return 0
}

// AC-12: the connect has the limit of one step, not only the total one of 120 seconds.
func TestConnectTimeout(t *testing.T) {
	t.Parallel()
	u := newUpstream(t)
	p := startProxy(t, u, func(c *proxy.GameConfig) {
		c.Upstream.Port = fullListener(t)
		c.Upstream.Timeouts.Step = 100 * time.Millisecond
	})
	started := time.Now()
	g := p.ask(t, core.HostStatic, request("GET", "/x", core.HostStatic))
	if took := time.Since(started); g.status != http.StatusGatewayTimeout || took > 5*time.Second {
		t.Errorf("status %d after %v", g.status, took)
	}
}
