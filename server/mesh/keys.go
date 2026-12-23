// Package mesh is 主机互联: every rwc host of one account joins a
// private network, gets a fixed address (10.77.x.x) and a name (xxx.pb),
// and can reach the others — SSH above all — at home or away, without
// Tailscale.
//
// The registry is the control plane (addresses, the network map, a relay
// of last resort). Traffic between hosts is WireGuard, carried directly
// over UDP when a path can be found and through the registry's relay
// otherwise. In this first phase the network lives inside the node
// process (a userspace TCP/IP stack), so it needs no administrator rights;
// programs reach it through `rwc-server nc` (ssh's ProxyCommand) and
// a local SOCKS5 proxy.
package mesh

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/ssh"
)

// Key is a Curve25519 key, used both for WireGuard and for the sealed
// path-discovery messages.
type Key [32]byte

func (k Key) String() string { return base64.StdEncoding.EncodeToString(k[:]) }

// ParseKey reads a base64 key as the registry stores it.
func ParseKey(s string) (Key, error) {
	var k Key
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		return k, fmt.Errorf("bad key %q", s)
	}
	copy(k[:], b)
	return k, nil
}

func newPrivateKey() (Key, error) {
	var k Key
	if _, err := rand.Read(k[:]); err != nil {
		return k, err
	}
	// Clamp as WireGuard does.
	k[0] &= 248
	k[31] = (k[31] & 127) | 64
	return k, nil
}

// Public derives the public half of a private Curve25519 key.
func (k Key) Public() Key {
	var pub Key
	out, _ := curve25519.X25519(k[:], curve25519.Basepoint)
	copy(pub[:], out)
	return pub
}

// Keys are this host's identity in the network. They are created once and
// kept in the state directory; only the public halves leave the host.
type Keys struct {
	WG      Key // WireGuard static key
	Disco   Key // seals path-discovery messages
	SSHHost ed25519.PrivateKey
}

type keysFile struct {
	WG      string `json:"wg_private"`
	Disco   string `json:"disco_private"`
	SSHHost string `json:"ssh_host_ed25519"`
}

// LoadOrCreateKeys reads dir/keys.json, creating it (mode 600) the first
// time.
func LoadOrCreateKeys(dir string) (*Keys, error) {
	path := filepath.Join(dir, "keys.json")
	if data, err := os.ReadFile(path); err == nil {
		var f keysFile
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		wg, err1 := ParseKey(f.WG)
		disco, err2 := ParseKey(f.Disco)
		seed, err3 := base64.StdEncoding.DecodeString(f.SSHHost)
		if err1 != nil || err2 != nil || err3 != nil || len(seed) != ed25519.SeedSize {
			return nil, fmt.Errorf("read %s: damaged keys", path)
		}
		return &Keys{WG: wg, Disco: disco, SSHHost: ed25519.NewKeyFromSeed(seed)}, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}

	wg, err := newPrivateKey()
	if err != nil {
		return nil, err
	}
	disco, err := newPrivateKey()
	if err != nil {
		return nil, err
	}
	_, host, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	k := &Keys{WG: wg, Disco: disco, SSHHost: host}
	data, _ := json.MarshalIndent(keysFile{
		WG: wg.String(), Disco: disco.String(),
		SSHHost: base64.StdEncoding.EncodeToString(host.Seed()),
	}, "", "  ")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, err
	}
	return k, nil
}

// SSHSigner is the host key of the built-in SSH server.
func (k *Keys) SSHSigner() (ssh.Signer, error) { return ssh.NewSignerFromKey(k.SSHHost) }

// SSHHostLine is the host key as an authorized_keys line, as published in
// the network map so peers can check it.
func (k *Keys) SSHHostLine() string {
	s, err := k.SSHSigner()
	if err != nil {
		return ""
	}
	line := ssh.MarshalAuthorizedKey(s.PublicKey())
	return string(line[:len(line)-1])
}
