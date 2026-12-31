package main

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/BonzTM/nms-expeditions-online/internal/console"
	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/session"
)

// brokenStore accepts no CA and removes none.
type brokenStore struct{ fileStore }

func (brokenStore) Add([]byte) error { return errors.New("not accepted") }

func (brokenStore) Remove([]byte) ([]string, error) {
	return []string{"certutil 1234"}, errors.New("not removed")
}

func (brokenStore) RemoveLeftovers() ([]string, error) { return nil, nil }

// The menu calls Stop after every start. The player must get the command only once, and
// not at all when the second attempt works.
func TestFailedStartDoesNotRepeatTheCleanup(t *testing.T) {
	system := session.ThisSystem()
	system.Listen = func(context.Context, uint16) (net.Listener, error) { return net.Listen("tcp4", "127.0.0.1:0") }
	system.Roots = func() (*x509.CertPool, error) { return x509.NewCertPool(), nil }
	out := console.NewOutput(t.Output())
	proxy := sessionAdapter{session.New(session.Adapters{
		Resolver: harness{}, TrustStore: brokenStore{}, Certificates: makeCertificates, Proxy: proxyAdapter{console: out}, Console: out,
	}, system)}
	expedition, err := core.ParseExpedition([]byte(`{"SeasonId": 7}`))
	if err != nil {
		t.Fatal(err)
	}
	started, ok := errors.AsType[*session.Error](proxy.Start(t.Context(), expedition))
	if !ok || started.Problem != session.ProblemTrust || strings.Contains(started.Message(), "certutil") {
		t.Errorf("Start = %v", started)
	}
	stopped, ok := errors.AsType[*session.Error](proxy.Stop())
	if !ok || !strings.Contains(stopped.Message(), "certutil 1234") {
		t.Errorf("Stop = %v", stopped)
	}
}
