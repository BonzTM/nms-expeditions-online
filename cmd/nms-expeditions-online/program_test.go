//go:build !windows

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/core/hostsblock"
)

// These tests are those of tests/test_menu.py that need a process: signals, a terminal, a
// crash, two copies, or the real hosts file code. The others are in internal/console.

const (
	userLines  = "127.0.0.1 localhost\n"
	choice     = "Choice: "
	running    = "Press Enter to stop the proxy..."
	pause      = "Press Enter to return to menu..."
	reminder   = "stay offline until you run the proxy again or uninstall"
	waitLimit  = 20 * time.Second
	expedition = `{"SeasonId":7}`
)

// lab is one computer: a hosts file, a store, a port and a folder for all programs.
type lab struct {
	t *testing.T
	harness
	upstream *httptest.Server
}

func newLab(t *testing.T) *lab {
	t.Helper()
	made := newCertificates(t)
	l := &lab{t: t}
	l.upstream = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := io.WriteString(w, `{"settings":{"seasonData":{"currentSeason":1}}}`); err != nil {
			t.Logf("real server: %v", err)
		}
	}))
	l.upstream.TLS = &tls.Config{Certificates: []tls.Certificate{made.Server}}
	l.upstream.Config.ErrorLog = log.New(io.Discard, "", 0)
	l.upstream.StartTLS()
	t.Cleanup(l.upstream.Close)
	l.harness = harness{
		State: t.TempDir(), Port: freePort(t), UpstreamCA: made.CA,
		UpstreamPort: netip.MustParseAddrPort(l.upstream.Listener.Addr().String()).Port(),
	}
	if err := os.Mkdir(l.path("app"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, l.path("app/a.JSON"), `{"SeasonId": 7}`)
	l.writeHosts(true)
	return l
}

// givenPorts has every port of freePort. The program opens its port later, so without this a
// parallel test could get the same one.
var givenPorts sync.Map

// freePort returns a port below the range that the system gives to clients, so nobody takes
// it before the program does.
func freePort(t *testing.T) uint16 {
	t.Helper()
	for range 100 {
		port := uint16(20000 + rand.IntN(12000))
		if _, given := givenPorts.LoadOrStore(port, true); given {
			continue
		}
		listener, err := net.Listen("tcp4", address(port))
		if err == nil {
			if err = listener.Close(); err != nil {
				t.Fatal(err)
			}
			return port
		}
	}
	t.Fatal("no free port")
	return 0
}

func address(port uint16) string {
	return netip.AddrPortFrom(netip.MustParseAddr(core.RedirectAddress), port).String()
}

func (l *lab) writeHosts(installed bool) {
	l.t.Helper()
	content := []byte(userLines)
	if installed {
		var err error
		if content, err = hostsblock.Add(content, hostsblock.LF); err != nil {
			l.t.Fatal(err)
		}
	}
	writeFile(l.t, l.path("hosts"), string(content))
}

func (l *lab) hosts() string {
	l.t.Helper()
	content, err := os.ReadFile(l.path("hosts"))
	if err != nil {
		l.t.Fatal(err)
	}
	return string(content)
}

func (l *lab) isTrusted() bool {
	_, err := os.Stat(l.path("trusted.der"))
	return err == nil
}

func (l *lab) isListening() bool {
	conn, err := net.DialTimeout("tcp", address(l.Port), time.Second)
	if err == nil {
		_ = conn.Close()
	}
	return err == nil
}

func (l *lab) requireClean() {
	l.t.Helper()
	if l.isTrusted() || l.isListening() {
		l.t.Errorf("trusted = %v, listening = %v", l.isTrusted(), l.isListening())
	}
}

// program is a running process and the person in front of it.
type program struct {
	t       *testing.T
	command *exec.Cmd
	input   io.WriteCloser
	mu      sync.Mutex
	text    bytes.Buffer
	seen    int
	ended   chan struct{}
}

func (p *program) Write(text []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.text.Write(bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n")))
	return len(text), nil
}

// collect reads until the test closes its side, or the program ends.
func (p *program) collect(from io.Reader) {
	if _, err := io.Copy(p, from); err != nil {
		p.t.Logf("the output ended: %v", err)
	}
}

func (p *program) output() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.text.String()
}

