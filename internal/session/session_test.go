package session_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/session"
)

func TestOrderOfStartAndStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		mustStart(t, s)
		if got := c.takeEvents(); !slices.Equal(got, startSteps()) {
			t.Errorf("start = %q\n want %q", got, startSteps())
		}
		if got := c.trusted(); !slices.Equal(got, []string{"CA 1"}) {
			t.Errorf("CAs while it runs = %q", got)
		}
		mustStop(t, s)
		got := c.takeEvents()
		if len(got) != 3 || got[0] != stepRemove {
			t.Errorf("stop = %q, want the CA first and then both servers", got)
		}
		c.requireClean(t)
	})
}

func TestNoRevocationListOutsideWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(false)
		mustStart(t, s)
		if got := c.takeEvents(); slices.Contains(got, stepListenCRL) || slices.Contains(got, stepRevocation) {
			t.Errorf("start = %q", got)
		}
		mustStop(t, s)
		c.requireClean(t)
	})
}

// AC-17: a failed start leaves nothing, and the next start works.
func TestFailureAtEachStep(t *testing.T) {
	problems := map[string]session.Problem{
		stepListen: session.ProblemPort, stepListenCRL: session.ProblemPort,
		stepLookup: session.ProblemAddresses, stepRoots: session.ProblemNoRoots,
		stepCertify: session.ProblemServers, stepGame: session.ProblemServers,
		stepRevocation: session.ProblemServers, stepAdd: session.ProblemTrust,
	}
	for i, step := range startSteps() {
		if step == stepLeftovers {
			continue // it only warns, see TestLeftoverThatStays
		}
		t.Run(step, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newComputer()
				s := c.session(true)
				c.plan(step, errPlanned)
				failure := failureOf(t, s.Start(t.Context(), expedition(t)), problems[step])
				if !errors.Is(failure, errPlanned) || failure.Cleanup != nil {
					t.Errorf("error = %v, cleanup = %v", failure, failure.Cleanup)
				}
				if got := c.takeEvents(); !slices.Equal(got[:i+1], startSteps()[:i+1]) {
					t.Errorf("steps = %q", got)
				}
				if i < slices.Index(startSteps(), stepLeftovers)+1 {
					// Only the CA of the crash can be there: the start did not reach its removal.
					delete(c.store, "CA of a crash")
				}
				c.requireClean(t)
				if err := s.Stop(); err != nil {
					t.Errorf("Stop after the failure: %v", err)
				}
				c.plan(step, nil)
				mustStart(t, s)
				mustStop(t, s)
				c.requireClean(t)
			})
		})
	}
}

// A CA that nobody can remove must not end the use of the program. The player gets the
// command, and the start continues. The next start tries again.
func TestLeftoverThatStays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		c.plan(stepLeftovers, errPlanned)
		mustStart(t, s)
		if got := c.takeEvents(); !slices.Equal(got, startSteps()) {
			t.Errorf("steps = %q", got)
		}
		text := c.console.all()
		if !strings.Contains(text, "WARNING: ") || !strings.Contains(text, "\n  "+manualCommand+"leftover") ||
			!strings.Contains(text, errPlanned.Error()) {
			t.Errorf("console = %q", text)
		}
		mustStop(t, s)
		if got := c.trusted(); !slices.Equal(got, []string{"CA of a crash"}) {
			t.Errorf("CAs = %q, want only the one that nobody can remove", got)
		}
		c.plan(stepLeftovers, nil)
		warned := c.console.all()
		mustStart(t, s)
		mustStop(t, s)
		c.requireClean(t)
		if text := strings.TrimPrefix(c.console.all(), warned); strings.Contains(text, "WARNING") {
			t.Errorf("console of a start without a leftover = %q", text)
		}
	})
}

// This CA is from a run of the same process, so its next Stop still removes it.
func TestOwnLeftoverIsNotForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		mustStart(t, s)
		c.plan(stepRemove, errPlanned)
		requireProblem(t, s.Stop(), session.ProblemRemoval)
		c.plan(stepLeftovers, errPlanned)
		mustStart(t, s)
		c.plan(stepRemove, nil)
		mustStop(t, s)
		c.requireClean(t)
	})
}

