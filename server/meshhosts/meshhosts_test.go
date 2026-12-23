package meshhosts

import (
	"strings"
	"testing"
)

func TestFindHostTakesWhatTheOwnerCallsIt(t *testing.T) {
	hosts := []Host{
		{NodeID: "n1", Name: "home-mac-mini.pb"},
		{NodeID: "n2", Name: "desktop-pc.pb"},
		{NodeID: "n3", Name: "linux-desktop.pb"},
	}
	for name, want := range map[string]string{
		"home-mac-mini.pb": "n1", "desktop-pc": "n2", "linux": "n3", "n2": "n2", " Mini ": "n1",
	} {
		if h, err := FindHost(hosts, name); err != nil || h.NodeID != want {
			t.Fatalf("%q: %+v %v", name, h, err)
		}
	}
	if _, err := FindHost(hosts, "desktop"); err == nil || !strings.Contains(err.Error(), "好几台") {
		t.Fatalf("two hosts match: %v", err)
	}
	if _, err := FindHost(hosts, "ipad"); err == nil || !strings.Contains(err.Error(), "现在有") {
		t.Fatalf("no such host: %v", err)
	}
	if h, ok := ByNode(hosts, "n3"); !ok || h.Name != "linux-desktop.pb" {
		t.Fatalf("by node: %+v %v", h, ok)
	}
}

func TestServicePortPrefersRWCs(t *testing.T) {
	if p := servicePort([]int{22, DefaultServicePort}); p != DefaultServicePort {
		t.Fatal(p)
	}
	if p := servicePort(nil); p != 0 {
		t.Fatal(p)
	}
}
