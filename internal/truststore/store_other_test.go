//go:build !windows

package truststore

import (
	"errors"
	"testing"
)

func TestOtherSystemsSaySkipped(t *testing.T) {
	store := MachineRoot()
	own := newOwnCA(t)
	calls := map[string]func() (Result, error){
		"remove":    func() (Result, error) { return store.Remove(ThumbprintOf(own)) },
		"leftovers": store.RemoveLeftovers,
	}
	for name, call := range calls {
		result, err := call()
		if err != nil || !result.Skipped || len(result.Removed)+len(result.Remaining) != 0 {
			t.Errorf("%s = %+v, %v; want only Skipped", name, result, err)
		}
	}
	if err := store.Add(own); err != nil {
		t.Errorf("add: %v", err)
	}
	if err := store.Add(lookalikes(t)["other issuer"]); !errors.Is(err, ErrForeignCertificate) {
		t.Errorf("add of a foreign certificate: %v", err)
	}
}