// stopFromMany calls Stop from several goroutines, and wants the same result for all.
func stopFromMany(s *session.Session) []error {
	results := make([]error, 4)
	var group sync.WaitGroup
	for i := range results {
		group.Go(func() { results[i] = s.Stop() })
	}
	group.Wait()
	return results
}

// AC-16: Stop or the end of the context during any step ends the start and leaves nothing.
func TestInterruptedStart(t *testing.T) {
	interrupts := map[string]func(s *session.Session, cancel func()){
		"Stop":    func(s *session.Session, _ func()) { stopFromMany(s) },
		"context": func(_ *session.Session, cancel func()) { cancel() },
	}
	for name, interrupt := range interrupts {
		for i, step := range startSteps() {
			t.Run(name+" during "+step, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c := newComputer()
					delete(c.store, "CA of a crash")
					s := c.session(true)
					release := c.hold(step)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					var group sync.WaitGroup
					group.Go(func() { requireProblem(t, s.Start(ctx, expedition(t)), session.ProblemStopped) })
					synctest.Wait()
					group.Go(func() { interrupt(s, cancel) })
					synctest.Wait()
					release()
					group.Wait()
					c.requireClean(t)
					if got := c.takeEvents(); !slices.Equal(got[:i+1], startSteps()[:i+1]) ||
						i+1 < len(startSteps()) && slices.Contains(got, startSteps()[i+1]) {
						t.Errorf("steps = %q, want none after %q", got, step)
					}
					mustStart(t, s)
					mustStop(t, s)
				})
			})
		}
	}
}

func TestStopInOtherStates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		mustStop(t, s) // nothing ran
		if got := c.takeEvents(); len(got) != 0 {
			t.Errorf("Stop without a start did %q", got)
		}
		mustStart(t, s)
		c.takeEvents()
		for _, err := range stopFromMany(s) {
			if err != nil {
				t.Errorf("Stop: %v", err)
			}
		}
		mustStop(t, s)
		if got := c.takeEvents(); len(got) != 3 {
			t.Errorf("five stops did %q", got)
		}
		c.requireClean(t)
	})
}

func TestStartWhileRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		mustStart(t, s)
		c.takeEvents()
		requireProblem(t, s.Start(t.Context(), expedition(t)), session.ProblemRunning)
		if got := c.takeEvents(); len(got) != 0 {
			t.Errorf("the second start did %q", got)
		}
		mustStop(t, s)
	})
}

// The context is for the start. Its end later must not close the connections before the
// CA is gone.
func TestContextEndsAfterTheStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		ctx, cancel := context.WithCancel(t.Context())
		if err := s.Start(ctx, expedition(t)); err != nil {
			t.Fatal(err)
		}
		c.takeEvents()
		cancel()
		time.Sleep(time.Hour)
		if got := c.takeEvents(); len(got) != 0 {
			t.Errorf("the end of the context did %q", got)
		}
		mustStop(t, s)
		c.requireClean(t)
	})
}

func TestStartWithAnEndedContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		requireProblem(t, c.session(true).Start(ctx, expedition(t)), session.ProblemStopped)
		if got := c.takeEvents(); len(got) != 0 {
			t.Errorf("steps = %q", got)
		}
	})
}

// AC-16: the player gets the command, the ports close anyway, and the next Stop tries again.
func TestFailedRemoval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		mustStart(t, s)
		c.plan(stepRemove, errPlanned)
		for _, err := range stopFromMany(s) {
			failure := failureOf(t, err, session.ProblemRemoval)
			if !errors.Is(err, errPlanned) || !strings.Contains(failure.Message(), manualCommand+"CA 1") {
				t.Errorf("message = %s", failure.Message())
			}
		}
		if len(c.ports) != 0 || len(c.servers) != 0 {
			t.Errorf("left: ports %v, servers %v", c.ports, c.servers)
		}
		requireProblem(t, s.Stop(), session.ProblemRemoval)
		c.plan(stepRemove, nil)
		mustStop(t, s)
		c.requireClean(t)
	})
}

