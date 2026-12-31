package console

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

const separator = "=================================================="

// Redirects says what the hosts file does with the game.
type Redirects struct {
	// Installed means that all redirects are active inside a valid block.
	Installed bool
	// Active means that a redirect is active, also one outside a valid block.
	Active bool
}

// HostsFile is the hosts file of the system. An error can have a method Message with the
// text for the player.
type HostsFile interface {
	// Redirects reports none for a file that cannot be read. A change names the reason.
	Redirects() Redirects
	// Install also makes the file readable, so it is useful when the redirects are there.
	Install() error
	Uninstall() error
	MakeReadable() error
}

// Config is what the menu needs. Every field without a comment is necessary.
type Config struct {
	Input  io.Reader
	Output *Output
	// Clear is what clears the console. It is empty when nobody sees the output.
	Clear   string
	Signals Signals
	Hosts   HostsFile
	Proxy   Proxy
	// Folder has the expedition files.
	Folder string
	// Argument is the expedition file that the player named, or empty.
	Argument string
}

// Menu is the text menu of one process.
type Menu struct {
	out     *Output
	clear   string
	prompts *prompts
	picker  *picker
	hosts   HostsFile
	proxy   Proxy
	folder  string
}

// New returns a menu that does nothing yet.
func New(config Config) *Menu {
	asking := &prompts{input: newInput(config.Input), out: config.Output, signals: config.Signals}
	return &Menu{
		out: config.Output, clear: config.Clear, prompts: asking,
		picker: &picker{folder: config.Folder, argument: config.Argument, prompts: asking},
		hosts:  config.Hosts, proxy: config.Proxy, folder: config.Folder,
	}
}

// Run shows the menu until the player leaves, the input ends or a signal comes. It returns
// the signal that ended the program, or nil. The proxy never runs after it.
func (m *Menu) Run() os.Signal {
	for m.showMenu() {
	}
	m.remindOfRedirects()
	m.out.say("Goodbye!")
	m.out.finish()
	m.prompts.awaitLateSignal()
	return m.prompts.terminated
}

// showMenu does one choice. It returns false when the program must end.
func (m *Menu) showMenu() bool {
	m.showTitle("")
	m.showStatus()
	if m.prompts.isTerminated() {
		return false
	}
	m.out.say("  1. Install (set up hosts file)\n" +
		"  2. Run (start proxy server)\n" +
		"  3. Uninstall (restore hosts file)\n" +
		"  4. Exit\n")
	choice, why := m.prompts.ask("Choice: ")
	if why != answered {
		return false
	}
	switch choice {
	case "1":
		m.install()
	case "2":
		m.run()
	case "3":
		m.uninstall()
	case "4":
		return false
	}
	return !m.prompts.isTerminated()
}

func (m *Menu) showTitle(section string) {
	if m.clear != "" {
		m.out.printRaw(m.clear + "\n")
	}
	m.out.say(separator + "\n   NMS Expeditions Online\n" + separator + "\n")
	if section != "" {
		m.out.say("--- " + section + " ---\n")
	}
}

func (m *Menu) showStatus() {
	m.out.say("  Hosts file: " + describe(m.hosts.Redirects()))
	found := m.picker.scan()
	m.showRefused(found)
	switch chosen := m.picker.pick(found); {
	case chosen != nil:
		m.out.say(fmt.Sprintf("  Expedition:  %s\n", chosen))
	case len(found.valid) > 0:
		m.out.say("  Expedition:  No file selected\n")
	default:
		m.out.say("  Expedition:  No usable JSON file found\n")
	}
}

func describe(redirects Redirects) string {
	switch {
	case redirects.Installed:
		return "INSTALLED"
	case redirects.Active:
		return "DAMAGED, select 1"
	default:
		return "Not installed"
	}
}

