package proxy_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
)

// TestMain fails when a goroutine of the package is still there after all tests.
func TestMain(m *testing.M) {
	code := m.Run()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		stacks := make([]byte, 1<<20)
		stacks = stacks[:runtime.Stack(stacks, true)]
		if !bytes.Contains(stacks, []byte("internal/proxy.")) {
			os.Exit(code)
		}
		if time.Now().After(deadline) {
			fmt.Printf("goroutines are left:\n%s\n", stacks)
			os.Exit(1)
		}
	}
}

func dialRaw(t *testing.T, address string) net.Conn {
	t.Helper()
	conn, err := (&net.Dialer{Timeout: waitLimit}).DialContext(t.Context(), "tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	setLimit(t, conn)
	return conn
}

func isListening(t *testing.T, address string) bool {
	t.Helper()
	conn, err := (&net.Dialer{Timeout: waitLimit}).DialContext(t.Context(), "tcp", address)
	if err == nil {
		_ = conn.Close()
	}
	return err == nil
}

// AC-16: Stop is quick in each state, and it ends the connections on both sides.
func TestStopInEachState(t *testing.T) {
	t.Parallel()
	big := reply(strings.Repeat("a", proxy.MaxBodyBytes))
	silent := listen(t) // accepts in the kernel and never answers a handshake
	silentPort := netip.MustParseAddrPort(silent.Addr().String()).Port()

	for name, tt := range map[string]struct {
		port  uint16
		reach func(t *testing.T, p *runningProxy, u *fakeUpstream) net.Conn
	}{
		"no client": {0, func(*testing.T, *runningProxy, *fakeUpstream) net.Conn { return nil }},
		"before the handshake": {0, func(t *testing.T, p *runningProxy, _ *fakeUpstream) net.Conn {
			t.Helper()
			return dialRaw(t, p.address)
		}},
		"in the handshake": {0, func(t *testing.T, p *runningProxy, _ *fakeUpstream) net.Conn {
			t.Helper()
			conn := dialRaw(t, p.address)
			ignore(conn.Write([]byte{22, 3, 1, 2, 0, 1}))
			return conn
		}},
		"idle": {0, func(t *testing.T, p *runningProxy, _ *fakeUpstream) net.Conn {
			t.Helper()
			c := p.dial(t, core.HostStatic)
			c.ask(request("GET", "/a", core.HostStatic))
			return c.conn
		}},
		"in a head": {0, func(t *testing.T, p *runningProxy, _ *fakeUpstream) net.Conn {
			t.Helper()
			c := p.dial(t, core.HostStatic)
			c.send("GET /a HTTP/1.1\r\n")
			return c.conn
		}},
		"in a body": {0, func(t *testing.T, p *runningProxy, _ *fakeUpstream) net.Conn {
			t.Helper()
			c := p.dial(t, core.HostStatic)
			c.send(request("POST", "/a", core.HostStatic, "Expect: 100-continue", "Content-Length: 3"))
			ignore(io.ReadFull(c.r, make([]byte, 25)))
			c.send("a")
			return c.conn
		}},
		"in the handshake with the real server": {silentPort, func(t *testing.T, p *runningProxy, _ *fakeUpstream) net.Conn {
			t.Helper()
			c := p.dial(t, core.HostStatic)
			c.send(request("GET", "/a", core.HostStatic))
			p.wait(t, "GET https://")
			return c.conn
		}},
		"waiting for the real server": {0, func(t *testing.T, p *runningProxy, u *fakeUpstream) net.Conn {
			t.Helper()
			u.set("/season", answer{first: "HTTP/1.1 200 OK\r\n", stall: true})
			c := p.dial(t, core.HostStatic)
			c.send(request("GET", "/season", core.HostStatic))
			eventually(t, "the request", func() bool { return len(u.received()) == 1 })
			return c.conn
		}},
		"writing to a client that does not read": {0, func(t *testing.T, p *runningProxy, u *fakeUpstream) net.Conn {
			t.Helper()
			u.set("/big", big)
			c := p.dial(t, core.HostStatic)
			c.send(request("GET", "/big", core.HostStatic))
			ignore(io.ReadFull(c.r, make([]byte, 100))) // the answer has started
			return c.conn
		}},
		"after a refusal": {0, func(t *testing.T, p *runningProxy, _ *fakeUpstream) net.Conn {
			t.Helper()
			c := p.dial(t, core.HostStatic)
			c.send("\n")
			c.readToEnd()
			return c.conn
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := newUpstream(t)
			p := startProxy(t, u, func(c *proxy.GameConfig) {
				if tt.port != 0 {
					c.Upstream.Port = tt.port
				}
			})
			conn := tt.reach(t, p, u)
			before := len(p.problems())
			started := time.Now()
			if err := p.Stop(); err != nil {
				t.Errorf("Stop: %v", err)
			}
			// After a refusal the drain alone would take one second.
			if took := time.Since(started); took > 800*time.Millisecond {
				t.Errorf("Stop took %v", took)
			}
			if isListening(t, p.address) {
				t.Error("the port is still open")
			}
			if conn != nil {
				if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
					t.Error("the connection of the client is still open")
				}
			}
			if problems := p.problems(); len(problems) != before {
				t.Errorf("the stop caused the lines %q", problems[before:])
			}
			if err := p.Stop(); err != nil {
				t.Errorf("second Stop: %v", err)
			}
		})
	}
}