// The CA that stayed is not forgotten when the next start fails before it removes leftovers.
func TestStartAfterAFailedRemoval(t *testing.T) {
	for _, step := range []string{stepListen, ""} {
		synctest.Test(t, func(t *testing.T) {
			c := newComputer()
			s := c.session(true)
			mustStart(t, s)
			c.plan(stepRemove, errPlanned)
			requireProblem(t, s.Stop(), session.ProblemRemoval)
			c.plan(stepRemove, nil)
			if step == "" {
				mustStart(t, s)
				if got := c.trusted(); !slices.Equal(got, []string{"CA 2"}) {
					t.Errorf("CAs = %q", got)
				}
				mustStop(t, s)
			} else {
				c.plan(step, errPlanned)
				requireProblem(t, s.Start(t.Context(), expedition(t)), session.ProblemPort)
			}
			c.requireClean(t)
		})
	}
}

func TestFailedStartAndFailedRemoval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		c.plan(stepAdd, errPlanned)
		c.plan(stepRemove, errPlanned)
		failure := failureOf(t, s.Start(t.Context(), expedition(t)), session.ProblemTrust)
		if failure.Cleanup == nil || !strings.Contains(failure.Message(), manualCommand+"CA 1") {
			t.Errorf("message = %s", failure.Message())
		}
		c.plan(stepRemove, nil)
		mustStop(t, s)
		c.requireClean(t)
	})
}

func TestConnectionThatDoesNotEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		mustStart(t, s)
		c.plan(stepStopGame, errPlanned)
		requireProblem(t, s.Stop(), session.ProblemConnections)
		if got := c.trusted(); len(got) != 0 {
			t.Errorf("CAs = %q", got)
		}
		c.plan(stepStopGame, nil)
		mustStop(t, s)
		c.requireClean(t)
	})
}

// A server that did not end is not forgotten by the next start or an uninstall.
func TestNextCallsKeepTheOldServer(t *testing.T) {
	for name, next := range map[string]func(t *testing.T, s *session.Session) int{
		"start": func(t *testing.T, s *session.Session) int {
			t.Helper()
			mustStart(t, s)
			return 2 // the old server and the new one
		},
		"uninstall": func(t *testing.T, s *session.Session) int {
			t.Helper()
			if err := s.RemoveLeftovers(); err != nil {
				t.Fatal(err)
			}
			return 1
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newComputer()
				s := c.session(false)
				mustStart(t, s)
				c.plan(stepStopGame, errPlanned)
				requireProblem(t, s.Stop(), session.ProblemConnections)
				want := next(t, s)
				c.plan(stepStopGame, nil)
				c.takeEvents()
				mustStop(t, s)
				stops := slices.DeleteFunc(c.takeEvents(), func(step string) bool { return step != stepStopGame })
				if len(stops) != want {
					t.Errorf("%d servers stopped, want %d", len(stops), want)
				}
				c.requireClean(t)
			})
		})
	}
}

// Windows gives a closed console 5 seconds. The player gets the command only while the CA
// can still be there.
func TestStopHasALimit(t *testing.T) {
	for _, tt := range []struct {
		step                 string
		windows, wantCommand bool
	}{{stepRemove, true, true}, {stepStopGame, true, false}, {stepRemove, false, false}} {
		synctest.Test(t, func(t *testing.T) {
			c := newComputer()
			s := c.session(tt.windows)
			mustStart(t, s)
			release := c.hold(tt.step)
			started := time.Now()
			message := failureOf(t, s.Stop(), session.ProblemStopTimeout).Message()
			if took := time.Since(started); took < 2*time.Second || took > 4*time.Second {
				t.Errorf("%s: Stop took %v", tt.step, took)
			}
			if strings.Contains(message, manualCommand+"CA 1") != tt.wantCommand ||
				strings.Contains(message, "certificate") != tt.wantCommand {
				t.Errorf("%+v: message = %s", tt, message)
			}
			requireProblem(t, s.Start(t.Context(), expedition(t)), session.ProblemRunning)
			release()
			mustStop(t, s)
			c.requireClean(t)
		})
	}
}

