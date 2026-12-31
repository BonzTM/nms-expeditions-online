package core_test

import (
	"slices"
	"testing"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

// AC-30: 1.1.x and this program clean up after each other only with equal values.
func TestFootprintEqualsPythonRelease(t *testing.T) {
	want := []string{
		"# NMS-EXPEDITIONS-ONLINE-START",
		"127.0.0.1 merged-nms-auth.nomanssky.com",
		"127.0.0.1 merged-nms-static.nomanssky.com",
		"127.0.0.1 merged-nms-discovery.nomanssky.com",
		"127.0.0.1 merged-nms-contentreport.nomanssky.com",
		"# NMS-EXPEDITIONS-ONLINE-END",
	}
	got := make([]string, 0, len(want))
	got = append(got, core.HostsMarkerStart)
	for _, host := range core.GameHosts() {
		got = append(got, core.RedirectAddress+" "+host)
	}
	got = append(got, core.HostsMarkerEnd)
	if !slices.Equal(got, want) {
		t.Errorf("hosts block = %q, want %q", got, want)
	}
	if core.CACommonName != "NMS Expedition Proxy CA" {
		t.Errorf("CA name = %q", core.CACommonName)
	}
}