// The client sees the end of the connection at once, not after the drain of one second.
func TestLastAnswerEndsTheConnectionAtOnce(t *testing.T) {
	p := startProxy(t, newUpstream(t))
	raw := dialRaw(t, p.address)
	secure := tls.Client(raw, &tls.Config{ServerName: core.HostStatic, RootCAs: p.roots})
	started := time.Now()
	if _, err := io.WriteString(secure, "\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, raw); err != nil || time.Since(started) > 800*time.Millisecond {
		t.Errorf("the connection ended after %v, %v", time.Since(started), err)
	}
}

func TestStopFromManyGoroutinesUnderLoad(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	u.set("/x", reply("ok"))
	var clients sync.WaitGroup
	for range 8 {
		clients.Go(func() {
			dialer := tls.Dialer{Config: &tls.Config{ServerName: core.HostStatic, RootCAs: p.roots}}
			for {
				conn, err := dialer.DialContext(t.Context(), "tcp", p.address)
				if err != nil {
					return // the proxy stopped
				}
				setLimit(t, conn)
				ignore(io.WriteString(conn, request("GET", "/x", core.HostStatic, "Connection: close")))
				ignore(io.Copy(io.Discard, conn))
				_ = conn.Close()
			}
		})
	}
	eventually(t, "traffic", func() bool { return u.connected() > 20 })
	var stops sync.WaitGroup
	for range 4 {
		stops.Go(func() {
			if err := p.Stop(); err != nil {
				t.Errorf("Stop: %v", err)
			}
		})
	}
	stops.Wait()
	clients.Wait()
}

func TestTheContextStopsTheServer(t *testing.T) {
	u := newUpstream(t)
	config, _, _ := gameConfig(t, u)
	ctx, cancel := context.WithCancel(t.Context())
	server, err := proxy.StartGame(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	conn := dialRaw(t, config.Listener.Addr().String())
	cancel()
	if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the connection is still open")
	}
	if err := server.Stop(); err != nil {
		t.Error(err)
	}
}

func TestConnectionLimit(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u)
	u.set("/x", reply("ok"))
	silent := make([]net.Conn, proxy.MaxConnections-1)
	for i := range silent {
		silent[i] = dialRaw(t, p.address)
	}
	last := p.dial(t, core.HostStatic) // the control: number 32 is served
	wantBody(t, last.ask(request("GET", "/x", core.HostStatic)), "ok")
	if n, err := dialRaw(t, p.address).Read(make([]byte, 1)); n != 0 || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("connection 33 got %d bytes, %v", n, err)
	}
	p.wait(t, "More than 32 connections")
	_ = silent[0].Close()
	p.wait(t, "[TLS ERROR]")
	eventually(t, "a free place", func() bool {
		conn, err := (&tls.Dialer{Config: &tls.Config{ServerName: core.HostStatic, RootCAs: p.roots}}).DialContext(t.Context(), "tcp", p.address)
		if err == nil {
			_ = conn.Close()
		}
		return err == nil
	})
}

// panicking is a console with a defect.
type panicking struct{ proxy.Console }

func (p panicking) Log(line string) {
	if strings.HasPrefix(line, "GET ") {
		panic("defect")
	}
	p.Console.Log(line)
}

func TestPanicEndsOnlyItsConnection(t *testing.T) {
	u := newUpstream(t)
	p := startProxy(t, u, func(c *proxy.GameConfig) {
		c.Console = panicking{c.Console}
	})
	u.set("/x", reply("ok"))
	broken := p.dial(t, core.HostStatic)
	broken.send(request("GET", "/x", core.HostStatic))
	ignore(io.Copy(io.Discard, broken.conn))
	wantBody(t, p.ask(t, core.HostStatic, request("POST", "/x", core.HostStatic, "Content-Length: 0")), "ok")
	p.wait(t, "a defect in this program")
}

