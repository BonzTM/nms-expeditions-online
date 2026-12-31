package proxy_test

import (
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
)

// listPath contains a value of the run, because Windows can keep a list by its address.
const listPath = "/crl/1f"

func startRevocation(t *testing.T, listener net.Listener) *proxy.Server {
	t.Helper()
	server, err := proxy.StartRevocation(t.Context(), proxy.RevocationConfig{
		Listener: listener, Path: listPath, List: []byte("the\x00list"), Console: &lines{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Stop(); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})
	return server
}

func TestRevocationList(t *testing.T) {
	listener := listen(t)
	startRevocation(t, listener)
	address := listener.Addr().String()
	dialRaw(t, address) // AC-16: a silent client does not stop the others
	const none = "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
	const list = "HTTP/1.1 200 OK\r\nContent-Type: application/pkix-crl\r\nContent-Length: 8\r\nConnection: close\r\n\r\nthe\x00list"
	for sent, want := range map[string]string{
		"GET /crl/1f HTTP/1.1\r\nHost: 127.0.0.1:18625\r\n\r\n":         list,
		"GET /crl/1f?x=1 HTTP/1.0\r\n\r\n":                              list,
		"GET http://127.0.0.1:18625/crl/1f HTTP/1.1\r\nHost: x\r\n\r\n": list,
		"GET /crl HTTP/1.1\r\nHost: x\r\n\r\n":                          "HTTP/1.1 404 Not Found" + none,
		"GET / HTTP/1.1\r\nHost: x\r\n\r\n":                             "HTTP/1.1 404 Not Found" + none,
		"GET /crl/1f/ HTTP/1.1\r\nHost: x\r\n\r\n":                      "HTTP/1.1 404 Not Found" + none,
		"POST /crl/1f HTTP/1.1\r\nHost: x\r\nContent-Length: 0\r\n\r\n": "HTTP/1.1 405 Method Not Allowed" + none,
		"HEAD /crl/1f HTTP/1.1\r\nHost: x\r\n\r\n":                      "HTTP/1.1 405 Method Not Allowed" + none,
		"nonsense\r\n\r\n": "HTTP/1.1 400 Bad Request" + none,
	} {
		conn := dialRaw(t, address)
		ignore(io.WriteString(conn, sent)) // the server can close before it has read everything
		got, err := io.ReadAll(conn)
		if err != nil || string(got) != want {
			t.Errorf("%.60q: got %q, %v", sent, got, err)
		}
	}
	// The server closes with unread data, so the refusal itself can get lost.
	large := dialRaw(t, address)
	ignore(io.WriteString(large, "GET "+listPath+" HTTP/1.1\r\nHost: x\r\nX: "+strings.Repeat("x", 1<<20)+"\r\n\r\n"))
	if got, err := io.ReadAll(large); strings.Contains(string(got), "200 OK") {
		t.Errorf("a head of 1 MiB got %q, %v", got, err)
	}
	// A second path: a complete HTTP client.
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+address+listPath, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	response, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if body, err := io.ReadAll(response.Body); err != nil || string(body) != "the\x00list" {
		t.Errorf("body = %q, %v", body, err)
	}
}

func TestSilentClientDoesNotBlockTheStopOfTheRevocationServer(t *testing.T) {
	listener := listen(t)
	server := startRevocation(t, listener)
	silent := dialRaw(t, listener.Addr().String())
	dialRaw(t, listener.Addr().String())
	started := time.Now()
	if err := server.Stop(); err != nil || time.Since(started) > time.Second {
		t.Errorf("Stop = %v after %v", err, time.Since(started))
	}
	if n, err := silent.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Errorf("the silent client got %d bytes, %v", n, err)
	}
	if isListening(t, listener.Addr().String()) {
		t.Error("the port is still open")
	}
}

// The limit is for the complete connection, so a drip cannot hold a place.
func TestRevocationDeadline(t *testing.T) {
	for name, drip := range map[string]bool{"silent": false, "slow": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				listener := newPipes()
				startRevocation(t, listener)
				conn := listener.dial()
				var dripping sync.WaitGroup
				defer dripping.Wait()
				defer conn.Close()
				started := time.Now()
				if drip {
					dripping.Go(func() {
						for {
							if _, err := io.WriteString(conn, "G"); err != nil {
								return
							}
							time.Sleep(time.Second)
						}
					})
				}
				ignore(io.Copy(io.Discard, conn))
				if took := time.Since(started); took != 5*time.Second {
					t.Errorf("closed after %v", took)
				}
			})
		})
	}
}

func TestStartRevocationRefusesAnIncompleteConfig(t *testing.T) {
	for name, breakIt := range map[string]func(*proxy.RevocationConfig){
		"listener": func(c *proxy.RevocationConfig) { c.Listener = nil },
		"path":     func(c *proxy.RevocationConfig) { c.Path = "" },
		"list":     func(c *proxy.RevocationConfig) { c.List = nil },
		"console":  func(c *proxy.RevocationConfig) { c.Console = nil },
	} {
		config := proxy.RevocationConfig{Listener: listen(t), Path: listPath, List: []byte("x"), Console: &lines{}}
		breakIt(&config)
		if server, err := proxy.StartRevocation(t.Context(), config); err == nil {
			t.Errorf("without a %s: %v", name, server.Stop())
		}
	}
}
