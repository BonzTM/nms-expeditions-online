package main

import (
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The program has root rights, so the environment of a user must not choose whom it
// trusts. The control shows that each variable works in a program that does not ignore it.
func TestEnvironmentDoesNotChangeTheRoots(t *testing.T) {
	folder := t.TempDir()
	ca := newCertificates(t).CA
	der, bundle := filepath.Join(folder, "ca.der"), filepath.Join(folder, "ca.pem")
	writeFile(t, der, string(ca))
	writeFile(t, bundle, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca})))

	const override = "GODEBUG=x509sslcertoverrideplatform=1,rsa1024min=0" // stronger than the go:debug line
	for name, variables := range map[string][]string{
		"SSL_CERT_FILE": {"SSL_CERT_FILE=" + bundle, override},
		"SSL_CERT_DIR":  {"SSL_CERT_DIR=" + folder, override},
		"all":           {"SSL_CERT_FILE=" + bundle, "SSL_CERT_DIR=" + folder, override},
	} {
		t.Run(name, func(t *testing.T) {
			for mode, want := range map[string]string{
				rootsMode:        "trusted: false, weak keys: false",
				rootsControlMode: "trusted: true, weak keys: true",
			} {
				command := exec.CommandContext(t.Context(), os.Args[0], der)
				command.Env = append(os.Environ(), append(variables, harnessVariable+"="+mode)...)
				out, err := command.CombinedOutput()
				if err != nil || string(out) != want {
					t.Errorf("%s: %q, %v; want %q", mode, out, err, want)
				}
			}
		})
	}
}
