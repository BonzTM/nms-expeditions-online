package session_test

import (
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/session"
)

const rootsVariable = "NMS_TEST_WANT_ROOTS"

// AC-31. Go reads the bundle once for each process, so each case is a process of its own.
// SSL_CERT_FILE and SSL_CERT_DIR belong to the standard library.
func TestSystemRoots(t *testing.T) {
	if want := os.Getenv(rootsVariable); want != "" {
		roots, err := session.ThisSystem().Roots()
		if found := err == nil && roots != nil; found != (want == "some") || !found && !errors.Is(err, session.ErrNoRoots) {
			t.Errorf("Roots = %v, %v, want %s", roots, err, want)
		}
		return
	}
	made, err := certify(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	bundle := filepath.Join(folder, "bundle")
	if err := os.WriteFile(bundle, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: made.CA}), 0o600); err != nil {
		t.Fatal(err)
	}
	for want, file := range map[string]string{"some": bundle, "none": filepath.Join(folder, "absent")} {
		command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSystemRoots$")
		command.Env = append(os.Environ(), rootsVariable+"="+want, "SSL_CERT_FILE="+file, "SSL_CERT_DIR="+folder+"/absent")
		if output, err := command.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", want, err, output)
		}
	}
}
