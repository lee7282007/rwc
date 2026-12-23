package main

import (
	"io"
	"log"
	"net"

	"github.com/pion/stun/v3"
)

// stunServer answers STUN Binding Requests (XOR-MAPPED-ADDRESS only) so
// paired endpoints can discover their public address for hole punching.
// It is intentionally not a TURN relay — relay fallback is the existing
// HTTPS tunnel.
type stunServer struct {
	conn net.PacketConn
}

func (s *stunServer) LocalAddr() net.Addr { return s.conn.LocalAddr() }
func (s *stunServer) Close() error        { return s.conn.Close() }

func startSTUNServer(listenAddr string) (io.Closer, error) {
	if listenAddr == "off" {
		return nil, nil
	}
	conn, err := net.ListenPacket("udp", listenAddr)
	if err != nil {
		return nil, err
	}
	s := &stunServer{conn: conn}
	go s.serve()
	log.Printf("STUN listening on %s", conn.LocalAddr())
	return s, nil
}

func (s *stunServer) serve() {
	buf := make([]byte, 1500)
	for {
		n, addr, err := s.conn.ReadFrom(buf)
		if err != nil {
			return // closed
		}
		msg := &stun.Message{Raw: append([]byte{}, buf[:n]...)}
		if err := msg.Decode(); err != nil || msg.Type != stun.BindingRequest {
			continue
		}
		udp, ok := addr.(*net.UDPAddr)
		if !ok {
			continue
		}
		resp, err := stun.Build(
			stun.NewTransactionIDSetter(msg.TransactionID),
			stun.BindingSuccess,
			&stun.XORMappedAddress{IP: udp.IP, Port: udp.Port},
			stun.Fingerprint,
		)
		if err != nil {
			continue
		}
		_, _ = s.conn.WriteTo(resp.Raw, addr)
	}
}
