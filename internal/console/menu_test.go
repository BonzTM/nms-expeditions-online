package console_test

import (
	"strings"
	"testing"
	"testing/synctest"

	"github.com/BonzTM/nms-expeditions-online/internal/console"
)

func TestSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile})
		p.expect("Hosts file: Not installed\n  Expedition:  a.JSON (SeasonId=7)\n\n  1. Install (set up hosts file)\n" +
			"  2. Run (start proxy server)\n  3. Uninstall (restore hosts file)\n  4. Exit\n\nChoice: ")
		p.enter("1")
		p.expect("--- Install ---\n\nExpedition: a.JSON (SeasonId=7)\n", "  127.0.0.1 merged-nms-auth.nomanssky.com\n", "\nContinue? (y/n): ")
		p.enter("Y")
		p.expect("\nHosts file updated successfully.\n\n" + pause)
		p.enter("")
		p.expect("Hosts file: INSTALLED")
		p.enter("2")
		p.expect("--- Start Proxy ---\n\nStarting proxy server...\n\nLoaded expedition: SeasonId=7\n", "\n  Proxy is running!\n  Self-test passed: ", "enjoy your expedition", ready)
		if !p.proxy.isRunning() {
			t.Error("the proxy does not run")
		}
		p.enter("")
		p.expect("Stopping proxy...\nProxy stopped.\n\n" + reminder + "\n\n" + pause)
		if p.proxy.isRunning() {
			t.Error("the proxy runs after the stop")
		}
		p.enter("")
		p.enter("3")
		p.expect("!!! WARNING !!!", "Type 'uninstall' to confirm: ")
		p.enter("UNINSTALL")
		p.expect("\nHosts file restored successfully.\n\n" + pause)
		p.enter("")
		p.expect("Hosts file: Not installed")
		p.enter("4")
		p.expectEnd(nil)
		if p.hosts.installed || !strings.HasSuffix(p.output(), "Choice: Goodbye!\n") {
			t.Errorf("end = %q", p.output())
		}
	})
}

// A script can write all input at once.
func TestAllAnswersInOnePipe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile})
		p.enter("1\ny\n\n2\n\n\n3\nuninstall\n\n4")
		p.expect("Proxy is running!", "restored successfully")
		p.expectEnd(nil)
	})
}

func TestTheLastLineNeedsNoLineEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile})
		p.write("4")
		p.closeInput()
		p.expectEnd(nil)
		if strings.Contains(p.output(), "Choice: \n") {
			t.Errorf("the answer was not used: %q", p.output())
		}
	})
}

// A line that is longer than the buffer is one answer.
func TestLongLine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile})
		p.enter(strings.Repeat("9", 100_000))
		if got := strings.Count(p.output(), "Choice: "); got != 2 {
			t.Errorf("%d questions, want 2", got)
		}
	})
}

// The start of a long line can look like an answer that nobody gave.
func TestLongLineIsNoAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile})
		p.enter("1")
		p.enter("y" + strings.Repeat(" ", 4200) + "no")
		if p.hosts.installs != 0 {
			t.Error("the long line installed")
		}
		p.write("4" + strings.Repeat(" ", 5000)) // without a line end
		p.closeInput()
		p.expectEnd(nil)
		if got := strings.Count(p.output(), "Choice: "); got != 3 {
			t.Errorf("%d questions, want 3", got)
		}
	})
}

func TestOtherAnswersChangeNothing(t *testing.T) {
	for name, test := range map[string]struct {
		installed bool
		answers   []string
		want      string
	}{
		"menu":      {false, []string{"9"}, "Choice: "},
		"install":   {false, []string{"1", "yes"}, "Choice: "},
		"uninstall": {true, []string{"3", "y"}, "\nUninstall cancelled.\n\n" + pause},
		"run":       {false, []string{"2"}, "Hosts file not installed. Please install first.\n\n" + pause},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := launch(t, setup{files: oneFile, installed: test.installed})
				for _, answer := range test.answers {
					p.enter(answer)
				}
				p.expect(test.want)
				if p.hosts.installed != test.installed || len(p.proxy.calls) != 0 {
					t.Errorf("installed = %v, calls = %q", p.hosts.installed, p.proxy.calls)
				}
			})
		})
	}
}

