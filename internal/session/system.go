package session

import (
	"context"
	"crypto/x509"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strconv"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

// System is what a session uses of the computer. A test replaces it in the constructor.
// The program runs as root, so nothing outside the program can change it.
type System struct {
	// Windows means that the game uses the certificate store of the system. The session
	// then serves the revocation list, waits for a busy port, and trusts
	// only the store in the self-test.
	Windows bool
	// Listen opens the port on the loopback address and shares it with no other program.
	// The error is ErrPortBusy when another socket has it.
	Listen func(ctx context.Context, port uint16) (net.Listener, error)
	// Roots returns the authorities that the system trusts, or ErrNoRoots.
	Roots func() (*x509.CertPool, error)
	// LookupHost returns the IPv4 addresses that a program on this computer gets for a
	// name. It reads the hosts file.
	LookupHost func(ctx context.Context, host string) ([]netip.Addr, error)
}

// ThisSystem returns the real computer.
func ThisSystem() System {
	return System{
		Windows:    runtime.GOOS == "windows",
		Listen:     listenLoopback,
		Roots:      systemRoots,
		LookupHost: lookupHost,
	}
}

func lookupHost(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
}

// systemRoots finds a system without a CA bundle before the first connection fails (AC-31).
// Go reads the bundle only once for each process.
func systemRoots() (*x509.CertPool, error) {
	roots, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoRoots, err)
	}
	// Windows does not list its authorities in the pool.
	if runtime.GOOS != "windows" && roots.Equal(x509.NewCertPool()) {
		return nil, ErrNoRoots
	}
	return roots, nil
}

// listenLoopback opens a port on 127.0.0.1 with the settings of the system.
func listenLoopback(ctx context.Context, port uint16) (net.Listener, error) {
	config := net.ListenConfig{Control: claimPort(port)}
	address := net.JoinHostPort(core.RedirectAddress, strconv.Itoa(int(port)))
	listener, err := config.Listen(ctx, "tcp4", address)
	if err != nil && isPortBusy(err) {
		return nil, fmt.Errorf("%w: %w", ErrPortBusy, err)
	}
	return listener, err
}
