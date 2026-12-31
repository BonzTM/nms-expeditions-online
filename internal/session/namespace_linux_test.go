//go:build integration

// These tests use the values of the program: port 443, /etc/hosts, the public DNS servers
// and the CA bundle of the system. Each one runs in a private user, mount and network
// namespace, so it needs no root, changes no file of the computer and has no network.
// They need unshare and ip, and they fail without them, because a skipped test looks like a
// passed one:
//
//	go test -tags integration -count=1 -v -run '^TestInNamespace$' ./internal/session
//
// Ubuntu 24.04 needs this setting first:
//
//	sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0

package session_test

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/dns"
	"github.com/BonzTM/nms-expeditions-online/internal/hosts"
	"github.com/BonzTM/nms-expeditions-online/internal/identity"
	"github.com/BonzTM/nms-expeditions-online/internal/session"
	"github.com/BonzTM/nms-expeditions-online/internal/truststore"
)

const (
	// parentVariable has the network namespace of the computer. It is only for this test.
	parentVariable = "NMS_TEST_PARENT_NAMESPACE"
	realServer     = "192.0.2.1"
	proxyAddress   = "127.0.0.1:443"
	hostsPath      = "/etc/hosts"
	userLines      = "127.0.0.1 localhost\n192.0.2.9 my-own-server\n"
)

func TestInNamespace(t *testing.T) {
	tests := map[string]func(*testing.T){
		"complete run":          testCompleteRun,
		"no redirects":          testNoRedirects,
		"no CA bundle":          testNoBundle,
		"silent DNS servers":    testSilentDNS,
		"real servers are down": testServersDown,
	}
	if parent := os.Getenv(parentVariable); parent != "" {
		requireNamespace(t, parent)
		for name, test := range tests {
			t.Run(name, test)
		}
		return
	}
	parent := networkNamespace(t)
	for name := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pattern := "^TestInNamespace$/^" + strings.ReplaceAll(name, " ", "_") + "$"
			command := exec.CommandContext(t.Context(), "unshare", "--user", "--map-root-user", "--net", "--mount",
				"--propagation", "private", "--", os.Args[0], "-test.run="+pattern, "-test.v")
			// The released file has no cgo, so it uses this resolver too.
			command.Env = append(os.Environ(), parentVariable+"="+parent, "GODEBUG=netdns=go")
			output, err := command.CombinedOutput()
			t.Logf("%s", output)
			if err != nil || strings.Count(string(output), "    --- PASS: TestInNamespace/") != 1 {
				t.Errorf("the test did not pass: %v", err)
			}
		})
	}
}

func networkNamespace(t *testing.T) string {
	t.Helper()
	name, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	return name
}

// requireNamespace stops before the first change when the isolation is not there.
func requireNamespace(t *testing.T, parent string) {
	t.Helper()
	interfaces, err := net.Interfaces()
	if err != nil || len(interfaces) != 1 || interfaces[0].Name != "lo" || networkNamespace(t) == parent {
		t.Fatalf("this is not a private namespace: %v, %v", interfaces, err)
	}
}

func command(t *testing.T, name string, arguments ...string) {
	t.Helper()
	if output, err := exec.CommandContext(t.Context(), name, arguments...).CombinedOutput(); err != nil {
		t.Fatalf("%s %q: %v\n%s", name, arguments, err, output)
	}
}

func mount(t *testing.T, source, target, kind string, flags uintptr) {
	t.Helper()
	if err := syscall.Mount(source, target, kind, flags, ""); err != nil {
		t.Fatalf("mount %s: %v", target, err)
	}
	t.Cleanup(func() {
		if err := syscall.Unmount(target, syscall.MNT_DETACH); err != nil {
			t.Errorf("unmount %s: %v", target, err)
		}
	})
}