// prepare returns a program that is not started.
func (l *lab) prepare(prefix ...string) *program {
	l.t.Helper()
	config, err := json.Marshal(l.harness)
	if err != nil {
		l.t.Fatal(err)
	}
	words := append(prefix, os.Args[0]) //nolint:gocritic // a new slice
	p := &program{t: l.t, command: exec.CommandContext(context.WithoutCancel(l.t.Context()), words[0], words[1:]...), ended: make(chan struct{})}
	p.command.Env = append(os.Environ(), harnessVariable+"="+string(config))
	return p
}

func (p *program) start() {
	p.t.Helper()
	if err := p.command.Start(); err != nil {
		p.t.Fatal(err)
	}
	go func() {
		defer close(p.ended)
		if err := p.command.Wait(); err != nil {
			p.t.Logf("the program ended: %v", err) // the tests read the state
		}
	}()
	p.t.Cleanup(func() {
		if err := p.command.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			p.t.Error(err)
		}
		<-p.ended
	})
}

// launch starts the program behind pipes.
func (l *lab) launch(prefix ...string) *program {
	l.t.Helper()
	p := l.prepare(prefix...)
	var err error
	if p.input, err = p.command.StdinPipe(); err != nil {
		l.t.Fatal(err)
	}
	p.command.Stdout, p.command.Stderr = p, p
	p.start()
	return p
}

func (l *lab) launchProxy(prefix ...string) *program {
	l.t.Helper()
	p := l.launch(prefix...)
	p.startProxy()
	if !l.isTrusted() || !l.isListening() {
		l.t.Fatalf("trusted = %v, listening = %v", l.isTrusted(), l.isListening())
	}
	return p
}

func (p *program) startProxy() {
	p.t.Helper()
	p.expect(choice)
	p.write("2\n")
	p.expect(running)
}

func (p *program) write(text string) {
	p.t.Helper()
	if _, err := io.WriteString(p.input, text); err != nil {
		p.t.Fatal(err)
	}
}

func (p *program) signal(signal syscall.Signal) {
	p.t.Helper()
	if err := p.command.Process.Signal(signal); err != nil {
		p.t.Fatal(err)
	}
}

// expect waits for the text after what the last call found.
func (p *program) expect(text string) {
	p.t.Helper()
	for deadline := time.Now().Add(waitLimit); ; time.Sleep(5 * time.Millisecond) {
		rest := p.output()[p.seen:]
		if index := strings.Index(rest, text); index >= 0 {
			p.seen += index + len(text)
			return
		}
		if time.Now().After(deadline) {
			p.t.Fatalf("no %q in %q", text, rest)
		}
	}
}

func (p *program) expectExit(want int) {
	p.t.Helper()
	select {
	case <-p.ended:
	case <-time.After(waitLimit):
		p.t.Fatalf("the program still runs: %q", p.output())
	}
	if got := p.command.ProcessState.ExitCode(); got != want {
		p.t.Errorf("exit code = %d, want %d: %q", got, want, p.output())
	}
	for _, trace := range []string{"goroutine ", "panic:"} {
		if strings.Contains(p.output(), trace) {
			p.t.Errorf("stack trace: %q", p.output())
		}
	}
}

func TestSessionInOnePipe(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.writeHosts(false)
	p := l.launch()
	p.write("1\ny\n\n2\n\n\n3\nuninstall\n\n4\n")
	for _, text := range []string{"updated successfully", "Proxy is running!", "Proxy stopped.", "restored successfully", "Goodbye!"} {
		p.expect(text)
	}
	p.expectExit(0)
	l.requireClean()
	if strings.Contains(p.output(), "\x1b") {
		t.Error("a pipe gets codes for a screen")
	}
	if got := l.hosts(); got != userLines {
		t.Errorf("hosts file = %q", got)
	}
}

// AC-9 and AC-10: the client trusts only what the program put into the store.
func TestTheGameGetsTheExpedition(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.launchProxy()
	if got := l.ask(http.MethodGet, core.HostStatic, "/season"); got != expedition {
		t.Errorf("/season = %q", got)
	}
	if got := l.ask(http.MethodPost, core.HostAuth, "/Steam"); !strings.Contains(got, `"currentSeason":7`) {
		t.Errorf("/Steam = %q", got)
	}
}

