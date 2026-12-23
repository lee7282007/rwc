package mesh

import (
	"bytes"
	"crypto/rand"
	"errors"
	"net/netip"

	"golang.org/x/crypto/nacl/box"
)

// Path discovery ("disco") messages find and keep direct UDP paths
// between hosts. They travel on the same UDP socket as WireGuard (told
// apart by a magic prefix WireGuard never starts with) and, for
// call-me-maybe, through the relay. Each is sealed with NaCl box between
// the two hosts' disco keys, so a forged or replayed-from-elsewhere
// message cannot steer traffic.
//
// Wire: magic(6) | sender disco public key(32) | nonce(24) | sealed body.
// Body: type(1) | fields.

var discoMagic = []byte("PBdsc\x01")

const (
	discoHeader = 6 + 32 + 24

	discoPing        = 1 // txid(12)
	discoPong        = 2 // txid(12) | observed source (len-prefixed AddrPort)
	discoCallMeMaybe = 3 // count(1) | endpoints (len-prefixed AddrPort each)
)

type txID [12]byte

type discoMsg struct {
	kind      byte
	tx        txID
	observed  netip.AddrPort
	endpoints []netip.AddrPort
}

func isDisco(b []byte) bool { return len(b) > discoHeader && bytes.HasPrefix(b, discoMagic) }

func appendAddrPort(b []byte, ap netip.AddrPort) []byte {
	enc, _ := ap.MarshalBinary()
	b = append(b, byte(len(enc)))
	return append(b, enc...)
}

func readAddrPort(b []byte) (netip.AddrPort, []byte, error) {
	if len(b) < 1 || len(b) < 1+int(b[0]) {
		return netip.AddrPort{}, nil, errors.New("short addr")
	}
	var ap netip.AddrPort
	if err := ap.UnmarshalBinary(b[1 : 1+int(b[0])]); err != nil {
		return netip.AddrPort{}, nil, err
	}
	return ap, b[1+int(b[0]):], nil
}

func (m *discoMsg) body() []byte {
	b := []byte{m.kind}
	switch m.kind {
	case discoPing:
		b = append(b, m.tx[:]...)
	case discoPong:
		b = append(b, m.tx[:]...)
		b = appendAddrPort(b, m.observed)
	case discoCallMeMaybe:
		n := len(m.endpoints)
		if n > 16 {
			n = 16
		}
		b = append(b, byte(n))
		for _, ep := range m.endpoints[:n] {
			b = appendAddrPort(b, ep)
		}
	}
	return b
}

func parseDiscoBody(b []byte) (*discoMsg, error) {
	if len(b) < 1 {
		return nil, errors.New("empty disco body")
	}
	m := &discoMsg{kind: b[0]}
	b = b[1:]
	switch m.kind {
	case discoPing, discoPong:
		if len(b) < 12 {
			return nil, errors.New("short disco ping")
		}
		copy(m.tx[:], b[:12])
		if m.kind == discoPong {
			ap, _, err := readAddrPort(b[12:])
			if err != nil {
				return nil, err
			}
			m.observed = ap
		}
	case discoCallMeMaybe:
		if len(b) < 1 {
			return nil, errors.New("short call-me-maybe")
		}
		n := int(b[0])
		b = b[1:]
		for i := 0; i < n && i < 16; i++ {
			ap, rest, err := readAddrPort(b)
			if err != nil {
				return nil, err
			}
			m.endpoints = append(m.endpoints, ap)
			b = rest
		}
	default:
		return nil, errors.New("unknown disco message")
	}
	return m, nil
}

// sealDisco wraps a message from us (priv/pub) to a peer's disco key.
func sealDisco(m *discoMsg, priv, pub, peer Key) []byte {
	var nonce [24]byte
	_, _ = rand.Read(nonce[:])
	out := make([]byte, 0, discoHeader+64)
	out = append(out, discoMagic...)
	out = append(out, pub[:]...)
	out = append(out, nonce[:]...)
	p, k := [32]byte(peer), [32]byte(priv)
	return box.Seal(out, m.body(), &nonce, &p, &k)
}

// openDisco returns the sender's disco key and the message, if it was
// sealed by a key known() accepts.
func openDisco(b []byte, priv Key, known func(Key) bool) (Key, *discoMsg, error) {
	var sender Key
	if !isDisco(b) {
		return sender, nil, errors.New("not disco")
	}
	copy(sender[:], b[6:38])
	if !known(sender) {
		return sender, nil, errors.New("disco from unknown key")
	}
	var nonce [24]byte
	copy(nonce[:], b[38:62])
	s, k := [32]byte(sender), [32]byte(priv)
	body, ok := box.Open(nil, b[discoHeader:], &nonce, &s, &k)
	if !ok {
		return sender, nil, errors.New("disco seal does not open")
	}
	m, err := parseDiscoBody(body)
	return sender, m, err
}

func newTxID() txID {
	var t txID
	_, _ = rand.Read(t[:])
	return t
}
