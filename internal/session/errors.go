package session

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
)

var (
	// ErrPortBusy means that another socket has the port. System.Listen returns it.
	ErrPortBusy = errors.New("the port is in use")
	// ErrNoRoots means that the system has no trusted authorities. System.Roots returns it.
	ErrNoRoots = errors.New("the system has no trusted certificate authorities")
)

// Problem is the reason of an Error.
type Problem int

// The problems of Start, then those of Stop, then those of the state. RemoveLeftovers gives
// ProblemLeftover or ProblemRunning. Start only warns of ProblemLeftover.
const (
	ProblemPortBusy Problem = iota + 1
	// ProblemPort is any other failure to open a port.
	ProblemPort
	// ProblemLeftover means that a CA of an earlier run is still trusted.
	ProblemLeftover
	ProblemAddresses
	ProblemNoRoots
	// ProblemServers means that the proxy or its certificates could not be made.
	ProblemServers
	ProblemTrust
	// ProblemStopped means that Stop or the context ended the start or the self-test.
	ProblemStopped

	// ProblemRemoval means that the CA of this process is still trusted.
	ProblemRemoval
	// ProblemConnections means that the CA is gone, but a connection did not end.
	ProblemConnections
	// ProblemStopTimeout means that the stop still runs. The CA can still be there if the
	// error has commands.
	ProblemStopTimeout

	// ProblemRunning means that Start found a proxy that runs or still stops.
	ProblemRunning
	// ProblemNotRunning means that the self-test found no proxy.
	ProblemNotRunning
)

// Error is the error of every method of Session. Error returns the text for a log and
// Message the text for the player.
type Error struct {
	Problem Problem
	// Port is the port of ProblemPortBusy and ProblemPort.
	Port uint16
	// Commands remove by hand the certificates of ProblemLeftover and ProblemRemoval, and
	// those that can still be there after ProblemStopTimeout.
	Commands []string
	// Cleanup is what the undo of a failed start could not take back, or nil.
	Cleanup *Error
	Err     error
}

func (e *Error) Error() string {
	text := "session: " + strings.ReplaceAll(e.summary(), "\n", " ")
	if e.Problem == ProblemAddresses {
		text += fmt.Sprintf(" (%v)", e.Err)
	}
	if e.Cleanup != nil {
		text += "; " + e.Cleanup.Error()
	}
	return text
}

func (e *Error) Unwrap() error { return e.Err }

// orNil returns an error that is nil when e is nil.
func (e *Error) orNil() error {
	if e == nil {
		return nil
	}
	return e
}

// Message says what happened and what the player can do. It can have several lines.
func (e *Error) Message() string {
	text := e.summary()
	if len(e.Commands) > 0 {
		text += "\nOpen a command prompt as administrator, and run:\n  " + strings.Join(e.Commands, "\n  ")
	}
	if e.Cleanup != nil {
		text += "\n" + e.Cleanup.Message()
	}
	return text
}

// allowProgram is the next step when the system refuses something.
const allowProgram = "\nStart this program with administrator rights, and allow it in the antivirus and the firewall."

func (e *Error) summary() string {
	switch e.Problem {
	case ProblemPortBusy:
		return e.busyPort()
	case ProblemPort:
		return fmt.Sprintf("Cannot listen on port %d: %v"+allowProgram, e.Port, e.Err)
	case ProblemLeftover:
		return fmt.Sprintf("The proxy certificate of an earlier run cannot be removed: %v", e.Err)
	case ProblemAddresses:
		return e.failedLookup() + "\n" +
			"Check the internet connection, and allow UDP port 53 to these servers in the firewall or VPN."
	case ProblemNoRoots:
		return "This system has no list of trusted certificate authorities, so the program cannot check the real game servers.\n" +
			"Install the package ca-certificates, and then start this program again."
	case ProblemServers:
		return fmt.Sprintf("Cannot start the proxy: %v", e.Err)
	case ProblemTrust:
		return fmt.Sprintf("The system does not accept the certificate of the proxy: %v"+allowProgram, e.Err)
	case ProblemStopped:
		return "The proxy was stopped before it was ready."
	case ProblemRemoval:
		return fmt.Sprintf("The certificate of the proxy cannot be removed: %v", e.Err)
	case ProblemConnections:
		return fmt.Sprintf("The proxy did not close all connections: %v\nClose this program before you start the proxy again.", e.Err)
	case ProblemStopTimeout:
		return e.stopTimeout()
	case ProblemRunning:
		return "The proxy is still running."
	case ProblemNotRunning:
		return "The proxy is not running."
	default:
		return fmt.Sprintf("The proxy failed: %v", e.Err)
	}
}

// failedLookup has the text of the resolver for the player, if there is one. Its cause has
// internal addresses and is only in Error.
func (e *Error) failedLookup() string {
	type explained interface {
		error
		Message() string
	}
	if failure, ok := errors.AsType[explained](e.Err); ok {
		return failure.Message()
	}
	return "Cannot find the real game servers."
}

func (e *Error) stopTimeout() string {
	text := "The proxy did not stop in time. Close this program."
	if len(e.Commands) > 0 {
		text += "\nIts certificate can still be there. The next start of the proxy removes it, or you can do it by hand."
	}
	return text
}

func (e *Error) busyPort() string {
	text := fmt.Sprintf("Port %d is already in use.\nClose any other copy of this program, web servers, VPNs, "+
		"or other software using port %d and try again.", e.Port, e.Port)
	if runtime.GOOS == "windows" { // a connection of the game keeps the port busy there
		text += "\nIf No Man's Sky is running, close the game first."
	}
	return text
}
