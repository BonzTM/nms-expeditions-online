package main

import (
	"errors"
	"os"
	"strconv"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// unlock makes the other side usable and returns its number. It does not call Fd, because
// that makes a file block, and a Close then waits for the read.
func unlock(t *testing.T, window *os.File) (number int) {
	t.Helper()
	raw, err := window.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var numberErr, unlockErr error
	err = raw.Control(func(fd uintptr) {
		number, numberErr = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
		unlockErr = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0)
	})
	if err = errors.Join(err, numberErr, unlockErr); err != nil {
		t.Fatal(err)
	}
	return number
}

// launchInTerminal starts the program in a terminal of its own. The keyboard of the test is
// the other side, and closing it closes the window.
func (l *lab) launchInTerminal() (p *program, window *os.File) {
	l.t.Helper()
	window, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		l.t.Fatal(err)
	}
	number := unlock(l.t, window)
	terminal, err := os.OpenFile("/dev/pts/"+strconv.Itoa(number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		l.t.Fatal(err)
	}
	defer terminal.Close()
	p = l.prepare()
	p.input = window
	p.command.Stdin, p.command.Stdout, p.command.Stderr = terminal, terminal, terminal
	p.command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	collected := make(chan struct{})
	go func() {
		defer close(collected)
		p.collect(window)
	}()
	l.t.Cleanup(func() {
		_ = window.Close()
		<-collected
	})
	p.start()
	return p, window
}

func TestCtrlCInATerminal(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	p, _ := l.launchInTerminal()
	p.expect("\x1b[2J\x1b[H")
	p.startProxy()
	p.write("\x03")
	p.expect("Proxy stopped.")
	p.expect(pause)
	l.requireClean()
	p.write("\n")
	p.expect(choice)
	p.write("\x03")
	p.expectExit(0)
}

func TestClosedTerminal(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	for _, phase := range []string{"menu", "running"} {
		p, window := l.launchInTerminal()
		if phase == "running" {
			p.startProxy()
			if !l.isTrusted() {
				t.Fatal("the certificate is not there")
			}
		} else {
			p.expect(choice)
		}
		if err := window.Close(); err != nil {
			t.Fatal(err)
		}
		p.expectExit(128 + int(syscall.SIGHUP))
		l.requireClean()
	}
}
