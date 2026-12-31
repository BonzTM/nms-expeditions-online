package proxy

import (
	"testing"
	"time"
)

// The other tests use short times. This one pins the values of 1.1.x.
func TestUpstreamDefaults(t *testing.T) {
	want := UpstreamTimeouts{Step: 15 * time.Second, Total: 120 * time.Second, Season: 5 * time.Second}
	if got := (UpstreamTimeouts{}).withDefaults(); got != want {
		t.Errorf("timeouts = %+v, want %+v", got, want)
	}
	if own := (UpstreamTimeouts{Step: 1, Total: 2, Season: 3}); own.withDefaults() != own {
		t.Error("a given timeout was replaced")
	}
	if httpsPort != 443 {
		t.Errorf("port = %d", httpsPort)
	}
}
