//go:build !windows

package session

import (
	"errors"
	"syscall"
)

// claimPort needs no setting. A second listener on the port fails, also when the first one
// is on the wildcard address. Go sets SO_REUSEADDR, which only skips the wait after a stop.
func claimPort(uint16) func(network, address string, socket syscall.RawConn) error { return nil }

func isPortBusy(err error) bool { return errors.Is(err, syscall.EADDRINUSE) }
