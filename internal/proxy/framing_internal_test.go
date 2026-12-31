package proxy

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// net/http agrees about every message that passes the other checks, so no input reaches a
// disagreement. These tests give a false view to the comparison itself.

var chunkedCoding = []string{"chunked"}

func TestFramingMatches(t *testing.T) {
	tests := []struct {
		name         string
		kept         framing
		codings      []string
		length, want int64
		matches      bool
	}{
		{"length", framing{length: 3}, nil, 3, 3, true},
		{"chunked", framing{chunked: true, length: -1}, chunkedCoding, -1, -1, true},
		{"other length", framing{length: 3}, nil, 4, 3, false},
		{"only net/http sees chunked", framing{length: 3}, chunkedCoding, 3, 3, false},
		{"only the kept lines have chunked", framing{chunked: true, length: -1}, nil, -1, -1, false},
	}
	for _, tt := range tests {
		if got := tt.kept.matches(tt.codings, tt.length, tt.want); got != tt.matches {
			t.Errorf("%s: matches = %t", tt.name, got)
		}
	}
}

func TestRequestAgrees(t *testing.T) {
	const raw = "POST /a HTTP/1.1\r\nHost: h\r\nContent-Length: 3\r\n\r\n"
	h, err := ReadRequestHead(NewReader(strings.NewReader(raw)), "h")
	if err != nil {
		t.Fatal(err)
	}
	if !h.agrees(h.parsed) {
		t.Fatal("the true view was refused")
	}
	for name, change := range map[string]func(*http.Request){
		"method": func(r *http.Request) { r.Method = http.MethodPut },
		"target": func(r *http.Request) { r.RequestURI = "/b" },
		"host":   func(r *http.Request) { r.Host = "other" },
		"length": func(r *http.Request) { r.ContentLength = 0 },
		"coding": func(r *http.Request) { r.TransferEncoding = chunkedCoding },
	} {
		wrong := *h.parsed
		change(&wrong)
		if h.agrees(&wrong) {
			t.Errorf("a false %s was accepted", name)
		}
	}
	// Without a length, net/http must say 0 and not "unknown".
	h.framing.length = -1
	if h.agrees(&http.Request{Method: http.MethodPost, RequestURI: "/a", Host: "h", ContentLength: -1}) {
		t.Error("a request with an unknown length was accepted")
	}
}

func TestResponseAgrees(t *testing.T) {
	answer := func(status int, length int64, codings []string) *http.Response {
		return &http.Response{StatusCode: status, ContentLength: length, TransferEncoding: codings}
	}
	three, isChunked, none := framing{length: 3}, framing{chunked: true, length: -1}, framing{length: -1}
	tests := []struct {
		name, method string
		status       int
		kept         framing
		parsed       *http.Response
		agrees       bool
	}{
		{"length", http.MethodGet, 200, three, answer(200, 3, nil), true},
		{"chunked", http.MethodGet, 200, isChunked, answer(200, -1, chunkedCoding), true},
		{"length and chunked", http.MethodGet, 200, framing{chunked: true, length: 3}, answer(200, -1, chunkedCoding), true},
		{"no length", http.MethodGet, 200, none, answer(200, -1, nil), true},
		{"HEAD", http.MethodHead, 200, three, answer(200, 3, nil), true},
		{"304", http.MethodGet, 304, three, answer(304, 0, nil), true},
		{"other status", http.MethodGet, 200, three, answer(204, 3, nil), false},
		{"other length", http.MethodGet, 200, three, answer(200, 2, nil), false},
		{"length taken from chunked", http.MethodGet, 200, framing{chunked: true, length: 3}, answer(200, 3, chunkedCoding), false},
		{"chunked not seen", http.MethodGet, 200, isChunked, answer(200, -1, nil), false},
		{"no length read as empty", http.MethodGet, 200, none, answer(200, 0, nil), false},
		{"HEAD without its length", http.MethodHead, 200, three, answer(200, 0, nil), false},
		{"304 with a body", http.MethodGet, 304, three, answer(304, 3, nil), false},
	}
	for _, tt := range tests {
		if got := (&Response{StatusCode: tt.status}).agrees(tt.parsed, tt.method, tt.kept); got != tt.agrees {
			t.Errorf("%s: agrees = %t", tt.name, got)
		}
	}
}

// The head that net/http consumed must have the size of the kept head.
func TestConsumedSizeMustMatch(t *testing.T) {
	const request, answer = "GET / HTTP/1.1\r\nHost: h\r\n\r\n", "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
	for change, want := range map[int]error{0: nil, 1: ErrFraming, -1: ErrFraming} {
		r := NewReader(strings.NewReader(request + "next"))
		kept, _, err := nextHead(r)
		if err != nil {
			t.Fatal(err)
		}
		h := &RequestHead{head: kept, framing: framing{length: -1}, request: Request{Method: http.MethodGet, Target: "/"}}
		if err := h.parse(r, len(request)+change); !errors.Is(err, want) {
			t.Errorf("request, size %+d: %v", change, err)
		}
		r = NewReader(strings.NewReader(answer + "next"))
		if _, _, err := nextHead(r); err != nil {
			t.Fatal(err)
		}
		response := &Response{StatusCode: http.StatusOK}
		if err := response.read(r, len(answer)+change, http.MethodGet, framing{}); !errors.Is(err, want) {
			t.Errorf("answer, size %+d: %v", change, err)
		}
	}
}

func TestFalseViewIsRefused(t *testing.T) {
	const request, answer = "GET / HTTP/1.1\r\nHost: h\r\n\r\n", "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
	r := NewReader(strings.NewReader(request))
	kept, size, err := nextHead(r)
	if err != nil {
		t.Fatal(err)
	}
	h := &RequestHead{head: kept, framing: framing{length: 5}, request: Request{Method: http.MethodGet, Target: "/"}}
	if err = h.parse(r, size); !errors.Is(err, ErrFraming) {
		t.Errorf("request: %v", err)
	}
	r = NewReader(strings.NewReader(answer))
	if _, size, err = nextHead(r); err != nil {
		t.Fatal(err)
	}
	if err := (&Response{StatusCode: http.StatusOK}).read(r, size, http.MethodGet, framing{length: 5}); !errors.Is(err, ErrFraming) {
		t.Errorf("answer: %v", err)
	}
}
