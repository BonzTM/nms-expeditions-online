//go:build machineroot

package truststore

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// WARNING: this file changes the real root store of the computer. Only CI sets the
// build tag machineroot, on a Windows runner that is deleted afterwards. Without
// GITHUB_ACTIONS=true the tests fail before they open the store. The command needs
// administrator rights:
//
//	go test -tags machineroot -count=1 -v -run "^TestMachineRoot" ./internal/truststore/

// certutil runs the tool of Windows. It is the second path to the store, and 1.1.x uses it.
func certutil(t *testing.T, arguments ...string) (string, error) {
	t.Helper()
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.CommandContext(t.Context(), filepath.Join(system, "certutil.exe"), arguments...).CombinedOutput()
	return string(output), err
}

func certutilFinds(t *testing.T, der []byte) bool {
	t.Helper()
	_, err := certutil(t, "-store", "Root", ThumbprintOf(der).String())
	return err == nil
}

// certutilAdd does what install_ca_cert of 1.1.2 does.
func certutilAdd(t *testing.T, der []byte) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "ca.cer")
	if err := os.WriteFile(file, der, 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := certutil(t, "-addstore", "-f", "Root", file); err != nil {
		t.Fatalf("certutil -addstore: %v\n%s", err, output)
	}
}

// machineRootForTest refuses a computer that has a CA of the program: it is in use.
// At the end, no certificate from before is lost and no CA of the program is left.
func machineRootForTest(t *testing.T) Store {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Fatal("this test changes the real root store; it runs only on a disposable runner of GitHub Actions")
	}
	store := MachineRoot()
	before := contentOf(t, store)
	if len(before) == 0 {
		t.Fatal("the root store is empty, so the test could not see a lost certificate")
	}
	if own := matchesIn(t, store, isOwnCA); len(own) != 0 {
		t.Fatalf("the store already has a CA of the program: %v", own)
	}
	t.Cleanup(func() {
		if _, err := store.RemoveLeftovers(); err != nil {
			t.Errorf("clean up: %v", err)
		}
		checkNothingLost(t, "end", before, contentOf(t, store))
		checkSet(t, "our CAs at the end", matchesIn(t, store, isOwnCA))
	})
	return store
}

func TestMachineRootLifecycle(t *testing.T) {
	checkLifecycle(t, machineRootForTest(t))
}

func TestMachineRootAgreesWithCertutil(t *testing.T) {
	store := machineRootForTest(t)
	current, old := newOwnCA(t), python112DER(t)
	if err := store.Add(current); err != nil {
		t.Fatal(err)
	}
	certutilAdd(t, old)
	if !certutilFinds(t, current) || !certutilFinds(t, old) {
		t.Fatal("certutil does not find both CAs after they were added")
	}
	if _, err := store.Remove(ThumbprintOf(current)); err != nil {
		t.Fatal(err)
	}
	if certutilFinds(t, current) || !certutilFinds(t, old) {
		t.Error("Remove did not delete exactly the CA with this thumbprint")
	}
	result, err := store.RemoveLeftovers()
	if err != nil {
		t.Fatal(err)
	}
	checkSet(t, "removed leftovers", result.Removed, old)
	if certutilFinds(t, old) {
		t.Error("certutil still finds the CA of 1.1.2")
	}
}

// The player types this command when the program cannot remove the CA.
func TestMachineRootManualCommandWorks(t *testing.T) {
	store := machineRootForTest(t)
	target, other := newOwnCA(t), newOwnCA(t)
	for _, der := range [][]byte{target, other} {
		if err := store.Add(der); err != nil {
			t.Fatal(err)
		}
	}
	arguments := strings.Fields(ThumbprintOf(target).RemovalCommand())
	if output, err := certutil(t, arguments[1:]...); err != nil {
		t.Fatalf("%v: %v\n%s", arguments, err, output)
	}
	if certutilFinds(t, target) || !certutilFinds(t, other) {
		t.Error("the command did not delete exactly the CA with this thumbprint")
	}
}
