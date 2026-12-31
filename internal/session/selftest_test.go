package session_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/session"
)

// selfTest starts the proxy, changes something, runs the test and stops the proxy.
func selfTest(t *testing.T, setup *setup) session.Report {
	t.Helper()
	s := setup.session()
	mustStart(t, s)
	defer mustStop(t, s)
	report, err := s.SelfTest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func requireFindings(t *testing.T, findings []session.Finding, check session.Check, hosts []string, parts ...string) {
	t.Helper()
	got := make([]string, len(findings))
	for i, finding := range findings {
		got[i] = finding.Host
		for _, part := range append(parts, finding.Host) {
			if check != session.CheckSeason && !strings.Contains(finding.Message(), part) {
				t.Errorf("no %q in %q", part, finding.Message())
			}
		}
		if finding.Check != check {
			t.Errorf("check = %d, want %d", finding.Check, check)
		}
	}
	if !slices.Equal(got, hosts) {
		t.Errorf("hosts = %q, want %q", got, hosts)
	}
}

// AC-18
func TestSelfTestPasses(t *testing.T) {
	setup := newSetup(t, false)
	report := selfTest(t, setup)
	if !report.Passed() || len(report.Warnings) != 0 {
		t.Errorf("report = %+v", report)
	}
	if want := "GET " + seasonURL; !strings.Contains(setup.console.all(), want) {
		t.Errorf("the proxy did not get %q:\n%s", want, setup.console.all())
	}
}

func TestSelfTestFindsAMissingRedirect(t *testing.T) {
	setup := newSetup(t, false)
	setup.system.LookupHost = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case core.HostStatic:
			return []netip.Addr{netip.MustParseAddr("192.0.2.7"), netip.MustParseAddr("192.0.2.8")}, nil
		case core.HostDiscovery:
			return nil, errors.New("no such host")
		default:
			return []netip.Addr{netip.MustParseAddr("::ffff:127.0.0.1")}, nil
		}
	}
	report := selfTest(t, setup)
	if report.Passed() {
		t.Error("the self-test passed")
	}
	requireFindings(t, report.Problems, session.CheckRedirect, []string{core.HostStatic, core.HostDiscovery})
	if text := report.Problems[0].Message(); !strings.Contains(text, "192.0.2.7, 192.0.2.8 instead of 127.0.0.1") {
		t.Errorf("message = %s", text)
	}
	if text := report.Problems[1].Message(); !strings.Contains(text, "no such host") {
		t.Errorf("message = %s", text)
	}
}

// The real servers are down. The game still gets the expedition.
func TestSelfTestWarnsAboutTheRealServers(t *testing.T) {
	setup := newSetup(t, false)
	setup.adapters.Proxy = proxyAdapter{setup.console, freePort(t)}
	report := selfTest(t, setup)
	if !report.Passed() {
		t.Errorf("problems = %+v", report.Problems)
	}
	requireFindings(t, report.Warnings, session.CheckUpstream, core.GameHosts(), "does not answer")
}

// A server with a certificate of another authority does answer. The proxy refuses it.
func TestSelfTestWarnsAboutABadCertificate(t *testing.T) {
	setup := newSetup(t, false)
	other, err := certify(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	setup.system.Roots = func() (*x509.CertPool, error) { return poolOf(t, other.CA), nil }
	report := selfTest(t, setup)
	if !report.Passed() {
		t.Errorf("problems = %+v", report.Problems)
	}
	requireFindings(t, report.Warnings, session.CheckUpstream, core.GameHosts(), "has a certificate that is not valid")
	if text := report.Warning(); !strings.Contains(text, " have a certificate that is not valid.") {
		t.Errorf("warning = %s", text)
	}
}

// otherExpedition is a proxy with a defect: its answer differs in one digit or in a suffix.
type otherExpedition struct {
	proxyAdapter
	change func(body []byte) []byte
}

func (o otherExpedition) StartGame(ctx context.Context, c session.GameServer) (session.Server, error) {
	c.Expedition.Body = o.change(slices.Clone(c.Expedition.Body))
	return o.proxyAdapter.StartGame(ctx, c)
}

func TestSelfTestComparesTheExpedition(t *testing.T) {
	for name, change := range map[string]func([]byte) []byte{
		"other digit": func(body []byte) []byte { body[len(body)-3]++; return body },
		"suffix":      func(body []byte) []byte { return append(body, ' ') },
		"short":       func(body []byte) []byte { return body[:len(body)-1] },
	} {
		t.Run(name, func(t *testing.T) {
			setup := newSetup(t, false)
			setup.adapters.Proxy = otherExpedition{proxyOf(t, setup), change}
			report := selfTest(t, setup)
			requireFindings(t, report.Problems, session.CheckSeason, []string{core.HostStatic})
			if text := report.Problems[0].Message(); !strings.Contains(text, "did not return the chosen expedition (status 200)") {
				t.Errorf("message = %s", text)
			}
		})
	}
}

// failingGame sends the right expedition with the wrong status.
type failingGame struct{ proxyAdapter }

type httpServer struct{ *httptest.Server }

func (s httpServer) Stop() error { s.Close(); return nil }

func (failingGame) StartGame(_ context.Context, c session.GameServer) (session.Server, error) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		if _, err := w.Write(c.Expedition.Body); err != nil {
			panic(http.ErrAbortHandler)
		}
	}))
	_ = server.Listener.Close()
	server.Listener, server.TLS = c.Listener, &tls.Config{Certificates: []tls.Certificate{c.Certificate}}
	server.StartTLS()
	return httpServer{server}, nil
}

