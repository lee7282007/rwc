package p2p

import (
	"bytes"
	"net"
	"sync"
	"testing"
	"time"
)

type fakeChannel struct {
	mu     sync.Mutex
	sent   bytes.Buffer
	closed bool
}

func (f *fakeChannel) Send(b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent.Write(b)
	return nil
}

func (f *fakeChannel) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func (f *fakeChannel) snapshot() (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent.String(), f.closed
}

func TestBridgePumpsBothDirections(t *testing.T) {
	local, remote := net.Pipe()
	ch := &fakeChannel{}
	b := NewBridge(ch, local)

	// channel -> conn
	go b.HandleMessage([]byte("hello-from-channel"))
	buf := make([]byte, 64)
	remote.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := remote.Read(buf)
	if err != nil || string(buf[:n]) != "hello-from-channel" {
		t.Fatalf("conn read = %q, %v", buf[:n], err)
	}

	// conn -> channel
	if _, err := remote.Write([]byte("hello-from-conn")); err != nil {
		t.Fatalf("write: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got, _ := ch.snapshot(); got == "hello-from-conn" {
			break
		}
		if time.Now().After(deadline) {
			got, _ := ch.snapshot()
			t.Fatalf("channel got %q", got)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// conn 关闭 → channel 关闭
	remote.Close()
	deadline = time.Now().Add(2 * time.Second)
	for {
		if _, closed := ch.snapshot(); closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("channel not closed after conn EOF")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBridgeHandleCloseClosesConn(t *testing.T) {
	local, remote := net.Pipe()
	b := NewBridge(&fakeChannel{}, local)
	b.HandleClose()
	remote.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := remote.Read(make([]byte, 1)); err == nil {
		t.Fatalf("conn still open after HandleClose")
	}
}