func (l *lab) ask(method, host, path string) string {
	l.t.Helper()
	der, err := os.ReadFile(l.path("trusted.der"))
	if err != nil {
		l.t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		l.t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	client := http.Client{Timeout: waitLimit, Transport: &http.Transport{
		DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, address(l.Port))
		},
	}}
	request, err := http.NewRequestWithContext(l.t.Context(), method, "https://"+host+path, http.NoBody)
	if err != nil {
		l.t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		l.t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		l.t.Fatal(err)
	}
	return string(body)
}

// AC-16: a signal removes the certificate and closes the port, while the proxy runs and
// during its start. SIGQUIT is Ctrl+\, for which Go would write a stack trace.
func TestSignals(t *testing.T) {
	t.Parallel()
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		for _, phase := range []string{"start", "running"} {
			t.Run(signal.String()+" "+phase, func(t *testing.T) {
				t.Parallel()
				l := newLab(t)
				var p *program
				if phase == "running" {
					p = l.launchProxy()
				} else {
					l.DNSDelay = time.Minute
					p = l.launch()
					p.expect(choice)
					p.write("2\n")
					p.expect("DNS-STARTED")
				}
				p.signal(signal)
				p.expect("Proxy stopped.")
				p.expect(reminder)
				l.requireClean()
				if signal == syscall.SIGINT {
					p.expect(pause)
					p.write("\n4\n")
					p.expectExit(0)
					return
				}
				p.expectExit(128 + int(signal))
			})
		}
	}
}

func TestManySignalsDuringTheRemoval(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.RemoveDelay = time.Second
	p := l.launchProxy()
	p.signal(syscall.SIGINT)
	p.expect("Stopping proxy...")
	for range 50 {
		p.signal(syscall.SIGINT)
		time.Sleep(time.Millisecond)
	}
	p.signal(syscall.SIGTERM)
	if !l.isTrusted() {
		t.Fatal("the removal was over before the signals")
	}
	p.expectExit(128 + int(syscall.SIGTERM))
	l.requireClean()
}

func TestClosedInputStopsTheProxy(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	p := l.launchProxy()
	if err := p.input.Close(); err != nil {
		t.Fatal(err)
	}
	p.expectExit(0)
	l.requireClean()
}

// A closed pipe behind the output sends SIGPIPE, which ends most programs at once.
func TestClosedOutputKeepsTheCleanup(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	p := l.prepare()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if p.input, err = p.command.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	p.command.Stdout = writer
	p.start()
	_ = writer.Close()
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		p.collect(reader)
	}()
	p.startProxy()
	_ = reader.Close()
	<-copied
	p.write("\n\n4\n")
	p.expectExit(0)
	l.requireClean()
}

func TestNohupKeepsTheProxy(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	p := l.launchProxy("nohup")
	p.signal(syscall.SIGHUP)
	time.Sleep(300 * time.Millisecond) // nothing may happen
	if !l.isTrusted() || !l.isListening() {
		t.Error("the proxy stopped")
	}
	p.signal(syscall.SIGTERM) // the control
	p.expectExit(128 + int(syscall.SIGTERM))
}

func TestFailedRemoval(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	p := l.launchProxy()
	writeFile(t, l.path("removal-fails"), "")
	p.write("\n")
	p.expect("ERROR: ")
	p.expect("\n  certutil -delstore Root 1234\n")
	if l.isListening() {
		t.Error("the port is open")
	}
	// The next start warns and continues.
	p.write("\n")
	p.startProxy()
	if out := p.output(); strings.Count(out, "certutil -delstore Root 1234") != 2 || !strings.Contains(out, "  WARNING: ") {
		t.Errorf("output = %q", out)
	}
}

