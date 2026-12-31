//go:build !windows

package main

import (
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/BonzTM/nms-expeditions-online/internal/console"
)

const asAdministrator = "as root (sudo)"

func isAdministrator() bool { return os.Geteuid() == 0 }

// watchSignals catches every signal that a terminal or a system sends to end a program. Go
// would write a stack trace for SIGQUIT, which is Ctrl+\, and end without a cleanup.
func watchSignals() (console.Signals, error) {
	// A closed pipe behind the standard output would end the program without a cleanup.
	signal.Ignore(syscall.SIGPIPE)
	interrupt, terminate := make(chan os.Signal, 1), make(chan os.Signal, 1)
	signal.Notify(interrupt, syscall.SIGINT)
	signal.Notify(terminate, syscall.SIGTERM, syscall.SIGQUIT)
	if !signal.Ignored(syscall.SIGHUP) { // nohup ignores it on purpose
		signal.Notify(terminate, syscall.SIGHUP)
	}
	return console.Signals{Interrupt: interrupt, Terminate: terminate}, nil
}

// isClosedWindow is false, because nothing here ends the process after a time.
func isClosedWindow(os.Signal) bool { return false }

func keyboard() io.Reader { return os.Stdin }

// clearSequence is empty for a pipe or a file, because nobody sees a console then.
func clearSequence() string {
	info, err := os.Stdout.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return ""
	}
	return "\x1b[2J\x1b[H"
}
