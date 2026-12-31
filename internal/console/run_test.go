package console_test

import (
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/console"
)

const line = "=================================================="

// AC-17: a failed start returns to the menu, and the next one works.
func TestFailedStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile, installed: true})
		p.proxy.startFailure = planned("Port 443 is already in use.")
		p.enter("2")
		p.expect("Starting proxy server...\n\nLoaded expedition: SeasonId=7\n\nERROR: Port 443 is already in use.\n\nStopping proxy...\nProxy stopped.\n\n" + reminder)
		if strings.Contains(p.output(), "Proxy is running!") {
			t.Error("the program says that the proxy runs")
		}
		p.proxy.startFailure = nil
		p.enter("")
		p.enter("2")
		p.expect("Proxy is running!")
	})
}

// AC-18: only a good self-test invites the player.
func TestReport(t *testing.T) {
	good := "  Self-test passed: /season returns your expedition.\n  Launch No Man's Sky and enjoy your expedition.\n" + line
	later := "  Self-test passed: /season returns your expedition.\n" +
		"  But a real server has a problem. If the game shows no expedition, try again later.\n" + line
	bad := "  The self-test FAILED. The game will probably not get the expedition.\n  Stop the proxy and fix the problems above.\n" + line
	for name, test := range map[string]struct {
		report console.Report
		want   []string
		absent string
	}{
		"good":    {console.Report{}, []string{"\n" + line + "\n  Proxy is running!\n" + good, ready}, "FAILED"},
		"problem": {console.Report{Problems: []string{"DNS: wrong\nRestart"}}, []string{"\n  PROBLEM: DNS: wrong\n    Restart\n", bad, ready}, "enjoy"},
		"warning": {console.Report{Warning: "no answer"}, []string{"\n  WARNING: no answer\n", later, ready}, "enjoy"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := launch(t, setup{files: oneFile, installed: true})
				p.proxy.report = test.report
				p.enter("2")
				p.expect(test.want...)
				if strings.Contains(p.output(), test.absent) {
					t.Errorf("%q in %q", test.absent, p.output())
				}
			})
		})
	}
}

func TestFailedSelfTestStopsTheProxy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile, installed: true})
		p.proxy.testFailure = planned("The proxy is not running.")
		p.enter("2")
		p.expect("\nERROR: The proxy is not running.\n", "Stopping proxy...", pause)
		if p.proxy.isRunning() || strings.Contains(p.output(), "Proxy is running!") {
			t.Errorf("output = %q", p.output())
		}
	})
}

// AC-16: every way to stop ends the proxy in each phase. Ctrl+C and the end of the input
// end only the proxy.
func TestWaysToStop(t *testing.T) {
	ways := map[string]struct {
		stop func(p *program)
		ends os.Signal
	}{
		"Enter":        {func(p *program) { p.enter("") }, nil},
		"end of input": {func(p *program) { p.closeInput() }, nil},
		"Ctrl+C":       {func(p *program) { p.interrupt <- os.Interrupt }, nil},
		"SIGTERM":      {func(p *program) { p.terminate <- syscall.SIGTERM }, syscall.SIGTERM},
	}
	for name, way := range ways {
		for phase, wait := range map[string]time.Duration{"start": 0, "self-test": 90 * time.Second, "running": 3 * time.Minute} {
			if phase != "running" && (name == "Enter" || name == "end of input") {
				continue // the program reads no input before it runs
			}
			t.Run(name+" during "+phase, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := launch(t, setup{files: oneFile, installed: true})
					p.proxy.startTakes, p.proxy.testTakes = time.Minute, time.Minute
					p.enter("2")
					time.Sleep(wait)
					way.stop(p)
					p.expect("Stopping proxy...\nProxy stopped.\n\n" + reminder)
					if p.proxy.isRunning() || strings.Contains(p.output(), "ERROR") {
						t.Errorf("running = %v, output = %q", p.proxy.isRunning(), p.output())
					}
					switch {
					case way.ends != nil:
						p.expectEnd(way.ends)
						if tail := p.output()[p.seen:]; strings.Contains(tail, pause) || strings.Contains(tail, "NMS Expeditions Online") {
							t.Errorf("a question or a menu after the signal: %q", tail)
						}
					case name == "end of input":
						p.expectEnd(nil)
					default:
						p.expect(pause)
						p.enter("")
						p.enter("4")
						p.expectEnd(nil)
					}
				})
			})
		}
	}
}

// AC-16: signals during the removal do not stop it. A Ctrl+C is then forgotten, and a
// request to end is kept.
func TestSignalsDuringTheCleanup(t *testing.T) {
	for _, ends := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			p := launch(t, setup{files: oneFile, installed: true})
			p.proxy.stopTakes = time.Second
			p.enter("2")
			p.enter("")
			p.expect("Stopping proxy...")
			p.interrupt <- os.Interrupt
			if ends {
				p.terminate <- syscall.SIGTERM
			}
			synctest.Wait()
			if !p.proxy.isRunning() {
				t.Fatal("the removal was over before the signals")
			}
			time.Sleep(2 * time.Second)
			p.expect("Proxy stopped.")
			if ends {
				p.expectEnd(syscall.SIGTERM)
				return
			}
			if p.expect(pause); p.hasEnded() || strings.HasSuffix(p.output(), "Choice: ") {
				t.Errorf("the Ctrl+C was not forgotten: %q", p.output())
			}
		})
	}
}

func TestFailedRemovalShowsTheCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile, installed: true})
		p.proxy.stopFailure = planned("Run:\n  certutil -delstore Root 12")
		p.enter("2")
		p.enter("")
		p.expect("Stopping proxy...\n\nERROR: Run:\n  certutil -delstore Root 12\n\n" + reminder)
		if strings.Contains(p.output(), "Proxy stopped.") {
			t.Error("the program says that the proxy stopped")
		}
	})
}

// AC-2: the start continues when the mode cannot be repaired.
func TestUnreadableHostsFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile, installed: true})
		p.hosts.readableFailure = planned("Permission denied")
		p.enter("2")
		p.expect("WARNING: Permission denied\nThe game may not see the redirects.\n\nStarting proxy server...", "Proxy is running!")
	})
}

// AC-16: Ctrl+C or the end of the input at a question changes nothing.
func TestQuestionWithoutAnAnswer(t *testing.T) {
	for name, test := range map[string]struct {
		answers []string
		after   string // Ctrl+C
	}{
		"menu":      {nil, "Choice: \n" + reminder + "\n\nGoodbye!\n"},
		"install":   {[]string{"1"}, "Continue? (y/n): \n" + clearCode},
		"uninstall": {[]string{"3"}, "to confirm: \n\nUninstall cancelled.\n\n" + pause},
		"pause":     {[]string{"2", ""}, pause + "\n" + clearCode},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := launch(t, setup{files: oneFile, installed: true})
				for _, answer := range test.answers {
					p.enter(answer)
				}
				p.interrupt <- os.Interrupt
				p.expect(test.after)
				if name != "menu" {
					p.closeInput()
				}
				p.expectEnd(nil)
				if !p.hosts.installed {
					t.Error("the hosts file changed")
				}
			})
			synctest.Test(t, func(t *testing.T) {
				p := launch(t, setup{files: oneFile, installed: true})
				for _, answer := range test.answers {
					p.enter(answer)
				}
				p.closeInput()
				p.expectEnd(nil)
				if !p.hosts.installed || p.proxy.isRunning() {
					t.Error("the end of the input changed something")
				}
			})
		})
	}
}

// The answer that a player typed before Ctrl+C belongs to the next question, because only
// one read runs at a time.
func TestOneReadAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile})
		p.enter("1")
		p.interrupt <- os.Interrupt // the read of this question still waits
		p.expect("Continue? (y/n): \n", "Choice: ")
		p.enter("2")
		p.expect("Please install first.")
	})
}

// A signal does not stop the change of the hosts file.
func TestSignalDuringAChange(t *testing.T) {
	for _, ends := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			p := launch(t, setup{files: oneFile})
			p.hosts.during = func() {
				p.interrupt <- os.Interrupt
				if ends {
					p.terminate <- syscall.SIGHUP
				}
				time.Sleep(time.Second)
			}
			p.enter("1")
			p.enter("y")
			time.Sleep(2 * time.Second)
			p.expect("Hosts file updated successfully.")
			if !p.hosts.installed {
				t.Error("the change did not finish")
			}
			if ends {
				p.expectEnd(syscall.SIGHUP)
			} else if p.expect(pause); p.output()[p.seen:] != "" {
				t.Errorf("the Ctrl+C was not forgotten: %q", p.output()[p.seen:])
			}
		})
	}
}

// The first signal decides, also when it came while the program asked nothing.
func TestSignalBeforeAQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile})
		p.terminate <- syscall.SIGTERM
		p.expect("Goodbye!")
		p.expectEnd(syscall.SIGTERM)
		if !slices.Equal(p.proxy.calls, nil) {
			t.Errorf("calls = %q", p.proxy.calls)
		}
	})
}

// A Ctrl+C that comes before the start must not leave a start that begins after the stop.
func TestInterruptBeforeTheStart(t *testing.T) {
	for range 100 {
		synctest.Test(t, func(t *testing.T) {
			p := launch(t, setup{files: oneFile, installed: true})
			p.hosts.whenReadable = func() { p.interrupt <- os.Interrupt }
			p.hosts.readTakes = time.Millisecond // so the start can begin after the stop
			p.enter("2")
			time.Sleep(time.Second)
			if p.expect(pause); p.proxy.isRunning() {
				t.Error("the proxy runs after the stop")
			}
		})
	}
}

// The end of the input or a Ctrl+C can win against the signal that came with it. The exit
// code still belongs to the signal.
func TestSignalWithAnotherEnd(t *testing.T) {
	ends := map[string]func(p *program){
		"end of input": func(p *program) { p.closeInput() },
		"Ctrl+C":       func(p *program) { p.interrupt <- os.Interrupt },
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := launch(t, setup{files: oneFile})
				release := p.window.block() // the program ends slowly
				end(p)
				if name == "end of input" {
					release()
					time.Sleep(100 * time.Millisecond) // the signal comes last
				}
				synctest.Wait()
				p.terminate <- syscall.SIGHUP
				if name != "end of input" {
					release()
				}
				p.expectEnd(syscall.SIGHUP)
			})
		})
	}
}
