//go:build integration

// These tests need Python 3.13 or newer and OpenSSL. They fail without them, because a
// skipped test looks like a passed one:
//
//	go test -tags integration ./internal/identity
//
// PYTHON and OPENSSL name other programs than python3 and openssl.

package identity

import (
	"cmp"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

// The verification errors of OpenSSL, from openssl/x509_vfy.h.
const (
	codeNoRevocationList = "3"
	codeNotPermitted     = "47"
	codeExcluded         = "48"
	codeWrongHost        = "62"
)

// strictClient does a TLS handshake with the defaults of Python 3.13. It prints OK, or
// the number of the verification error.
const strictClient = `
import socket, ssl, sys
port, ca, host = int(sys.argv[1]), open(sys.argv[2]).read(), sys.argv[3]
context = ssl.create_default_context(cadata=ca)
if not context.verify_flags & ssl.VERIFY_X509_STRICT:
    sys.exit("this Python is not strict by default: " + sys.version)
try:
    with socket.create_connection(("127.0.0.1", port), 10) as raw:
        with context.wrap_socket(raw, server_hostname=host) as connection:
            print("OK", connection.version())
except ssl.SSLCertVerificationError as error:
    print(error.verify_code, error.verify_message)
`

func writePEM(t *testing.T, kind string, der []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// serveTLS completes the handshake of each client.
func serveTLS(t *testing.T, certificate tls.Certificate) (port string) {
	t.Helper()
	config := &tls.Config{Certificates: []tls.Certificate{certificate}}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var done sync.WaitGroup
	done.Go(func() {
		for {
			raw, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			conn := tls.Server(raw, config)
			// The client decides. Its refusal is an error here, and that is correct.
			if handshakeErr := conn.HandshakeContext(t.Context()); handshakeErr != nil {
				t.Logf("server: %v", handshakeErr)
			}
			conn.Close()
		}
	})
	t.Cleanup(func() {
		listener.Close()
		done.Wait()
	})
	_, port, err = net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

// pythonVerdict returns OK or the number of the error.
func pythonVerdict(t *testing.T, port, caFile, host string) string {
	t.Helper()
	python := cmp.Or(os.Getenv("PYTHON"), "python3")
	out, err := exec.CommandContext(t.Context(), python, "-I", "-c", strictClient, port, caFile, host).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", python, err, out)
	}
	t.Logf("python, %s: %s", host, out)
	verdict, _, _ := strings.Cut(string(out), " ")
	return verdict
}

// opensslVerdict returns OK or the number of the first error.
func opensslVerdict(t *testing.T, host string, arguments ...string) string {
	t.Helper()
	openssl := cmp.Or(os.Getenv("OPENSSL"), "openssl")
	option := "-verify_hostname"
	if net.ParseIP(host) != nil {
		option = "-verify_ip"
	}
	arguments = append([]string{"verify", "-x509_strict", "-purpose", "sslserver", option, host}, arguments...)
	out, err := exec.CommandContext(t.Context(), openssl, arguments...).CombinedOutput()
	t.Logf("openssl, %s: %s", host, out)
	if err == nil {
		return "OK"
	}
	if _, ok := errors.AsType[*exec.ExitError](err); !ok {
		t.Fatalf("%s: %v", openssl, err)
	}
	_, after, found := strings.Cut(string(out), "error ")
	if !found {
		t.Fatalf("openssl failed without a verdict: %s", out)
	}
	code, _, _ := strings.Cut(after, " ")
	return code
}

// AC-15: a strict validator accepts the chain for the four hosts.
func TestStrictValidatorsAcceptTheGameHosts(t *testing.T) {
	made, err := Generate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ca := writePEM(t, "CERTIFICATE", made.CA)
	server := writePEM(t, "CERTIFICATE", made.Server.Certificate[0])
	crl := writePEM(t, "X509 CRL", made.RevocationList)
	port := serveTLS(t, made.Server)

	want := map[string]string{"example.com": codeWrongHost}
	for _, host := range core.GameHosts() {
		want[host] = "OK"
	}
	for host, verdict := range want {
		if got := pythonVerdict(t, port, ca, host); got != verdict {
			t.Errorf("python, %s: %s, want %s", host, got, verdict)
		}
		if got := opensslVerdict(t, host, "-crl_check", "-CRLfile", crl, "-CAfile", ca, server); got != verdict {
			t.Errorf("openssl, %s: %s, want %s", host, got, verdict)
		}
	}
	// Control: the check above reads the revocation list.
	if got := opensslVerdict(t, core.HostAuth, "-crl_check", "-CAfile", ca, server); got != codeNoRevocationList {
		t.Errorf("openssl without a revocation list: %s, want %s", got, codeNoRevocationList)
	}
}

// AC-15: a certificate from the same CA for another name or for an address is rejected
// because of the name constraints.
func TestStrictValidatorsRejectForeignCertificates(t *testing.T) {
	made, key, names := signForeign(t, time.Now())
	ca := writePEM(t, "CERTIFICATE", made.ca)
	for i, name := range names {
		want := codeNotPermitted
		switch {
		case i == 0:
			want = "OK" // control: the same CA and key with a game host
		case net.ParseIP(name) != nil:
			want = codeExcluded
		}
		der := made.servers[i]
		port := serveTLS(t, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key})
		if got := pythonVerdict(t, port, ca, name); got != want {
			t.Errorf("python, %s: %s, want %s", name, got, want)
		}
		if got := opensslVerdict(t, name, "-CAfile", ca, writePEM(t, "CERTIFICATE", der)); got != want {
			t.Errorf("openssl, %s: %s, want %s", name, got, want)
		}
	}
}
