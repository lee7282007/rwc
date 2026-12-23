package main

import (
	"net"
	"testing"
	"time"

	"github.com/pion/stun/v3"
)

func TestSTUNServerAnswersBindingRequest(t *testing.T) {
	closer, err := startSTUNServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("startSTUNServer() error = %v", err)
	}
	t.Cleanup(func() { closer.Close() })

	addr := closer.(*stunServer).LocalAddr().String()

	conn, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	req := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	if _, err := conn.Write(req.Raw); err != nil {
		t.Fatalf("write: %v", err)
	}

	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1500)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	resp := &stun.Message{Raw: buf[:n]}
	if err := resp.Decode(); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var mapped stun.XORMappedAddress
	if err := mapped.GetFrom(resp); err != nil {
		t.Fatalf("no XOR-MAPPED-ADDRESS: %v", err)
	}
	if mapped.Port == 0 {
		t.Fatalf("mapped port = 0")
	}
}

func TestSTUNServerDisabled(t *testing.T) {
	closer, err := startSTUNServer("off")
	if err != nil || closer != nil {
		t.Fatalf("off => (nil,nil), got (%v,%v)", closer, err)
	}
}
