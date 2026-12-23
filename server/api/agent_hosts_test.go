package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestThePhoneListsTheHostsWithoutTheirAddresses(t *testing.T) {
	old := accountHosts
	accountHosts = func() []agentHost {
		return []agentHost{
			{Name: "mac.pb", Role: "primary", Online: true, Self: true},
			{NodeID: "n1", Name: "linuxbox.pb", Role: "secondary", Online: false},
		}
	}
	t.Cleanup(func() { accountHosts = old })
	r, _ := newAgentsNode(t, "owner-1")
	if w := agentReq(t, r, nobody, http.MethodGet, "/api/agents/hosts", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential: %d", w.Code)
	}
	w := agentReq(t, r, bearer, http.MethodGet, "/api/agents/hosts", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("hosts: %d %s", w.Code, w.Body)
	}
	var got struct {
		Hosts []map[string]any `json:"hosts"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if len(got.Hosts) != 2 || got.Hosts[0]["self"] != true || got.Hosts[1]["node_id"] != "n1" || got.Hosts[1]["online"] != false {
		t.Fatalf("hosts %v", got.Hosts)
	}
	for _, h := range got.Hosts {
		for _, k := range []string{"ip4", "ip6", "endpoints", "addr"} {
			if _, ok := h[k]; ok {
				t.Fatalf("%s goes out through the relay: %v", k, h)
			}
		}
	}
}

func TestHostsWithoutTheMeshIsThisComputer(t *testing.T) {
	hs := accountHosts()
	if len(hs) == 0 || !hs[0].Self || hs[0].Name == "" {
		t.Fatalf("hosts %+v", hs)
	}
}