// pipes is a listener in memory, so that a test can use fake time.
type pipes struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
	fail   chan error
}

func newPipes() *pipes {
	return &pipes{conns: make(chan net.Conn), closed: make(chan struct{}), fail: make(chan error)}
}

func (p *pipes) Accept() (net.Conn, error) {
	select {
	case conn := <-p.conns:
		return conn, nil
	case err := <-p.fail:
		return nil, err
	case <-p.closed:
		return nil, net.ErrClosed
	}
}

func (p *pipes) Close() error { p.once.Do(func() { close(p.closed) }); return nil }

func (p *pipes) Addr() net.Addr { return &net.TCPAddr{} }

func (p *pipes) dial() net.Conn {
	client, server := net.Pipe()
	p.conns <- server
	return client
}

// inBubble runs a test with fake time. The bubble also fails when a goroutine is left.
func inBubble(t *testing.T, change func(*proxy.GameConfig), test func(t *testing.T, server *proxy.Server, listener *pipes, config *tls.Config, console *lines)) {
	t.Helper()
	u := newUpstream(t)
	synctest.Test(t, func(t *testing.T) {
		t.Helper()
		config, roots, console := gameConfig(t, u)
		listener := newPipes()
		config.Listener = listener
		if change != nil {
			change(&config)
		}
		server, err := proxy.StartGame(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		test(t, server, listener, &tls.Config{ServerName: core.HostStatic, RootCAs: roots, MaxVersion: tls.VersionTLS12}, console)
		if err := server.Stop(); err != nil {
			t.Error(err)
		}
	})
}

// The client gets 30 seconds for each step, as in 1.1.x.
func TestClientDeadlines(t *testing.T) {
	for name, tt := range map[string]struct {
		handshake bool
		send      string
		reads     bool
		least     time.Duration
		most      time.Duration
	}{
		"handshake":            {false, "", true, 30 * time.Second, 30 * time.Second},
		"idle":                 {true, "", true, 30 * time.Second, 31 * time.Second},
		"head":                 {true, "GET / HT", true, 30 * time.Second, 31 * time.Second},
		"body":                 {true, request("POST", "/", core.HostStatic, "Content-Length: 9") + "a", true, 30 * time.Second, 31 * time.Second},
		"write":                {true, "\n", false, 30 * time.Second, 37 * time.Second},
		"drain after an error": {true, "\n", true, 0, time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			inBubble(t, nil, func(t *testing.T, _ *proxy.Server, listener *pipes, config *tls.Config, _ *lines) {
				t.Helper()
				conn := listener.dial()
				defer conn.Close()
				secure := tls.Client(conn, config)
				if tt.handshake {
					if err := secure.HandshakeContext(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				started := time.Now()
				if tt.send != "" {
					if _, err := io.WriteString(secure, tt.send); err != nil {
						t.Fatal(err)
					}
				}
				if !tt.reads {
					time.Sleep(tt.most)
					synctest.Wait()
				}
				_, err := io.Copy(io.Discard, conn) // the raw connection, so it ends only with the close
				if took := time.Since(started); err != nil || took < tt.least || took > tt.most {
					t.Errorf("closed after %v (%v), want %v to %v", took, err, tt.least, tt.most)
				}
			})
		})
	}
}

// A slow client that makes progress is not cut off.
func TestSlowClientIsServed(t *testing.T) {
	inBubble(t, nil, func(t *testing.T, _ *proxy.Server, listener *pipes, config *tls.Config, _ *lines) {
		t.Helper()
		conn := listener.dial()
		defer conn.Close()
		secure := tls.Client(conn, config)
		for _, part := range []string{"GET / HTTP/1.1\r\n", "X: 1\r\n", "Y: 1\r\n", "\r\n"} {
			if _, err := io.WriteString(secure, part); err != nil {
				t.Fatalf("%q: %v", part, err)
			}
			time.Sleep(20 * time.Second)
		}
		// There is no Host, so the answer is a refusal. A closed connection would give none.
		if first := make([]byte, 12); !readFull(secure, first) || string(first) != "HTTP/1.1 400" {
			t.Errorf("answer = %q", first)
		}
	})
}

// A client that reads slowly gets a large answer, although it needs more than 30 seconds.
func TestSlowReaderGetsTheCompleteAnswer(t *testing.T) {
	body := `{"SeasonId":7,"x":"` + strings.Repeat("a", 1<<20) + `"}`
	inBubble(t, func(c *proxy.GameConfig) {
		expedition, err := core.ParseExpedition([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		c.Expedition = expedition
		closed := listen(t) // nobody answers there, so the proxy answers alone
		c.Upstream.Port = netip.MustParseAddrPort(closed.Addr().String()).Port()
		_ = closed.Close()
	}, func(t *testing.T, _ *proxy.Server, listener *pipes, config *tls.Config, _ *lines) {
		t.Helper()
		conn := listener.dial()
		defer conn.Close()
		secure := tls.Client(conn, config)
		if _, err := io.WriteString(secure, request("GET", "/season", core.HostStatic, "Connection: close")); err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		var got bytes.Buffer
		for err := error(nil); err == nil; { // 64 KiB in 10 seconds
			time.Sleep(2500 * time.Millisecond)
			_, err = io.CopyN(&got, secure, 16<<10)
		}
		if !strings.HasSuffix(got.String(), "\r\n\r\n"+body) || time.Since(started) < 2*time.Minute {
			t.Errorf("got %d bytes after %v", got.Len(), time.Since(started))
		}
	})
}

func readFull(r io.Reader, data []byte) bool {
	_, err := io.ReadFull(r, data)
	return err == nil
}

// blocked is a console whose window does not accept text, such as one with a selection.
type blocked struct{ release chan struct{} }

func (b blocked) Log(string) { <-b.release }

func TestStopDoesNotWaitForeverForTheConsole(t *testing.T) {
	console := blocked{make(chan struct{})}
	inBubble(t, func(c *proxy.GameConfig) {
		console.release = make(chan struct{}) // it must belong to the bubble
		c.Console = console
	}, func(t *testing.T, server *proxy.Server, listener *pipes, config *tls.Config, _ *lines) {
		t.Helper()
		conn := listener.dial()
		defer conn.Close()
		secure := tls.Client(conn, config)
		if _, err := io.WriteString(secure, "\n"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		started := time.Now()
		if err := server.Stop(); !errors.Is(err, proxy.ErrStopTimeout) || time.Since(started) != 2*time.Second {
			t.Errorf("Stop = %v after %v", err, time.Since(started))
		}
		close(console.release)
	})
}

// stubborn is a listener whose Accept fails while it is still open. Its Close is slow, so
// that nobody can miss a stop that does not wait for it.
type stubborn struct {
	net.Listener
	fails  <-chan struct{}
	err    error
	closed atomic.Bool
}

func (s *stubborn) Accept() (net.Conn, error) { <-s.fails; return nil, s.err }

func (s *stubborn) Close() error {
	time.Sleep(100 * time.Millisecond)
	s.closed.Store(true)
	return nil
}

func TestStopAlwaysClosesTheListener(t *testing.T) {
	u := newUpstream(t)
	for name, tt := range map[string]struct {
		err    error
		before bool // Accept fails before the stop
	}{
		"temporary failure in the stop": {syscall.EMFILE, false},
		"accept ended before the stop":  {net.ErrClosed, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				config, _, _ := gameConfig(t, u)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				listener := &stubborn{fails: ctx.Done(), err: tt.err}
				if tt.before {
					failed := make(chan struct{})
					close(failed)
					listener.fails = failed
				}
				config.Listener = listener
				server, err := proxy.StartGame(ctx, config)
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				cancel()
				if err := server.Stop(); err != nil || !listener.closed.Load() {
					t.Errorf("Stop = %v, closed = %t", err, listener.closed.Load())
				}
			})
		})
	}
}

func TestAcceptFailureDoesNotEndTheServer(t *testing.T) {
	inBubble(t, nil, func(t *testing.T, _ *proxy.Server, listener *pipes, config *tls.Config, console *lines) {
		t.Helper()
		started := time.Now()
		for range 5 {
			listener.fail <- syscall.EMFILE
		}
		conn := listener.dial()
		defer conn.Close()
		if took := time.Since(started); took != 500*time.Millisecond {
			t.Errorf("5 failures took %v, so the loop does not pause", took)
		}
		if err := tls.Client(conn, config).HandshakeContext(t.Context()); err != nil {
			t.Error(err)
		}
		if lines := console.all(); len(lines) != 1 || !strings.HasPrefix(lines[0], "[ERROR] Cannot accept") {
			t.Errorf("lines = %q", lines)
		}
		listener.fail <- syscall.EMFILE // Stop must also end the pause
	})
}
