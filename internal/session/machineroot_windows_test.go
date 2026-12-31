//go:build machineroot

package session_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/session"
	"github.com/BonzTM/nms-expeditions-online/internal/truststore"
)

// WARNING: this file changes the real root store of the computer and uses the ports 443
// and 18625. Only CI sets the build tag machineroot, on a Windows runner that is deleted
// afterwards. Without GITHUB_ACTIONS=true the test fails before it opens the store. The
// command needs administrator rights:
//
//	go test -tags machineroot -count=1 -v -run "^TestMachineRoot" ./internal/session/

func runTool(t *testing.T, name string, arguments ...string) (string, error) {
	t.Helper()
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.CommandContext(t.Context(), filepath.Join(system, name), arguments...).CombinedOutput()
	return string(output), err
}

// inStore asks the tool of Windows, which is the second path to the store.
func inStore(t *testing.T, ca []byte) bool {
	t.Helper()
	_, err := runTool(t, "certutil.exe", "-store", "Root", truststore.ThumbprintOf(ca).String())
	return err == nil
}

// recorder keeps the CAs that the session made.
type recorder struct {
	storeAdapter
	cas [][]byte
}

func (r *recorder) Add(ca []byte) error {
	r.cas = append(r.cas, ca)
	return r.storeAdapter.Add(ca)
}

// curl.exe of Windows uses SChannel with the check of the revocation list. The second run
// has another CA, so a list that Windows cached from the first run would fail here.
func TestMachineRootSession(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Fatal("this test changes the real root store; it runs only on a disposable runner of GitHub Actions")
	}
	setup := newSetup(t, true)
	setup.ports = map[uint16]uint16{443: 443, 18625: 18625}
	store := &recorder{storeAdapter: storeAdapter{truststore.MachineRoot()}}
	setup.adapters.TrustStore = store
	leftover, err := certify(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := (storeAdapter{truststore.MachineRoot()}).Add(leftover.CA); err != nil {
		t.Fatal(err)
	}
	s := setup.session()
	t.Cleanup(func() {
		_ = s.Stop()
		if err := s.RemoveLeftovers(); err != nil {
			t.Errorf("clean up: %v", err)
		}
	})
	if !inStore(t, leftover.CA) {
		t.Fatal("certutil does not find the CA of the crash")
	}
	for run := range 2 {
		mustStart(t, s)
		checkRunWithStore(t, s, store.cas[run])
		mustStop(t, s)
		if inStore(t, leftover.CA) || inStore(t, store.cas[run]) || isOpen(t, setup.address(443)) {
			t.Errorf("run %d left a CA or the port", run)
		}
	}
}

func checkRunWithStore(t *testing.T, s *session.Session, ca []byte) {
	t.Helper()
	if !inStore(t, ca) {
		t.Error("certutil does not find the CA of this run")
	}
	report, err := s.SelfTest(t.Context())
	if err != nil || !report.Passed() || len(report.Warnings) != 0 {
		t.Errorf("report = %+v, %v", report, err)
	}
	output, err := runTool(t, "curl.exe", "--silent", "--show-error", "--fail", "--max-time", "20",
		"--resolve", core.HostStatic+":443:127.0.0.1", seasonURL)
	if err != nil || output != string(expedition(t).Body) {
		t.Errorf("curl.exe: %v\n%s", err, output)
	}
}