// Each server can need two seconds. Together they must not need four.
func TestServersStopAtTheSameTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		mustStart(t, s)
		c.slow[stepStopGame], c.slow[stepStopCRL] = 2*time.Second, 2*time.Second
		started := time.Now()
		mustStop(t, s)
		if took := time.Since(started); took != 2*time.Second {
			t.Errorf("Stop took %v", took)
		}
		c.requireClean(t)
	})
}

func startIn(t *testing.T, s *session.Session) (time.Duration, error) {
	t.Helper()
	started := time.Now()
	err := s.Start(t.Context(), expedition(t))
	return time.Since(started), err
}

const closeTheGame = "close the game first"

func TestBusyPort(t *testing.T) {
	for name, windows := range map[string]bool{"Windows": true, "Linux": false} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newComputer()
				c.plan(stepListen, errBusy)
				took, err := startIn(t, c.session(windows))
				message := failureOf(t, err, session.ProblemPortBusy).Message()
				if !strings.Contains(message, "Port 443 is already in use") || strings.Contains(message, closeTheGame) != (runtime.GOOS == "windows") {
					t.Errorf("message = %s", message)
				}
				if windows && took != 4*time.Second || !windows && took != 0 {
					t.Errorf("the start took %v", took)
				}
				if got := c.takeEvents(); slices.Contains(got, stepLeftovers) {
					t.Errorf("steps = %q: the CA can belong to the copy that has the port", got)
				}
			})
		})
	}
}

// An uninstall has its own call. The CA of a crash goes, and a running proxy keeps its CA.
func TestRemoveLeftovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		c.plan(stepLeftovers, errPlanned)
		failure := failureOf(t, s.RemoveLeftovers(), session.ProblemLeftover)
		if !strings.Contains(failure.Message(), manualCommand+"leftover") {
			t.Errorf("message = %s", failure.Message())
		}
		c.plan(stepLeftovers, nil)
		c.takeEvents()
		if err := s.RemoveLeftovers(); err != nil {
			t.Fatal(err)
		}
		if got := c.takeEvents(); !slices.Equal(got, []string{stepLeftovers}) {
			t.Errorf("steps = %q", got)
		}
		c.requireClean(t)
		mustStart(t, s)
		requireProblem(t, s.RemoveLeftovers(), session.ProblemRunning)
		if got := c.trusted(); !slices.Equal(got, []string{"CA 1"}) {
			t.Errorf("CAs of the running proxy = %q", got)
		}
		mustStop(t, s)
		c.requireClean(t)
	})
}

func TestStartGetsThePortLater(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		c.plan(stepListen, errBusy)
		time.AfterFunc(1100*time.Millisecond, func() { c.plan(stepListen, nil) })
		if took, err := startIn(t, s); err != nil || took != 1250*time.Millisecond {
			t.Errorf("the start took %v: %v", took, err)
		}
		mustStop(t, s)
		c.plan(stepListen, errBusy)
		time.AfterFunc(time.Second, func() { stopFromMany(s) })
		took, err := startIn(t, s)
		requireProblem(t, err, session.ProblemStopped)
		if took != time.Second {
			t.Errorf("Stop ended the wait after %v", took)
		}
		c.plan(stepListen, errPlanned)
		if took, err := startIn(t, s); took != 0 {
			t.Errorf("another failure took %v: %v", took, err)
		}
		synctest.Wait()
	})
}

// Both ports share one limit, or a start could take more than the 15 seconds of AC-8.
func TestPortsShareOneLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		c.plan(stepListen, errBusy)
		c.plan(stepListenCRL, errBusy)
		time.AfterFunc(3*time.Second, func() { c.plan(stepListen, nil) })
		took, err := startIn(t, c.session(true))
		if failure := failureOf(t, err, session.ProblemPortBusy); failure.Port != 18625 || took != 4*time.Second {
			t.Errorf("port %d after %v, want 18625 after 4s", failure.Port, took)
		}
	})
}

