package session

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
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

const (
	// selfTestLimit is longer than the proxy waits for the real server before it answers
	// /season alone.
	selfTestLimit = 10 * time.Second
	// upstreamLimit is for the connection to one real server.
	upstreamLimit = 5 * time.Second
)

// Check is a part of the self-test.
type Check int

// The checks.
const (
	// CheckRedirect looks up a game host as the game does.
	CheckRedirect Check = iota + 1
	// CheckSeason gets /season through the proxy.
	CheckSeason
	// CheckRevocation gets the revocation list from the own server. Only Windows needs it.
	CheckRevocation
	// CheckUpstream connects to a real server.
	CheckUpstream
)

// Finding is a check that failed.
type Finding struct {
	Check Check
	Host  string
	// Addresses is where CheckRedirect found the host, when Err is nil.
	Addresses []netip.Addr
	// Status is the status of the wrong answer to CheckSeason or CheckRevocation, when Err is
	// nil.
	Status int
	Err    error
}

// Report is the result of the self-test.
type Report struct {
	// Problems stop the game from getting the expedition. They are in the order of the
	// checks and of the hosts.
	Problems []Finding
	// Warnings do not. A real server failed.
	Warnings []Finding
}

// Passed reports whether the game will get the expedition.
func (r Report) Passed() bool { return len(r.Problems) == 0 }

// Warning is one text about all real servers that failed, or empty. They mostly fail for
// one reason, so it has only the first one. A server with a bad certificate does answer, so
// the text about several servers says what is true for all of them.
func (r Report) Warning() string {
	if len(r.Warnings) == 0 {
		return ""
	}
	first := r.Warnings[0]
	if len(r.Warnings) == 1 {
		return first.Message()
	}
	hosts := make([]string, len(r.Warnings))
	untrusted := 0
	for i, warning := range r.Warnings {
		hosts[i] = warning.Host
		if warning.isUntrusted() {
			untrusted++
		}
	}
	problem := "gave no good answer"
	switch untrusted {
	case 0:
		problem = "do not answer"
	case len(r.Warnings):
		problem = "have a certificate that is not valid"
	}
	return fmt.Sprintf("The real servers %s %s.\nThe reason of the first: %v", strings.Join(hosts, ", "), problem, first.Err)
}

func (f Finding) isUntrusted() bool {
	_, ok := errors.AsType[*tls.CertificateVerificationError](f.Err)
	return ok
}

// Message says what is wrong and what the player can do. It can have several lines.
func (f Finding) Message() string {
	switch f.Check {
	case CheckRedirect:
		return f.redirectMessage()
	case CheckSeason:
		return f.seasonMessage()
	case CheckRevocation:
		return f.revocationMessage()
	case CheckUpstream:
		if f.isUntrusted() {
			return fmt.Sprintf("The real server %s has a certificate that is not valid: %v", f.Host, f.Err)
		}
		return fmt.Sprintf("The real server %s does not answer: %v", f.Host, f.Err)
	default:
		return fmt.Sprintf("%s: %v", f.Host, f.Err)
	}
}

func (f Finding) redirectMessage() string {
	if f.Err != nil {
		return fmt.Sprintf("DNS: Cannot look up %s: %v", f.Host, f.Err)
	}
	found := make([]string, len(f.Addresses))
	for i, address := range f.Addresses {
		found[i] = address.String()
	}
	return fmt.Sprintf("DNS: %s leads to %s instead of %s.\n"+
		"The redirect in the hosts file does not work. Restart the computer, and try again.",
		f.Host, strings.Join(found, ", "), core.RedirectAddress)
}

func (f Finding) seasonMessage() string {
	if f.Err == nil {
		return fmt.Sprintf("PROXY: /season did not return the chosen expedition (status %d).", f.Status)
	}
	if untrusted, ok := errors.AsType[*tls.CertificateVerificationError](f.Err); ok {
		return fmt.Sprintf("CERTIFICATE: The system does not trust the certificate of the proxy: %v\n"+
			"The game will refuse the connection for the same reason.", untrusted.Err)
	}
	return fmt.Sprintf("PROXY: /season failed through the local proxy: %v", f.Err)
}

func (f Finding) revocationMessage() string {
	reason := fmt.Sprintf("%v", f.Err)
	if f.Err == nil {
		reason = fmt.Sprintf("the answer is not the list of this run (status %d)", f.Status)
	}
	return fmt.Sprintf("CERTIFICATE: The revocation list at %s failed: %s.\n"+
		"Windows can refuse the certificate of the proxy without it.", f.Host, reason)
}