func (m *Menu) showRefused(found scan) {
	for _, file := range found.refused[:min(maxRefused, len(found.refused))] {
		m.out.say(fmt.Sprintf("  Not used:    %s: %s", nameOf(file.path), oneLine(file.reason.Error())))
	}
	if rest := len(found.refused) - maxRefused; rest > 0 {
		m.out.say(fmt.Sprintf("  ... and %d more", rest))
	}
}

// findExpedition returns nil after it told the player what is missing.
func (m *Menu) findExpedition() *file {
	found := m.picker.scan()
	chosen := m.picker.pick(found)
	if chosen != nil || len(found.valid) > 0 {
		return chosen
	}
	m.out.say("No usable expedition JSON file found!\n")
	m.showRefused(found)
	m.out.say("Download your expedition from:\n" +
		"  https://cwmonkey.github.io/nms-expeditions/\n\n" +
		"Place the downloaded JSON file in:\n  " + m.folder + "\n")
	return nil
}

func (m *Menu) install() {
	m.showTitle("Install")
	chosen := m.findExpedition()
	if chosen == nil {
		m.prompts.pause()
		return
	}
	m.out.say(fmt.Sprintf("Expedition: %s\n", chosen))
	m.out.say("This will modify your system hosts file to redirect\n" +
		"No Man's Sky API traffic through the local proxy.\n\n" +
		"The following entries will be added:\n")
	for _, host := range core.GameHosts() {
		m.out.say("  " + core.RedirectAddress + " " + host)
	}
	m.out.say("")
	if answer, why := m.prompts.ask("Continue? (y/n): "); why != answered || !strings.EqualFold(answer, "y") {
		return
	}
	success := "Hosts file updated successfully."
	if m.hosts.Redirects().Installed {
		success = "Already installed."
	}
	m.showResult(m.hosts.Install(), success)
	m.prompts.forgetInterrupt()
	m.prompts.pause()
}

func (m *Menu) uninstall() {
	m.showTitle("Uninstall")
	if m.hosts.Redirects().Active {
		m.uninstallRedirects()
	} else {
		// This also names a damaged block that has no redirect left.
		m.restoreComputer("Not currently installed.")
	}
	m.prompts.pause()
}

func (m *Menu) uninstallRedirects() {
	m.out.say("!!! WARNING !!!\n\n" +
		"If you are in the middle of an expedition, uninstalling\n" +
		"will prevent you from continuing that expedition save.\n" +
		"Your expedition progress will be LOST.\n\n" +
		"Make sure you have completed or abandoned your expedition\n" +
		"before uninstalling.\n")
	answer, why := m.prompts.ask("Type 'uninstall' to confirm: ")
	switch {
	case why == terminated:
	case why != answered || !strings.EqualFold(answer, "uninstall"):
		m.out.say("\nUninstall cancelled.\n")
	default:
		m.restoreComputer("Hosts file restored successfully.")
	}
}

// restoreComputer also removes a certificate that a crash left. An installation does not,
// because another copy of this program can run and use its certificate.
func (m *Menu) restoreComputer(success string) {
	hostsErr := m.hosts.Uninstall()
	certificateErr := m.proxy.RemoveLeftovers()
	m.showResult(hostsErr, success)
	if certificateErr != nil {
		m.out.say("ERROR: " + messageOf(certificateErr) + "\n")
	}
	m.prompts.forgetInterrupt()
}

func (m *Menu) showResult(err error, success string) {
	if err != nil {
		success = "ERROR: " + messageOf(err)
	}
	m.out.say("\n" + success + "\n")
}

func (m *Menu) remindOfRedirects() {
	if m.hosts.Redirects().Active {
		m.out.say("The hosts file redirects are still active.\n" +
			"The online features of the game stay offline until you run the proxy again or uninstall.\n")
	}
}

// messageOf prefers the text for the player to the text for a log.
func messageOf(err error) string {
	type explained interface {
		error
		Message() string
	}
	if failure, ok := errors.AsType[explained](err); ok {
		return failure.Message()
	}
	return err.Error()
}
