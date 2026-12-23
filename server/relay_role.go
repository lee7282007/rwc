//go:build !lite

package main

import (
	"log"

	"github.com/lee7282007/rwc/server/mesh"
)

// The relay has one port for phones away from home, and whichever node opens
// its tunnel first gets them. Only the 主节点 may: on 2026-12-17 another
// computer took the port while the 主节点 restarted, and phones reached its
// empty library until the tunnel was closed by hand.

type relayRole int

const (
	relayWait    relayRole = iota // not known yet: open nothing, ask again soon
	relayPrimary                  // this node serves the phones
	relayOther                    // another computer is the 主节点
)

// String is also the tunnel state the app shows.
func (r relayRole) String() string {
	switch r {
	case relayPrimary:
		return "primary"
	case relayOther:
		return "secondary"
	}
	return "waiting"
}

// relayRoleKey remembers the last known role in node_meta, so that the
// 主节点 tunnels at once after a restart, also when 主机互联 is broken, and
// the other computers stay out meanwhile.
const relayRoleKey = "relay_role"

type metaStore interface {
	Meta(key string) (string, error)
	SetMeta(key, value string) error
}

// relayRoleFrom reads the role off 主机互联's status. known is false while
// the network map has not arrived or the network is off.
func relayRoleFrom(st mesh.Status) (role relayRole, known bool) {
	switch st.Role {
	case "primary":
		return relayPrimary, true
	case "":
		return relayWait, false
	}
	for _, p := range st.Peers {
		if p.Role == "primary" {
			return relayOther, true
		}
	}
	// No 主节点 chosen in this account: as before there were roles.
	return relayPrimary, true
}

// decideRelayRole says whether this node may open the tunnel now.
func decideRelayRole(st mesh.Status, meta metaStore) relayRole {
	last, err := meta.Meta(relayRoleKey)
	if err != nil {
		log.Printf("relay role: read: %v", err)
	}
	if role, known := relayRoleFrom(st); known {
		if value := role.String(); value != last {
			if err := meta.SetMeta(relayRoleKey, value); err != nil {
				log.Printf("relay role: save: %v", err)
			}
		}
		return role
	}
	switch {
	case last == "primary":
		return relayPrimary
	case last == "secondary":
		return relayOther
	case st.State == "starting" || st.State == "running":
		return relayWait
	}
	// 主机互联 is off or broken and never told a role: a single computer.
	return relayPrimary
}

// currentRelayRole is decideRelayRole for the running node.
func currentRelayRole(meta metaStore) relayRole {
	st := mesh.Status{State: "off"}
	if g := mesh.Global(); g != nil {
		st = g.Status()
	}
	return decideRelayRole(st, meta)
}