func TestSelfTestChecksTheStatus(t *testing.T) {
	setup := newSetup(t, false)
	setup.adapters.Proxy = failingGame{proxyOf(t, setup)}
	report := selfTest(t, setup)
	requireFindings(t, report.Problems, session.CheckSeason, []string{core.HostStatic})
	if text := report.Problems[0].Message(); !strings.Contains(text, "(status 502)") {
		t.Errorf("message = %s", text)
	}
}

func proxyOf(t *testing.T, setup *setup) proxyAdapter {
	t.Helper()
	adapter, ok := setup.adapters.Proxy.(proxyAdapter)
	if !ok {
		t.Fatal("no adapter")
	}
	return adapter
}

// otherList serves another revocation list, or none at the address of the certificate.
type otherList struct {
	proxyAdapter
	change func(*session.RevocationServer)
}

func (o otherList) StartRevocation(ctx context.Context, c session.RevocationServer) (session.Server, error) {
	o.change(&c)
	return o.proxyAdapter.StartRevocation(ctx, c)
}

func TestSelfTestComparesTheRevocationList(t *testing.T) {
	for want, change := range map[string]func(*session.RevocationServer){
		"(status 404)": func(c *session.RevocationServer) { c.Path = "/crl" },
		"(status 200)": func(c *session.RevocationServer) { c.List = append(slices.Clone(c.List), 0) },
	} {
		setup := newSetup(t, true)
		setup.adapters.Proxy = otherList{proxyOf(t, setup), change}
		report := selfTest(t, setup)
		if len(report.Problems) != 2 { // the store does not have the CA either
			t.Fatalf("problems = %+v", report.Problems)
		}
		requireFindings(t, report.Problems[1:], session.CheckRevocation, []string{core.RevocationListAddress}, want)
	}
}

// On Windows the self-test must not trust the CA by itself. Here the store of the system
// does not have it, so the game would fail too.
func TestSelfTestUsesTheStoreOnWindows(t *testing.T) {
	report := selfTest(t, newSetup(t, true))
	requireFindings(t, report.Problems, session.CheckSeason, []string{core.HostStatic})
	if text := report.Problems[0].Message(); !strings.HasPrefix(text, "CERTIFICATE: The system does not trust") {
		t.Errorf("message = %s", text)
	}
}

func TestSelfTestNeedsARunningProxy(t *testing.T) {
	setup := newSetup(t, false)
	s := setup.session()
	for range 2 {
		_, err := s.SelfTest(t.Context())
		requireProblem(t, err, session.ProblemNotRunning)
		mustStart(t, s)
		mustStop(t, s)
	}
}

func TestSelfTestDuringTheStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		s := c.session(true)
		release := c.hold(stepCertify)
		var group sync.WaitGroup
		group.Go(func() { mustStart(t, s) })
		synctest.Wait()
		_, err := s.SelfTest(t.Context())
		requireProblem(t, err, session.ProblemNotRunning)
		release()
		group.Wait()
		mustStop(t, s)
	})
}

// A stop or the end of the context ends the self-test at once. A half result would look
// like a defect.
func TestSelfTestIsInterrupted(t *testing.T) {
	for name, stops := range map[string]bool{"Stop": true, "context": false} {
		t.Run(name, func(t *testing.T) {
			setup := newSetup(t, false)
			waiting := make(chan struct{}, 4)
			setup.system.LookupHost = func(ctx context.Context, _ string) ([]netip.Addr, error) {
				waiting <- struct{}{}
				<-ctx.Done()
				return nil, ctx.Err()
			}
			s := setup.session()
			mustStart(t, s)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var group sync.WaitGroup
			group.Go(func() {
				report, err := s.SelfTest(ctx)
				requireProblem(t, err, session.ProblemStopped)
				if len(report.Problems)+len(report.Warnings) != 0 {
					t.Errorf("report = %+v", report)
				}
			})
			<-waiting
			if stops {
				mustStop(t, s)
			} else {
				cancel()
			}
			group.Wait()
			mustStop(t, s)
		})
	}
}

// slowChecks never answers, so only the limits end the self-test.
type slowChecks struct {
	fakeProxy
	took chan time.Duration
}

func (s slowChecks) Check(ctx context.Context, _ session.Upstream, _ string) error {
	started := time.Now()
	<-ctx.Done()
	s.took <- time.Since(started)
	return ctx.Err()
}

func TestSelfTestHasALimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newComputer()
		// The CA of the fake is no certificate, so /season fails before it uses the network.
		system := session.System{Listen: c.listen, Roots: c.roots}
		system.LookupHost = func(ctx context.Context, _ string) ([]netip.Addr, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		checks := make(chan time.Duration, 4)
		s := session.New(session.Adapters{
			Resolver: c, TrustStore: fakeStore{c}, Certificates: c.certify, Console: silent{},
			Proxy: slowChecks{fakeProxy{c}, checks},
		}, system)
		mustStart(t, s)
		started := time.Now()
		report, err := s.SelfTest(t.Context())
		if err != nil || len(report.Warnings) != 4 || report.Passed() {
			t.Errorf("report = %+v, %v", report, err)
		}
		if took := time.Since(started); took != 10*time.Second {
			t.Errorf("the self-test took %v", took)
		}
		for range 4 {
			if took := <-checks; took != 5*time.Second {
				t.Errorf("the check of a real server took %v, want 5s", took)
			}
		}
		mustStop(t, s)
		synctest.Wait()
	})
}
