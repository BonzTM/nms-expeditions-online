package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"unicode/utf16"

	"golang.org/x/sys/windows"

	"github.com/BonzTM/nms-expeditions-online/internal/console"
)

const asAdministrator = "as administrator"

// sigBreak is SIGBREAK of signal.h, the signal of Ctrl+Break. The package syscall does not
// have it.
const sigBreak = syscall.Signal(21)

// isAdministrator has the last word. The manifest asks for the rights, but another program
// can start this one without them.
func isAdministrator() bool { return windows.GetCurrentProcessToken().IsElevated() }

// watchSignals gets Ctrl+C as os.Interrupt from Go. A closed window arrives as SIGTERM, and
// Go then holds the process for the 5 seconds that Windows allows.
//
// Go reports Ctrl+Break as Ctrl+C too. But Ctrl+Break ends the program, as in 1.1.3, so it
// needs a handler of its own. Windows asks the newest handler first.
// https://learn.microsoft.com/windows/console/setconsolectrlhandler
func watchSignals() (console.Signals, error) {
	interrupt, terminate := make(chan os.Signal, 1), make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	signal.Notify(terminate, syscall.SIGTERM)
	handler := windows.NewCallback(func(event uint32) uintptr {
		if event != windows.CTRL_BREAK_EVENT {
			return 0 // the handler of Go is next
		}
		select {
		case terminate <- sigBreak:
		default: // the program already ends
		}
		return 1
	})
	setHandler := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler")
	if done, _, err := setHandler.Call(handler, 1); done == 0 {
		return console.Signals{}, fmt.Errorf("watch Ctrl+Break: %w", err)
	}
	return console.Signals{Interrupt: interrupt, Terminate: terminate}, nil
}

// isClosedWindow is true for a closed console, the only SIGTERM that this program gets on
// Windows. A sign-out or a shutdown does not reach it: Windows ends the program without a
// message, and the CA stays until the next run or uninstall, as in 1.1.3.
func isClosedWindow(signal os.Signal) bool { return signal == syscall.SIGTERM }

// keyboard returns the console, or the pipe of another program.
func keyboard() io.Reader {
	handle := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if windows.GetConsoleMode(handle, &mode) != nil {
		return os.Stdin
	}
	return &consoleInput{handle: handle}
}

// consoleInput reads a console. os.Stdin cannot do it here: Ctrl+C ends the read without a
// character, and os.Stdin reports that as the end of the input. The program would then
// leave instead of going back to the menu.
type consoleInput struct {
	handle windows.Handle
	text   string // read and not yet returned
}

func (c *consoleInput) Read(buffer []byte) (int, error) {
	if c.text == "" {
		text, err := c.readConsole()
		if err != nil {
			return 0, err
		}
		c.text = text
	}
	count := copy(buffer, c.text)
	c.text = c.text[count:]
	return count, nil
}

func (c *consoleInput) readConsole() (string, error) {
	var units [1024]uint16
	for {
		var count uint32
		if err := windows.ReadConsole(c.handle, &units[0], uint32(len(units)), &count, nil); err != nil {
			return "", err
		}
		if count == 0 {
			continue // Ctrl+C or Ctrl+Break, and watchSignals has it
		}
		if units[0] == 0x1a { // Ctrl+Z at the start of a line
			return "", io.EOF
		}
		return string(utf16.Decode(units[:count])), nil
	}
}

// clearSequence is empty for a pipe or a file. An old console does not know the sequence
// and gets empty lines.
func clearSequence() string {
	handle := windows.Handle(os.Stdout.Fd())
	var mode uint32
	if windows.GetConsoleMode(handle, &mode) != nil {
		return ""
	}
	if windows.SetConsoleMode(handle, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) != nil {
		return strings.Repeat("\n", 30)
	}
	return "\x1b[2J\x1b[H"
}