// AC-3 and AC-4: what the menu says about each state of the hosts file, and what 3 does.
func TestStatesOfTheHostsFile(t *testing.T) {
	for name, test := range map[string]struct {
		redirects console.Redirects
		status    string
		uninstall string
	}{
		"installed": {console.Redirects{Installed: true, Active: true}, "INSTALLED\n", "Type 'uninstall' to confirm: "},
		"damaged":   {console.Redirects{Active: true}, "DAMAGED, select 1\n", "Type 'uninstall' to confirm: "},
		"absent":    {console.Redirects{}, "Not installed\n", "\nNot currently installed.\n\n" + pause},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := launch(t, setup{files: oneFile, installed: test.redirects.Installed, leftover: test.redirects.Active && !test.redirects.Installed})
				p.expect("  Hosts file: " + test.status)
				p.enter("3")
				p.expect("--- Uninstall ---\n\n", test.uninstall)
			})
		})
	}
}

// AC-3 and AC-5: the reason replaces the success, also when no redirect is active.
func TestFailedChangeOfTheHostsFile(t *testing.T) {
	for name, test := range map[string]struct {
		installed bool
		answers   []string
	}{
		"install":           {false, []string{"1", "y"}},
		"uninstall":         {true, []string{"3", "uninstall"}},
		"nothing installed": {false, []string{"3"}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := launch(t, setup{files: oneFile, installed: test.installed})
				p.hosts.failure = planned("the END marker is missing")
				for _, answer := range test.answers {
					p.enter(answer)
				}
				p.expect("\nERROR: the END marker is missing\n\n" + pause)
				for _, wrong := range []string{"success", "Not currently installed"} {
					if strings.Contains(p.output(), wrong) {
						t.Errorf("%q in %q", wrong, p.output())
					}
				}
			})
		})
	}
}

// AC-16: an uninstall removes the certificate of a crash. An installation does not,
// because another copy of the program can run and use its certificate.
func TestWhoRemovesOldCertificates(t *testing.T) {
	for name, test := range map[string]struct {
		installed bool
		answers   []string
		removes   bool
	}{
		"install":              {false, []string{"1", "y"}, false},
		"install again":        {true, []string{"1", "y"}, false},
		"uninstall":            {true, []string{"3", "uninstall"}, true},
		"cancelled uninstall":  {true, []string{"3", "no"}, false},
		"nothing is installed": {false, []string{"3"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := launch(t, setup{files: oneFile, installed: test.installed})
				p.proxy.leftoverFailure = planned("Run:\n  certutil -delstore Root 1234")
				for _, answer := range test.answers {
					p.enter(answer)
				}
				p.expect(pause)
				if got := strings.Contains(p.output(), "\nERROR: Run:\n  certutil -delstore Root 1234\n\n"); got != test.removes {
					t.Errorf("removes = %v, want %v: %q", got, test.removes, p.output())
				}
			})
		})
	}
}

// AC-2: an install repairs the mode, so it also runs when the redirects are there.
func TestInstallAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := launch(t, setup{files: oneFile, installed: true})
		p.enter("1")
		p.enter("y")
		p.expect("\nAlready installed.\n")
		if p.hosts.installs != 1 {
			t.Errorf("installs = %d", p.hosts.installs)
		}
	})
}

// AC-19
func TestReminderAtTheEnd(t *testing.T) {
	for name, state := range map[string]setup{"installed": {installed: true}, "damaged": {leftover: true}, "absent": {}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := launch(t, state)
				p.enter("4")
				p.expectEnd(nil)
				if want := state.installed || state.leftover; strings.Contains(p.output(), reminder) != want {
					t.Errorf("reminder = %v, want %v", !want, want)
				}
			})
		})
	}
}
