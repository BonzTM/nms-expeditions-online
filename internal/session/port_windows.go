package session

import (
	"errors"
	"os"
	"syscall"
)

const (
	// soExclusiveAddrUse is SO_EXCLUSIVEADDRUSE of winsock2.h: ((int)(~SO_REUSEADDR)).
	soExclusiveAddrUse = ^syscall.SO_REUSEADDR

	errAddressInUse  = syscall.Errno(10048) // WSAEADDRINUSE
	errAddressDenied = syscall.Errno(10013) // WSAEACCES, when the other socket is exclusive
)

// claimPort returns a function that runs between the creation of the socket and its bind.
// It makes the port exclusive: without that, another program with SO_REUSEADDR can take
// the connections of the game.
//
// The bind of 127.0.0.1 also succeeds when another program listens on all addresses. So a
// second socket first tries all addresses, without listen, and closes. That socket is not
// exclusive: its bind then fails after a bind of all addresses and succeeds after one of a
// single address, such as that of a VPN, which does not disturb the proxy. See
// https://learn.microsoft.com/windows/win32/winsock/using-so-reuseaddr-and-so-exclusiveaddruse
func claimPort(port uint16) func(network, address string, socket syscall.RawConn) error {
	return func(_, _ string, socket syscall.RawConn) error {
		if err := tryAllAddresses(port); err != nil {
			return err
		}
		var exclusiveErr error
		err := socket.Control(func(handle uintptr) {
			exclusiveErr = syscall.SetsockoptInt(syscall.Handle(handle), syscall.SOL_SOCKET, soExclusiveAddrUse, 1)
		})
		return errors.Join(err, os.NewSyscallError("setsockopt", exclusiveErr))
	}
}

// tryAllAddresses needs Winsock. The net package has started it when claimPort runs.
func tryAllAddresses(port uint16) (err error) {
	probe, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, syscall.IPPROTO_TCP)
	if err != nil {
		return os.NewSyscallError("socket", err)
	}
	defer func() { err = errors.Join(err, os.NewSyscallError("closesocket", syscall.Closesocket(probe))) }()
	return os.NewSyscallError("bind", syscall.Bind(probe, &syscall.SockaddrInet4{Port: int(port)}))
}

func isPortBusy(err error) bool {
	return errors.Is(err, errAddressInUse) || errors.Is(err, errAddressDenied)
}
