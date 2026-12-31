package main

import (
	"context"
	"errors"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/console"
	"github.com/BonzTM/nms-expeditions-online/internal/core"
	"github.com/BonzTM/nms-expeditions-online/internal/hosts"
	"github.com/BonzTM/nms-expeditions-online/internal/identity"
	"github.com/BonzTM/nms-expeditions-online/internal/proxy"
	"github.com/BonzTM/nms-expeditions-online/internal/session"
	"github.com/BonzTM/nms-expeditions-online/internal/truststore"
)

// hostsAdapter gives the hosts file to the menu. It ignores Result.Warning, as 1.1.3 does:
// the change is complete then, and the self-test finds a redirect that does not work.
type hostsAdapter struct{ file *hosts.File }

// Redirects ignores the error, as its interface says.
func (a hostsAdapter) Redirects() console.Redirects {
	status, err := a.file.Status(context.Background())
	if err != nil {
		return console.Redirects{}
	}
	return console.Redirects{Installed: status.State == hosts.StateInstalled, Active: len(status.Redirects) > 0}
}

// Install has no context that can end, because nothing may stop the change halfway.
func (a hostsAdapter) Install() error {
	_, err := a.file.Install(context.Background())
	return err
}

func (a hostsAdapter) Uninstall() error {
	_, err := a.file.Uninstall(context.Background())
	return err
}

func (a hostsAdapter) MakeReadable() error { return a.file.MakeReadable() }

// sessionAdapter gives the session to the menu.
type sessionAdapter struct{ *session.Session }

// Start leaves out what its cleanup could not do. The menu calls Stop after every start,
// and that tries again and has the final result.
func (a sessionAdapter) Start(ctx context.Context, expedition core.Expedition) error {
	err := a.Session.Start(ctx, expedition)
	if failure, ok := errors.AsType[*session.Error](err); ok && failure.Cleanup != nil {
		withoutCleanup := *failure
		withoutCleanup.Cleanup = nil
		return &withoutCleanup
	}
	return err
}

func (a sessionAdapter) SelfTest(ctx context.Context) (console.Report, error) {
	report, err := a.Session.SelfTest(ctx)
	return console.Report{Problems: messagesOf(report.Problems), Warnings: messagesOf(report.Warnings)}, err
}

func messagesOf(findings []session.Finding) []string {
	messages := make([]string, len(findings))
	for i, finding := range findings {
		messages[i] = finding.Message()
	}
	return messages
}

func makeCertificates(now time.Time) (*session.Certificates, error) {
	made, err := identity.Generate(now)
	if err != nil {
		return nil, err
	}
	return &session.Certificates{
		Server: made.Server, CA: made.CA, RevocationList: made.RevocationList, RevocationPath: made.RevocationPath,
	}, nil
}

// proxyAdapter gives the servers to the session.
type proxyAdapter struct {
	console proxy.Console
	port    uint16 // of the real servers
}

func (a proxyAdapter) upstream(u session.Upstream) proxy.Upstream {
	return proxy.Upstream{Addresses: u.Addresses, Roots: u.Roots, Port: a.port}
}

func (a proxyAdapter) StartGame(ctx context.Context, c session.GameServer) (session.Server, error) {
	return proxy.StartGame(ctx, proxy.GameConfig{
		Listener: c.Listener, Certificate: c.Certificate, Expedition: c.Expedition,
		Upstream: a.upstream(c.Upstream), Console: a.console,
	})
}

func (a proxyAdapter) StartRevocation(ctx context.Context, c session.RevocationServer) (session.Server, error) {
	return proxy.StartRevocation(ctx, proxy.RevocationConfig{
		Listener: c.Listener, Path: c.Path, List: c.List, Console: a.console,
	})
}

func (a proxyAdapter) Check(ctx context.Context, u session.Upstream, host string) error {
	upstream := a.upstream(u)
	return upstream.Check(ctx, host)
}

// storeAdapter gives the certificate store to the session.
type storeAdapter struct{ store truststore.Store }

func (a storeAdapter) Add(ca []byte) error { return a.store.Add(ca) }

func (a storeAdapter) Remove(ca []byte) ([]string, error) {
	return commandsOf(a.store.Remove(truststore.ThumbprintOf(ca)))
}

func (a storeAdapter) RemoveLeftovers() ([]string, error) {
	return commandsOf(a.store.RemoveLeftovers())
}

func (storeAdapter) RemovalCommand(ca []byte) string {
	return truststore.ThumbprintOf(ca).RemovalCommand()
}

// commandsOf returns what the player must run by hand.
func commandsOf(result truststore.Result, err error) ([]string, error) {
	commands := make([]string, len(result.Remaining))
	for i, thumbprint := range result.Remaining {
		commands[i] = thumbprint.RemovalCommand()
	}
	return commands, err
}