// replaceFile shows the content at the path inside the namespace.
func replaceFile(t *testing.T, path, content string) {
	t.Helper()
	source := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(source, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(source, 0o644); err != nil {
		t.Fatal(err)
	}
	mount(t, source, path, "", syscall.MS_BIND)
}

// installRedirects shows a hosts file with the block of the program. The package hosts
// writes another file first, because /etc belongs to nobody in this namespace.
func installRedirects(t *testing.T) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(path, []byte(userLines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hosts.New(path).Install(t.Context()); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	replaceFile(t, hostsPath, string(content))
}

// enterComputer prepares the network and the files. It hides /run, because the service of
// systemd-resolved has a socket there that reaches the real network.
func enterComputer(t *testing.T) {
	t.Helper()
	command(t, "ip", "link", "set", "lo", "up")
	primary, fallback := dns.PublicServers()
	for _, address := range []string{primary.Addr().String(), fallback.Addr().String(), realServer} {
		command(t, "ip", "address", "add", address+"/32", "dev", "lo")
	}
	resolvConf, err := filepath.EvalSymlinks("/etc/resolv.conf")
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"/run", "/etc/ssl", "/etc/pki"} {
		if _, err := os.Stat(folder); !errors.Is(err, fs.ErrNotExist) {
			mount(t, "tmpfs", folder, "tmpfs", 0)
		}
	}
	if err := os.MkdirAll(filepath.Dir(resolvConf), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(resolvConf, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	replaceFile(t, resolvConf, "nameserver "+primary.Addr().String()+"\noptions timeout:1 attempts:1\n")
	replaceFile(t, hostsPath, userLines)
}

// startServers plays the real servers with a certificate from the only authority of the
// system. received has the names and paths of the requests.
func startServers(t *testing.T) (received func() []string) {
	t.Helper()
	made, err := identity.Generate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	installBundle(t, made.CA)
	requests := &lines{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Log(r.TLS.ServerName + r.URL.Path)
		http.NotFound(w, r)
	}))
	if err := server.Listener.Close(); err != nil {
		t.Fatal(err)
	}
	if server.Listener, err = net.Listen("tcp4", realServer+":443"); err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{Certificates: []tls.Certificate{made.Server}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return func() []string { return strings.Fields(requests.all()) }
}

func installBundle(t *testing.T, ca []byte) {
	t.Helper()
	if err := os.MkdirAll("/etc/ssl/certs", 0o755); err != nil {
		t.Fatal(err)
	}
	bundle := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca})
	if err := os.WriteFile("/etc/ssl/certs/ca-certificates.crt", bundle, 0o600); err != nil {
		t.Fatal(err)
	}
}

// startDNS answers each question with the address of the real server, or never.
func startDNS(t *testing.T, answers bool) {
	t.Helper()
	primary, fallback := dns.PublicServers()
	for _, address := range []netip.AddrPort{primary, fallback} {
		conn, err := net.ListenPacket("udp4", address.String())
		if err != nil {
			t.Fatal(err)
		}
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			if answers {
				answerQuestions(conn)
			}
		}()
		t.Cleanup(func() {
			_ = conn.Close()
			<-ended
		})
	}
}

