//go:build integration || machineroot

package session_test

import "github.com/BonzTM/nms-expeditions-online/internal/truststore"

// storeAdapter connects the real store. Only a namespace and a disposable runner use it.
type storeAdapter struct{ store truststore.Store }

func (a storeAdapter) Add(ca []byte) error { return a.store.Add(ca) }

func (a storeAdapter) Remove(ca []byte) ([]string, error) {
	return commandsOf(a.store.Remove(truststore.ThumbprintOf(ca)))
}

func (storeAdapter) RemovalCommand(ca []byte) string {
	return truststore.ThumbprintOf(ca).RemovalCommand()
}

func (a storeAdapter) RemoveLeftovers() ([]string, error) {
	return commandsOf(a.store.RemoveLeftovers())
}

func commandsOf(result truststore.Result, err error) ([]string, error) {
	commands := make([]string, 0, len(result.Remaining))
	for _, thumbprint := range result.Remaining {
		commands = append(commands, thumbprint.RemovalCommand())
	}
	return commands, err
}