// SelfTest checks the running proxy in the way the game uses it. It takes at most 10
// seconds. The error is an *Error: the proxy does not run, or it was stopped, or ctx ended.
// The report is empty then.
func (s *Session) SelfTest(ctx context.Context) (Report, error) {
	r := s.running()
	if r == nil {
		return Report{}, &Error{Problem: ProblemNotRunning}
	}
	stopped, stop := context.WithCancel(ctx)
	defer stop()
	defer r.afterCancel(stop)()
	limited, cancel := context.WithTimeout(stopped, selfTestLimit)
	defer cancel()

	report := r.attempt.test(limited)
	if err := stopped.Err(); err != nil {
		return Report{}, &Error{Problem: ProblemStopped, Err: err}
	}
	return report, nil
}

// test does all checks at the same time. It changes nothing in the attempt.
func (a *attempt) test(ctx context.Context) Report {
	var redirects, season, revocation, upstream []Finding
	var group sync.WaitGroup
	group.Go(func() { redirects = forEachHost(func(host string) *Finding { return a.checkRedirect(ctx, host) }) })
	group.Go(func() { season = a.checkSeason(ctx) })
	group.Go(func() { revocation = a.checkRevocationList(ctx) })
	group.Go(func() { upstream = forEachHost(func(host string) *Finding { return a.checkUpstream(ctx, host) }) })
	group.Wait()
	return Report{Problems: slices.Concat(redirects, season, revocation), Warnings: upstream}
}

// forEachHost checks the game hosts at the same time and keeps their order.
func forEachHost(check func(host string) *Finding) []Finding {
	hosts := core.GameHosts()
	results := make([]*Finding, len(hosts))
	var group sync.WaitGroup
	for i, host := range hosts {
		group.Go(func() { results[i] = check(host) })
	}
	group.Wait()
	var findings []Finding
	for _, result := range results {
		if result != nil {
			findings = append(findings, *result)
		}
	}
	return findings
}

func (a *attempt) checkRedirect(ctx context.Context, host string) *Finding {
	addresses, err := a.system.LookupHost(ctx, host)
	if err != nil {
		return &Finding{Check: CheckRedirect, Host: host, Err: err}
	}
	isProxy := func(address netip.Addr) bool { return address.Unmap().String() == core.RedirectAddress }
	if slices.ContainsFunc(addresses, isProxy) {
		return nil
	}
	return &Finding{Check: CheckRedirect, Host: host, Addresses: addresses}
}

func (a *attempt) checkUpstream(ctx context.Context, host string) *Finding {
	ctx, cancel := context.WithTimeout(ctx, upstreamLimit)
	defer cancel()
	if err := a.adapters.Proxy.Check(ctx, a.upstream(), host); err != nil {
		return &Finding{Check: CheckUpstream, Host: host, Err: err}
	}
	return nil
}

func (a *attempt) checkSeason(ctx context.Context) []Finding {
	roots, err := a.clientRoots()
	if err != nil {
		return []Finding{{Check: CheckSeason, Host: core.HostStatic, Err: err}}
	}
	season := localFile{url: "https://" + core.HostStatic + "/season", server: a.game, roots: roots, want: a.expedition.Body}
	return season.compare(ctx, Finding{Check: CheckSeason, Host: core.HostStatic})
}

// checkRevocationList asks as Windows does before it accepts the server certificate.
func (a *attempt) checkRevocationList(ctx context.Context) []Finding {
	if a.revocation == nil {
		return nil
	}
	list := localFile{
		url:    "http://" + core.RevocationListAddress + a.certificates.RevocationPath,
		server: a.revocation, want: a.certificates.RevocationList,
	}
	return list.compare(ctx, Finding{Check: CheckRevocation, Host: core.RevocationListAddress})
}

// localFile is what one of the own servers must return for a URL.
type localFile struct {
	url    string
	server net.Listener
	roots  *x509.CertPool
	want   []byte
}

// compare adds what is wrong to the finding, or returns none.
func (f localFile) compare(ctx context.Context, finding Finding) []Finding {
	status, body, err := f.get(ctx)
	if err == nil && status == http.StatusOK && bytes.Equal(body, f.want) {
		return nil
	}
	finding.Status, finding.Err = status, err
	return []Finding{finding}
}

// get asks the server itself, also when the redirects do not work. It reads at most one
// byte more than it wants.
func (f localFile) get(ctx context.Context) (status int, body []byte, err error) {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, f.server.Addr().String())
		},
		TLSClientConfig:    &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: f.roots},
		DisableKeepAlives:  true,
		DisableCompression: true,
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, http.NoBody)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("User-Agent", "") // sends none
	response, err := transport.RoundTrip(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err = io.ReadAll(io.LimitReader(response.Body, int64(len(f.want))+1))
	return response.StatusCode, body, err
}

// clientRoots returns what the game trusts. nil means the store of the system. On Linux
// the game does not use a store, so the client trusts the CA of this run.
func (a *attempt) clientRoots() (*x509.CertPool, error) {
	if a.system.Windows {
		return nil, nil //nolint:nilnil // crypto/tls then uses the store
	}
	ca, err := x509.ParseCertificate(a.certificates.CA)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return roots, nil
}
