package api

import (
	"net/http"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/mesh"
)

// agentHost is one of the account's hosts as the phone's 项目 sees it.
type agentHost struct {
	NodeID string `json:"node_id"` // "" for this computer
	Name   string `json:"name"`
	Role   string `json:"role,omitempty"` // primary (主节点) or secondary
	Online bool   `json:"online"`
	Self   bool   `json:"self,omitempty"`
}

// accountHosts lists this computer first, then the other hosts on 主机互联.
var accountHosts = func() []agentHost {
	self := agentHost{Online: true, Self: true}
	var peers []agentHost
	if g := mesh.Global(); g != nil {
		st := g.Status()
		self.Name, self.Role = st.Name, st.Role
		if st.State == "running" {
			for _, p := range st.Peers {
				peers = append(peers, agentHost{NodeID: p.NodeID, Name: p.Name, Role: p.Role, Online: p.Online})
			}
		}
	}
	if self.Name == "" {
		self.Name, _ = os.Hostname()
	}
	return append([]agentHost{self}, peers...)
}

// Hosts handles GET /api/agents/hosts: the account's hosts, for the phone's
// 项目 to pick one; it reaches the others through /api/dispatch/hosts/:node.
// Unlike /api/mesh/status it is relayed, so it leaves out their addresses,
// keys and settings.
func (h *AgentsHandler) Hosts(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"hosts": accountHosts()})
}