func TestMessagesSayWhatToDo(t *testing.T) {
	cause := errors.New("CAUSE")
	for problem, want := range map[session.Problem][]string{
		session.ProblemPortBusy:    {"443", "copy of this program"},
		session.ProblemPort:        {"443", "CAUSE", "administrator", "antivirus"},
		session.ProblemLeftover:    {"CAUSE", "COMMAND", "administrator"},
		session.ProblemAddresses:   {"UDP port 53"},
		session.ProblemNoRoots:     {"ca-certificates"}, // AC-31
		session.ProblemServers:     {"CAUSE"},
		session.ProblemTrust:       {"CAUSE", "administrator", "antivirus"},
		session.ProblemStopped:     {"stopped"},
		session.ProblemRemoval:     {"CAUSE", "COMMAND", "administrator"},
		session.ProblemConnections: {"CAUSE", "Close this program"},
		session.ProblemStopTimeout: {"Close this program"},
		session.ProblemRunning:     {"still running"},
		session.ProblemNotRunning:  {"not running"},
	} {
		failure := &session.Error{Problem: problem, Port: 443, Err: cause}
		if problem == session.ProblemLeftover || problem == session.ProblemRemoval {
			failure.Commands = []string{"COMMAND"}
		}
		for _, part := range want {
			if !strings.Contains(failure.Message(), part) {
				t.Errorf("problem %d: no %q in %q", problem, part, failure.Message())
			}
		}
		if strings.Contains(failure.Error(), "\n") {
			t.Errorf("problem %d: the text for the log has several lines", problem)
		}
	}
}

// explained is an error that has a text for the player.
type explained struct{ error }

func (explained) Message() string { return "No address for HOST." }

// The player gets the text of the resolver, and only the log has its cause.
func TestMessageOfAFailedLookup(t *testing.T) {
	cause := errors.New("CAUSE")
	for err, want := range map[error]string{
		cause: "Cannot find the real game servers.",
		fmt.Errorf("look up: %w", explained{cause}): "No address for HOST.",
	} {
		failure := &session.Error{Problem: session.ProblemAddresses, Err: err}
		want += "\nCheck the internet connection, and allow UDP port 53 to these servers in the firewall or VPN."
		if got := failure.Message(); got != want {
			t.Errorf("Message = %q, want %q", got, want)
		}
		if !strings.Contains(failure.Error(), "CAUSE") {
			t.Errorf("Error = %q", failure.Error())
		}
	}
}

func TestOneWarningForAllServers(t *testing.T) {
	down := func(hosts ...string) (report session.Report) {
		for i, host := range hosts {
			report.Warnings = append(report.Warnings, session.Finding{Check: session.CheckUpstream, Host: host, Err: fmt.Errorf("reason %d", i)})
		}
		return report
	}
	untrusted := &tls.CertificateVerificationError{Err: errors.New("unknown authority")}
	untrustedOf := func(hosts ...string) session.Report {
		report := down(hosts...)
		for i := range report.Warnings {
			report.Warnings[i].Err = fmt.Errorf("connect: %w", untrusted)
		}
		return report
	}
	for want, report := range map[string]session.Report{
		"": down(),
		"The real server a does not answer: reason 0":                                                                         down("a"),
		"The real servers a, b, c do not answer.\nThe reason of the first: reason 0":                                          down("a", "b", "c"),
		"The real server a has a certificate that is not valid: connect: " + untrusted.Error():                                untrustedOf("a"),
		"The real servers a, b have a certificate that is not valid.\nThe reason of the first: connect: " + untrusted.Error(): untrustedOf("a", "b"),
		"The real servers a, b gave no good answer.\nThe reason of the first: reason 0": {
			Warnings: append(down("a").Warnings, untrustedOf("b").Warnings...),
		},
	} {
		if got := report.Warning(); got != want {
			t.Errorf("Warning = %q, want %q", got, want)
		}
	}
}
