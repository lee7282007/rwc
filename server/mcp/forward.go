package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
)

// Forwarder hands a request to the 主节点's MCP (api.MCPForwarder): body is
// the JSON-RPC request as it came, perms the asking token's permissions.
// handled is false when this host answers itself (it is the 主节点, or there
// is none); out is the 主节点's JSON-RPC response.
type Forwarder func(ctx context.Context, body []byte, perms []string) (out []byte, handled bool, err error)

// RelayedHeader marks a request the 主节点 runs for another host
// (api.MCPRelayedHeader): it is answered here and never handed on.
const RelayedHeader = "X-RWC-MCP-Relayed"

// localOnlyTools answer from this host even when it is not the 主节点.
var localOnlyTools = map[string]bool{"list_hosts": true}

// forwardable reports whether req goes to the 主节点: listing the tools and
// calling one, except the few about this host itself.
func forwardable(req rpcRequest) bool {
	switch req.Method {
	case "tools/list":
		return true
	case "tools/call":
		var p struct {
			Name string `json:"name"`
		}
		return json.Unmarshal(req.Params, &p) == nil && !localOnlyTools[p.Name]
	}
	return false
}

// forward answers req from the 主节点 when this host is not it. done is
// false when the request is to be answered here: no forwarder, the 主节点
// is this host, or (listing the tools only) the 主节点 is out of reach, so
// the AI still sees the tools and each call explains why it fails.
func (s *server) forward(w http.ResponseWriter, r *http.Request, body []byte, req rpcRequest, perms map[string]bool) (done bool) {
	if s.deps.Forward == nil || r.Header.Get(RelayedHeader) != "" || !forwardable(req) {
		return false
	}
	list := make([]string, 0, len(perms))
	for p, ok := range perms {
		if ok {
			list = append(list, p)
		}
	}
	sort.Strings(list)
	out, handled, err := s.deps.Forward(r.Context(), body, list)
	if !handled {
		return false
	}
	if err != nil {
		if req.Method == "tools/list" {
			return false
		}
		writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": err.Error()}},
			"isError": true,
		}})
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out)
	return true
}
