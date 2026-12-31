package console

import (
	"context"
	"strings"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

// Proxy is the proxy of this process. An error can have a method Message with the text for
// the player.
type Proxy interface {
	// Start returns when the proxy is ready.
	Start(ctx context.Context, expedition core.Expedition) error
	SelfTest(ctx context.Context) (Report, error)
	// Stop ends the proxy, a start and a self-test, and removes the certificate. It is safe
	// in each state, and it has a limit of its own.
	Stop() error
	// RemoveLeftovers removes the certificate of an earlier run.
	RemoveLeftovers() error
}

// Report is the result of the self-test, as texts for the player.
type Report struct {
	// Problems stop the game from getting the expedition.
	Problems []string
	// Warning is about the real servers. It is empty when they answer.
	Warning string
}

func (m *Menu) run() {
	m.showTitle("Start Proxy")
	if !m.hosts.Redirects().Installed {
		m.out.say("Hosts file not installed. Please install first.\n")
	} else if chosen := m.findExpedition(); chosen != nil {
		m.makeHostsReadable()
		m.runProxy(chosen.expedition)
	}
	m.prompts.pause()
}

// makeHostsReadable repairs the mode that 1.1.2 and older left. The game runs without root
// rights.
func (m *Menu) makeHostsReadable() {
	if err := m.hosts.MakeReadable(); err != nil {
		m.out.say("WARNING: " + messageOf(err) + "\nThe game may not see the redirects.\n")
	}
}

// runProxy runs the proxy until Enter, the end of the input or a signal. It stops it in
// each case, also after a failed start.
func (m *Menu) runProxy(expedition core.Expedition) {
	m.out.say("Starting proxy server...\n\nLoaded expedition: SeasonId=" + oneLine(expedition.SeasonID.String()))
	ctx, cancel := context.WithCancel(context.Background())
	why := m.startAndWait(ctx, expedition)
	if why == interrupted {
		m.out.say("")
	}
	cancel() // first, because the start can still be about to begin, and Stop does not see it then
	m.stopProxy()
	m.remindOfRedirects()
	m.prompts.forgetInterrupt()
}

// startAndWait returns when the proxy must stop. A signal ends the wait at once, and Stop
// then ends the start.
func (m *Menu) startAndWait(ctx context.Context, expedition core.Expedition) ending {
	started := make(chan result, 1)
	go func() { started <- m.start(ctx, expedition) }()
	start, why := await(m.prompts, started)
	if why != answered {
		return why
	}
	if start.err != nil {
		m.out.say("\nERROR: " + messageOf(start.err) + "\n")
		return answered
	}
	m.showReport(start.report)
	m.out.say("\nPress Enter to stop the proxy...\n")
	_, why = m.prompts.readLine()
	return why
}

// result is the result of the start and the self-test.
type result struct {
	report Report
	err    error
}

// start runs beside the menu, so it writes nothing.
func (m *Menu) start(ctx context.Context, expedition core.Expedition) result {
	if err := m.proxy.Start(ctx, expedition); err != nil {
		return result{err: err}
	}
	report, err := m.proxy.SelfTest(ctx)
	return result{report, err}
}

// showReport invites the player to start the game only after a good result.
func (m *Menu) showReport(report Report) {
	for _, problem := range report.Problems {
		m.out.say("\n  PROBLEM: " + indent(problem))
	}
	if report.Warning != "" {
		m.out.say("\n  WARNING: " + indent(report.Warning))
	}
	m.out.say("\n" + separator + "\n  Proxy is running!\n" + verdict(report) + "\n" + separator)
}

func verdict(report Report) string {
	const passed = "  Self-test passed: /season returns your expedition.\n"
	switch {
	case len(report.Problems) > 0:
		return "  The self-test FAILED. The game will probably not get the expedition.\n" +
			"  Stop the proxy and fix the problems above."
	case report.Warning != "":
		return passed + "  But a real server has a problem. If the game shows no expedition, try again later."
	default:
		return passed + "  Launch No Man's Sky and enjoy your expedition."
	}
}

func indent(text string) string { return strings.ReplaceAll(text, "\n", "\n    ") }

func (m *Menu) stopProxy() {
	m.out.say("Stopping proxy...")
	if err := m.proxy.Stop(); err != nil {
		m.out.say("\nERROR: " + messageOf(err) + "\n")
		return
	}
	m.out.say("Proxy stopped.\n")
}
