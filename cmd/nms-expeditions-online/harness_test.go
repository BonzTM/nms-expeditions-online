package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/hosts"
	"github.com/BonzTM/nms-expeditions-online/internal/identity"
	"github.com/BonzTM/nms-expeditions-online/internal/session"
)

// harnessVariable turns this test program into the program under test. The menu, the
// signals, the session, the proxy and the hosts file code are the real ones. The hosts
// file, the ports, the DNS answer and the certificate store belong to the test. Only the
// test program knows this variable.
const harnessVariable = "NMS_TEST_HARNESS"

func TestMain(m *testing.M) {
	mode, isHarness := os.LookupEnv(harnessVariable)
	switch {
	case !isHarness:
		os.Exit(m.Run())
	case mode == rootsMode:
		os.Exit(execute(os.Args[1:], showRoots))
	case mode == rootsControlMode:
		os.Exit(exitCode(showRoots(os.Args[1]), os.Stderr))
	default:
		os.Exit(execute(os.Args[1:], func(argument string) error { return runHarness(mode, argument) }))
	}
}

// harness is what one test wants. It goes to the other process as JSON.
type harness struct {
	State          string // folder with "hosts", "trusted.der" and "app"
	Port           uint16
	UpstreamPort   uint16
	UpstreamCA     []byte
	DNSFails       bool
	DNSDelay       time.Duration
	RemoveDelay    time.Duration
	WrongRedirects bool
}

func (h harness) path(name string) string { return filepath.Join(h.State, name) }

func runHarness(config, argument string) error {
	var h harness
	if err := json.Unmarshal([]byte(config), &h); err != nil {
		return err
	}
	ca, err := x509.ParseCertificate(h.UpstreamCA)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	real := session.ThisSystem()
	return computer{
		hosts: hosts.New(h.path("hosts")), resolver: h, store: fileStore{h}, upstreamPort: h.UpstreamPort, folder: h.path("app"),
		system: session.System{
			Listen:     func(ctx context.Context, _ uint16) (net.Listener, error) { return real.Listen(ctx, h.Port) },
			Roots:      func() (*x509.CertPool, error) { return roots, nil },
			LookupHost: h.lookupHost,
		},
	}.runMenu(argument)
}

func (h harness) lookupHost(context.Context, string) ([]netip.Addr, error) {
	if h.WrongRedirects {
		return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
	}
	return []netip.Addr{netip.MustParseAddr(core.RedirectAddress)}, nil
}

// Lookup is the DNS.
func (h harness) Lookup(ctx context.Context, names []string) (map[string]netip.Addr, error) {
	fmt.Println("DNS-STARTED")
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(h.DNSDelay):
	}
	if h.DNSFails {
		return nil, errors.New("no address")
	}
	addresses := map[string]netip.Addr{}
	for _, name := range names {
		addresses[name] = netip.MustParseAddr(core.RedirectAddress)
	}
	return addresses, nil
}

// fileStore stands for the Windows store. The file shows the test what is trusted. The file
// "removal-fails" makes each removal fail.
type fileStore struct{ harness }

func (s fileStore) Add(ca []byte) error { return os.WriteFile(s.path("trusted.der"), ca, 0o600) }

func (s fileStore) Remove([]byte) ([]string, error) { return s.RemoveLeftovers() }

func (s fileStore) RemoveLeftovers() ([]string, error) {
	if _, err := os.Stat(s.path("trusted.der")); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if _, err := os.Stat(s.path("removal-fails")); err == nil {
		return []string{"certutil -delstore Root 1234"}, errors.New("access denied")
	}
	time.Sleep(s.RemoveDelay)
	return nil, os.Remove(s.path("trusted.der"))
}

func (fileStore) RemovalCommand([]byte) string { return "certutil -delstore Root 1234" }

const (
	rootsMode        = "roots"         // the program starts as always
	rootsControlMode = "roots control" // without ignoreEnvironment
)

// showRoots prints whether the system trusts the CA in this file, and whether GODEBUG has
// an effect.
func showRoots(path string) error {
	der, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		return err
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		return err
	}
	_, err = ca.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	fmt.Print("trusted: ", err == nil)
	_, err = rsa.GenerateKey(rand.Reader, 512) // the standard library allows it only with rsa1024min=0
	fmt.Print(", weak keys: ", err == nil)
	return nil
}

func newCertificates(t *testing.T) *identity.Identity {
	t.Helper()
	made, err := identity.Generate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return made
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
