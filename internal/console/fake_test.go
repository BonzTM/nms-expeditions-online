package console_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/console"
	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

const (
	pause    = "Press Enter to return to menu..."
	ready    = "\nPress Enter to stop the proxy...\n"
	reminder = "The hosts file redirects are still active.\n" +
		"The online features of the game stay offline until you run the proxy again or uninstall."
	clearCode = "<clear>"
)

var oneFile = map[string]string{"a.JSON": `{"SeasonId": 7}`}

// planned is an error with a text for the player.
type planned string

func (planned) Error() string     { return "the text for a log" }
func (p planned) Message() string { return string(p) }

type fakeHosts struct {
	installed, leftover bool
	failure             error
	readableFailure     error
	installs            int
	// readTakes is how long the program needs to read the file.
	readTakes time.Duration
	// whenReadable runs in MakeReadable.
	whenReadable func()
	// during runs in the middle of a change.
	during func()
}

func (h *fakeHosts) Redirects() console.Redirects {
	time.Sleep(h.readTakes)
	return console.Redirects{Installed: h.installed, Active: h.installed || h.leftover}
}

func (h *fakeHosts) change(installed bool) error {
	if h.during != nil {
		h.during()
	}
	if h.failure == nil {
		h.installed, h.leftover = installed, false
	}
	return h.failure
}

func (h *fakeHosts) Install() error {
	h.installs++
	return h.change(true)
}

func (h *fakeHosts) Uninstall() error { return h.change(false) }
func (h *fakeHosts) MakeReadable() error {
	if h.whenReadable != nil {
		h.whenReadable()
	}
	return h.readableFailure
}

// fakeProxy is a session that keeps the rules of the real one: Stop ends each state.
type fakeProxy struct {
	mu         sync.Mutex
	calls      []string
	running    bool
	expedition string
	stopped    context.CancelFunc

	startTakes, testTakes, stopTakes time.Duration
	startFailure, testFailure        error
	stopFailure, leftoverFailure     error
	report                           console.Report
}

func (p *fakeProxy) called(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, name)
}

func (p *fakeProxy) isRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

func (p *fakeProxy) Start(ctx context.Context, expedition core.Expedition) error {
	p.called("start")
	ctx, cancel := context.WithCancel(ctx)
	p.mu.Lock()
	p.stopped, p.expedition = cancel, expedition.SeasonID.String()
	p.mu.Unlock()
	select {
	case <-ctx.Done():
		return planned("stopped before it was ready")
	case <-time.After(p.startTakes):
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil { // as the session, which looks at it before each step
		return planned("stopped before it was ready")
	}
	p.running = p.startFailure == nil
	return p.startFailure
}

func (p *fakeProxy) SelfTest(ctx context.Context) (console.Report, error) {
	p.called("test")
	select {
	case <-ctx.Done():
		return console.Report{}, planned("stopped during the test")
	case <-time.After(p.testTakes):
	}
	return p.report, p.testFailure
}

func (p *fakeProxy) Stop() error {
	p.called("stop")
	time.Sleep(p.stopTakes)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped != nil {
		p.stopped()
	}
	p.running = false
	return p.stopFailure
}

func (p *fakeProxy) RemoveLeftovers() error {
	p.called("leftovers")
	return p.leftoverFailure
}

// window is a console that a player can block, as a selection in a Windows console does.
type window struct {
	mu      sync.Mutex
	text    bytes.Buffer
	blocked chan struct{}
	broken  bool
}

func (w *window) Write(text []byte) (int, error) {
	w.mu.Lock()
	blocked := w.blocked
	w.mu.Unlock()
	if blocked != nil {
		<-blocked
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.broken {
		return 0, syscall.EIO
	}
	return w.text.Write(text)
}

func (w *window) block() (release func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	blocked := make(chan struct{})
	w.blocked = blocked
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.blocked = nil
		close(blocked)
	}
}

func (w *window) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.text.String()
}

type setup struct {
	files               map[string]string
	argument            string
	installed, leftover bool
}

// program is a running menu and the person in front of it.
type program struct {
	t         *testing.T
	folder    string
	hosts     *fakeHosts
	proxy     *fakeProxy
	window    *window
	out       *console.Output
	input     *io.PipeWriter
	interrupt chan os.Signal
	terminate chan os.Signal
	ended     chan os.Signal
	seen      int
}

// launch starts the menu in the bubble of the test. At the end of the test the input ends,
// so the bubble also proves that no goroutine is left.
func launch(t *testing.T, s setup) *program {
	t.Helper()
	input, keyboard := io.Pipe()
	p := &program{
		t: t, folder: t.TempDir(), hosts: &fakeHosts{installed: s.installed, leftover: s.leftover},
		proxy: &fakeProxy{}, window: &window{}, input: keyboard,
		interrupt: make(chan os.Signal, 1), terminate: make(chan os.Signal, 1), ended: make(chan os.Signal, 1),
	}
	p.addFiles(s.files)
	p.out = console.NewOutput(p.window)
	menu := console.New(console.Config{
		Input: input, Output: p.out, Clear: clearCode,
		Signals: console.Signals{Interrupt: p.interrupt, Terminate: p.terminate},
		Hosts:   p.hosts, Proxy: p.proxy, Folder: p.folder, Argument: s.argument,
	})
	go func() { p.ended <- menu.Run() }()
	t.Cleanup(func() {
		p.closeInput()
		time.Sleep(10 * time.Second) // each wait at the end is shorter
	})
	synctest.Wait()
	return p
}

func (p *program) addFiles(files map[string]string) {
	p.t.Helper()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(p.folder, name), []byte(content), 0o600); err != nil {
			p.t.Fatal(err)
		}
	}
}

func (p *program) closeInput() { _ = p.input.Close() }

// write returns at once, because the program reads only when it asks.
func (p *program) write(text string) {
	go func() {
		if _, err := io.WriteString(p.input, text); err != nil {
			p.t.Logf("nobody read %d characters: %v", len(text), err)
		}
	}()
	synctest.Wait()
}

func (p *program) enter(line string) { p.write(line + "\n") }

func (p *program) output() string { return p.window.String() }

// expect looks for the texts in this order, after what the last call found.
func (p *program) expect(texts ...string) {
	p.t.Helper()
	synctest.Wait()
	for _, text := range texts {
		rest := p.output()[p.seen:]
		index := strings.Index(rest, text)
		if index < 0 {
			p.t.Fatalf("no %q in %q", text, rest)
		}
		p.seen += index + len(text)
	}
}

func (p *program) hasEnded() bool {
	synctest.Wait()
	return len(p.ended) == 1
}

func (p *program) expectEnd(want os.Signal) {
	p.t.Helper()
	time.Sleep(time.Second) // longer than the wait for a late signal
	if !p.hasEnded() {
		p.t.Fatalf("the program still runs: %q", p.output())
	}
	if got := <-p.ended; got != want {
		p.t.Errorf("ended by %v, want %v", got, want)
	}
}