// AC-16: the next start, and an uninstall, remove the certificate of a crash.
func TestCertificateOfACrash(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	first := l.launchProxy()
	if err := first.command.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-first.ended
	if !l.isTrusted() {
		t.Fatal("the crash left no certificate")
	}
	l.DNSFails = true // so the start fails after the removal and adds nothing
	second := l.launch()
	second.expect(choice)
	second.write("2\n")
	second.expect("ERROR: Cannot find the real game servers.\nCheck the internet connection")
	second.expect(pause)
	l.requireClean()
	writeFile(t, l.path("trusted.der"), "")
	second.write("\n3\nuninstall\n")
	second.expect("Hosts file restored successfully.")
	second.expect(pause)
	l.requireClean()
	writeFile(t, l.path("trusted.der"), "")
	second.write("\n3\n")
	second.expect("Not currently installed.")
	l.requireClean()
}

func TestSecondCopy(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	first := l.launchProxy()
	second := l.launch()
	second.expect(choice)
	second.write("1\ny\n")
	second.expect("Already installed.")
	second.write("\n2\n")
	second.expect("is already in use.")
	second.expect(pause)
	if !l.isTrusted() || !l.isListening() {
		t.Error("the second copy ended the first one")
	}
	first.write("\n")
	first.expect("Proxy stopped.")
	second.write("\n")
	second.startProxy()
}

func TestSelfTest(t *testing.T) {
	t.Parallel()
	t.Run("good", func(t *testing.T) {
		t.Parallel()
		p := newLab(t).launchProxy()
		if out := p.output(); !strings.Contains(out, "enjoy your expedition") || strings.Contains(out, "WARNING") {
			t.Errorf("output = %q", out)
		}
	})
	t.Run("redirect", func(t *testing.T) {
		t.Parallel()
		l := newLab(t)
		l.WrongRedirects = true
		out := l.launchProxy().output()
		if !strings.Contains(out, "\n  PROBLEM: DNS: "+core.HostAuth+" ") || !strings.Contains(out, "192.0.2.1") ||
			!strings.Contains(out, "The self-test FAILED") || strings.Contains(out, "enjoy") {
			t.Errorf("output = %q", out)
		}
	})
	t.Run("real servers", func(t *testing.T) {
		t.Parallel()
		l := newLab(t)
		l.upstream.Close()
		out := l.launchProxy().output()
		if !strings.Contains(out, "\n  WARNING: The real servers "+strings.Join(core.GameHosts(), ", ")+" do not answer.") || !strings.Contains(out, "try again later") ||
			strings.Count(out, "WARNING") != 1 || strings.Contains(out, "PROBLEM") || strings.Contains(out, "enjoy") {
			t.Errorf("output = %q", out)
		}
	})
}

// AC-3
func TestDamagedBlock(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	damaged := strings.Replace(l.hosts(), core.HostsMarkerEnd+"\n", "", 1)
	writeFile(t, l.path("hosts"), damaged)
	p := l.launch()
	p.expect("DAMAGED, select 1")
	for _, answers := range []string{"1\ny\n", "\n3\nuninstall\n"} {
		p.write(answers)
		p.expect("ERROR: ")
		p.expect("END marker is missing")
		p.expect(pause)
	}
	if out := p.output(); strings.Contains(out, "successfully") || l.hosts() != damaged {
		t.Errorf("hosts file = %q, output = %q", l.hosts(), out)
	}
}

// AC-2
func TestOldModeOfTheHostsFile(t *testing.T) {
	t.Parallel()
	for name, answers := range map[string]string{"install": "1\ny\n", "run": "2\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLab(t) // the mode is 0600
			p := l.launch()
			p.expect(choice)
			p.write(answers)
			p.expect("Press Enter")
			info, err := os.Stat(l.path("hosts"))
			if err != nil || info.Mode().Perm() != 0o644 {
				t.Errorf("mode = %v, %v", info.Mode(), err)
			}
		})
	}
}

func TestArgumentOfAnotherFolder(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	folder := t.TempDir()
	writeFile(t, filepath.Join(folder, "mine.txt"), `{"SeasonId": 33}`)
	p := l.prepare()
	p.command.Dir = folder
	p.command.Args = append(p.command.Args, "mine.txt")
	p.command.Stdin, p.command.Stdout, p.command.Stderr = strings.NewReader("4\n"), p, p
	p.start()
	p.expect("mine.txt (SeasonId=33)")
	p.expectExit(0)
}
