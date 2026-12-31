package session_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/session"
)

const waitLimit = 10 * time.Second

// TestMain fails when a goroutine of the session or the proxy is still there after all tests.
func TestMain(m *testing.M) {
	code := m.Run()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		stacks := make([]byte, 1<<20)
		stacks = stacks[:runtime.Stack(stacks, true)]
		if !bytes.Contains(stacks, []byte("internal/proxy.")) && !bytes.Contains(stacks, []byte("internal/session.")) {
			os.Exit(code)
		}
		if time.Now().After(deadline) {
			fmt.Printf("goroutines are left:\n%s\n", stacks)
			os.Exit(1)
		}
	}
}

func dial(t *testing.T, address string) net.Conn {
	t.Helper()
	conn, err := (&net.Dialer{Timeout: waitLimit}).DialContext(t.Context(), "tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(waitLimit)); err != nil {
		t.Fatal(err)
	}
	return conn
}

func isOpen(t *testing.T, address string) bool {
	t.Helper()
	conn, err := (&net.Dialer{Timeout: waitLimit}).DialContext(t.Context(), "tcp", address)
	if err == nil {
		_ = conn.Close()
	}
	return err == nil
}

// get plays the game, or Windows for the list. It uses no code of the session.
func get(t *testing.T, address, url string, roots *x509.CertPool) (status int, body string) {
	t.Helper()
	client := http.Client{Timeout: waitLimit, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, address)
		},
		TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true,
	}}
	response, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(data)
}

const seasonURL = "https://" + core.HostStatic + "/season"

func TestRealPackages(t *testing.T) {
	setup := newSetup(t, true)
	s := setup.session()
	paths := map[string]bool{}
	for range 2 { // the second start uses the same ports at once
		mustStart(t, s)
		ca := setup.store.only(t)
		body := string(expedition(t).Body)
		if status, got := get(t, setup.address(443), seasonURL, poolOf(t, ca)); status != http.StatusOK || got != body {
			t.Errorf("/season = %d %q", status, got)
		}
		paths[checkRevocationList(t, setup, ca)] = true
		mustStop(t, s)
		if setup.store.count() != 0 || isOpen(t, setup.address(443)) || isOpen(t, setup.address(18625)) {
			t.Error("the stop left a CA or a port")
		}
	}
	if len(paths) != 2 {
		t.Errorf("paths of the revocation list = %v, want another one for each run", paths)
	}
}

// checkRevocationList follows the address in the server certificate, as Windows does.
func checkRevocationList(t *testing.T, setup *setup, ca []byte) string {
	t.Helper()
	secure := tls.Client(dial(t, setup.address(443)), &tls.Config{ServerName: core.HostAuth, RootCAs: poolOf(t, ca)})
	defer secure.Close()
	if err := secure.HandshakeContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	url := secure.ConnectionState().PeerCertificates[0].CRLDistributionPoints[0]
	path, found := strings.CutPrefix(url, "http://"+core.RevocationListAddress)
	if !found {
		t.Fatalf("address of the list = %s", url)
	}
	status, body := get(t, setup.address(18625), url, nil)
	list, err := x509.ParseRevocationList([]byte(body))
	if status != http.StatusOK || err != nil {
		t.Fatalf("list = %d, %v", status, err)
	}
	parsed, err := x509.ParseCertificate(ca)
	if err != nil {
		t.Fatal(err)
	}
	if err := list.CheckSignatureFrom(parsed); err != nil {
		t.Errorf("the list is not from the CA of this run: %v", err)
	}
	if status, _ := get(t, setup.address(18625), "http://"+core.RevocationListAddress+"/crl", nil); status != http.StatusNotFound {
		t.Errorf("/crl = %d", status)
	}
	return path
}

// AC-16: a silent client on any port does not hold the stop, and the next start works.
func TestStopWithOpenConnections(t *testing.T) {
	setup := newSetup(t, true)
	s := setup.session()
	mustStart(t, s)
	silent := []net.Conn{dial(t, setup.address(443)), dial(t, setup.address(18625))}
	secure := tls.Client(dial(t, setup.address(443)), &tls.Config{ServerName: core.HostAuth, RootCAs: poolOf(t, setup.store.only(t))})
	if err := secure.HandshakeContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	mustStop(t, s)
	if took := time.Since(started); took > time.Second {
		t.Errorf("Stop took %v", took)
	}
	mustStart(t, s) // the clients have not closed their side
	mustStop(t, s)
	for _, conn := range append(silent, secure) {
		if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
			t.Error("a connection is still open")
		}
	}
}

// AC-17: a second copy finds the port busy and leaves the CA of the first one alone.
func TestSecondCopy(t *testing.T) {
	setup := newSetup(t, false)
	first, second := setup.session(), setup.session()
	mustStart(t, first)
	ca := setup.store.only(t)
	requireProblem(t, second.Start(t.Context(), expedition(t)), session.ProblemPortBusy)
	if !bytes.Equal(ca, setup.store.only(t)) {
		t.Error("the CA of the first copy changed")
	}
	mustStop(t, first)
	mustStart(t, second)
	mustStop(t, second)
}

func requireListenError(t *testing.T, port uint16) {
	t.Helper()
	listener, err := session.ThisSystem().Listen(t.Context(), port)
	if err == nil {
		_ = listener.Close()
	}
	if !errors.Is(err, session.ErrPortBusy) {
		t.Errorf("Listen = %v, want ErrPortBusy", err)
	}
}

// AC-17: every way in which another program can hold the port is found.
func TestPortOfAnotherProgram(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "0.0.0.0", "[::]"} {
		t.Run(address, func(t *testing.T) {
			network := "tcp4"
			if address == "[::]" {
				network = "tcp" // Go then accepts IPv4 too
			}
			other, err := net.Listen(network, address+":0")
			if err != nil {
				t.Fatal(err)
			}
			port := netip.MustParseAddrPort(other.Addr().String()).Port()
			requireListenError(t, port)
			if err := other.Close(); err != nil {
				t.Fatal(err)
			}
			own, err := session.ThisSystem().Listen(t.Context(), port) // the control
			if err != nil {
				t.Fatal(err)
			}
			if got := own.Addr().String(); got != fmt.Sprintf("127.0.0.1:%d", port) {
				t.Errorf("address = %s", got)
			}
			requireListenError(t, port)
			if err := own.Close(); err != nil {
				t.Error(err)
			}
		})
	}
}
