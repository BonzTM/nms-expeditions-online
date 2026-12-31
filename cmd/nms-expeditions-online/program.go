package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/BonzTM/nms-expeditions-online/internal/console"
	"github.com/BonzTM/nms-expeditions-online/internal/dns"
	"github.com/BonzTM/nms-expeditions-online/internal/hosts"
	"github.com/BonzTM/nms-expeditions-online/internal/session"
	"github.com/BonzTM/nms-expeditions-online/internal/truststore"
)

// computer is everything that the program uses or changes. A test gives other values. The
// program runs as root, so nothing outside of it can change them.
type computer struct {
	hosts    *hosts.File
	resolver session.Resolver
	store    session.TrustStore
	system   session.System
	// upstreamPort is the port of the real servers. Zero is 443.
	upstreamPort uint16
	// folder has the expedition files.
	folder string
}

func thisComputer() (computer, error) {
	path, err := hosts.DefaultPath()
	if err != nil {
		return computer{}, fmt.Errorf("find the hosts file: %w", err)
	}
	program, err := os.Executable()
	if err != nil {
		return computer{}, fmt.Errorf("find the folder of the program: %w", err)
	}
	return computer{
		hosts: hosts.New(path), resolver: dns.New(dns.PublicServers()),
		store: storeAdapter{truststore.MachineRoot()}, system: session.ThisSystem(), folder: filepath.Dir(program),
	}, nil
}

func runMenu(argument string) error { return startMenu(argument, isAdministrator(), thisComputer) }

// startMenu needs root or administrator rights.
func startMenu(argument string, hasRights bool, find func() (computer, error)) error {
	if !hasRights {
		return errors.New("This program must be run " + asAdministrator + ".") //nolint:staticcheck // the text of 1.1.3 for the player
	}
	c, err := find()
	if err != nil {
		return err
	}
	return c.runMenu(argument)
}

// runMenu connects the packages. The signals come first, so that none can end the program
// without the cleanup.
func (c computer) runMenu(argument string) error {
	signals, err := watchSignals()
	if err != nil {
		return err
	}
	out := console.NewOutput(os.Stdout)
	proxy := session.New(session.Adapters{
		Resolver: c.resolver, TrustStore: c.store, Certificates: makeCertificates,
		Proxy: proxyAdapter{out, c.upstreamPort}, Console: out,
	}, c.system)
	menu := console.New(console.Config{
		Input: keyboard(), Output: out, Clear: clearSequence(), Signals: signals,
		Hosts: hostsAdapter{c.hosts}, Proxy: sessionAdapter{proxy}, Folder: c.folder, Argument: argument,
	})
	ended := menu.Run()
	if isClosedWindow(ended) {
		finishStop(proxy.Stop)
	}
	if number, ok := ended.(syscall.Signal); ok {
		return signalError(number)
	}
	return nil
}

// finishStop keeps the process alive while a stop takes longer than its limit, so that a
// slow removal of the certificate can still finish. It has no limit of its own: Windows
// ends the process 5 seconds after the player closed the window.
func finishStop(stop func() error) {
	for {
		failure, ok := errors.AsType[*session.Error](stop())
		if !ok || failure.Problem != session.ProblemStopTimeout {
			return
		}
	}
}