// answerQuestions repeats the message with the flags of an answer. A question for another
// type, such as AAAA, gets no address.
func answerQuestions(conn net.PacketConn) {
	message := make([]byte, 512)
	for {
		size, from, err := conn.ReadFrom(message)
		if err != nil {
			return
		}
		end := 12 + slices.Index(message[12:size], 0) + 5 // header, name, type and class
		reply := slices.Clone(message[:end])
		copy(reply[2:], []byte{0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0})
		if reply[end-3] == 1 { // type A
			reply[7] = 1
			reply = append(reply, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
			reply = append(reply, net.ParseIP(realServer).To4()...)
		}
		if _, err := conn.WriteTo(reply, from); err != nil {
			return
		}
	}
}

// programSession is wired as the program is. Nothing is replaced.
func programSession(console *lines) *session.Session {
	return session.New(session.Adapters{
		Resolver: dns.New(dns.PublicServers()), TrustStore: storeAdapter{truststore.MachineRoot()},
		Certificates: certify, Proxy: proxyAdapter{console: console}, Console: console,
	}, session.ThisSystem())
}

func runSelfTest(t *testing.T, s *session.Session) session.Report {
	t.Helper()
	report, err := s.SelfTest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// AC-16 to AC-18: start, play, a second copy, stop, and start again.
func testCompleteRun(t *testing.T) {
	enterComputer(t)
	installRedirects(t)
	startDNS(t, true)
	received := startServers(t)
	console := &lines{}
	s := programSession(console)
	for range 2 {
		mustStart(t, s)
		if report := runSelfTest(t, s); !report.Passed() || len(report.Warnings) != 0 {
			t.Errorf("report = %+v\n%s", report, console.all())
		}
		playThroughTheHostsFile(t)
		second := programSession(&lines{})
		requireProblem(t, second.Start(t.Context(), expedition(t)), session.ProblemPortBusy)
		mustStop(t, s)
		if isOpen(t, proxyAddress) {
			t.Error("port 443 is still open")
		}
	}
	if got := received(); !slices.Contains(got, core.HostStatic+"/season") {
		t.Errorf("the real server got %q", got)
	}
	if !strings.Contains(console.all(), core.HostStatic+" -> "+realServer) {
		t.Errorf("console:\n%s", console.all())
	}
}

// playThroughTheHostsFile plays the game: the name leads to the proxy only because of the
// hosts file. Proton does not know the CA, so this client does not check it.
func playThroughTheHostsFile(t *testing.T) {
	t.Helper()
	client := http.Client{Timeout: waitLimit, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, DisableKeepAlives: true,
	}}
	response, err := client.Get(seasonURL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK || string(body) != string(expedition(t).Body) {
		t.Errorf("/season = %d %q, %v", response.StatusCode, body, err)
	}
	if issuer := response.TLS.PeerCertificates[0].Issuer.CommonName; issuer != core.CACommonName {
		t.Errorf("issuer = %s", issuer)
	}
}

// The system resolver finds the real server, so the self-test must read the hosts file.
func testNoRedirects(t *testing.T) {
	enterComputer(t)
	startDNS(t, true)
	startServers(t)
	s := programSession(&lines{})
	mustStart(t, s)
	defer mustStop(t, s)
	report := runSelfTest(t, s)
	requireFindings(t, report.Problems, session.CheckRedirect, core.GameHosts(), realServer+" instead of 127.0.0.1")
	if len(report.Warnings) != 0 {
		t.Errorf("warnings = %+v", report.Warnings)
	}
}

// AC-31. The control is the complete run, which has a bundle at the same path.
func testNoBundle(t *testing.T) {
	enterComputer(t)
	installRedirects(t)
	startDNS(t, true)
	before, err := os.ReadFile(hostsPath)
	if err != nil {
		t.Fatal(err)
	}
	console := &lines{}
	failure := requireProblem(t, programSession(console).Start(t.Context(), expedition(t)), session.ProblemNoRoots)
	if !strings.Contains(failure.Message(), "ca-certificates") {
		t.Errorf("message = %s", failure.Message())
	}
	if after, err := os.ReadFile(hostsPath); err != nil || string(after) != string(before) {
		t.Errorf("the hosts file changed: %v", err)
	}
	if isOpen(t, proxyAddress) {
		t.Error("port 443 is still open")
	}
	if _, err := x509.SystemCertPool(); err != nil {
		t.Errorf("Go reports this itself, so the check for an empty pool is not tested: %v", err)
	}
}

// AC-8: the start ends within 15 seconds and leaves nothing.
func testSilentDNS(t *testing.T) {
	enterComputer(t)
	startDNS(t, false)
	startServers(t)
	started := time.Now()
	failure := requireProblem(t, programSession(&lines{}).Start(t.Context(), expedition(t)), session.ProblemAddresses)
	if took := time.Since(started); took > 15*time.Second {
		t.Errorf("the start took %v", took)
	}
	if message := failure.Message(); !strings.Contains(message, "8.8.8.8") || !strings.Contains(message, "1.1.1.1") {
		t.Errorf("message = %s", message)
	}
	if isOpen(t, proxyAddress) {
		t.Error("port 443 is still open")
	}
}

func testServersDown(t *testing.T) {
	enterComputer(t)
	installRedirects(t)
	startDNS(t, true)
	made, err := identity.Generate(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	installBundle(t, made.CA)
	s := programSession(&lines{})
	mustStart(t, s)
	defer mustStop(t, s)
	report := runSelfTest(t, s)
	if !report.Passed() {
		t.Errorf("problems = %+v", report.Problems)
	}
	requireFindings(t, report.Warnings, session.CheckUpstream, core.GameHosts())
}
