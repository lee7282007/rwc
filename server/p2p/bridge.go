// Package p2p bridges WebRTC data channels to the local HTTP API so the
// phone can reach the storage node directly, bypassing the relay.
package p2p

import (
	"net"
	"sync"
)

// maxFrame keeps each data-channel message within the safe SCTP interop
// size used by browser/libwebrtc stacks.
const maxFrame = 16 * 1024

// Channel is the minimal data-channel surface the bridge needs; the
// responder adapts *webrtc.DataChannel to it, tests use fakes.
type Channel interface {
	Send([]byte) error
	Close() error
}

// Bridge pumps bytes between one data channel and one local TCP conn.
type Bridge struct {
	ch       Channel
	conn     net.Conn
	closeOne sync.Once
}

func NewBridge(ch Channel, conn net.Conn) *Bridge {
	b := &Bridge{ch: ch, conn: conn}
	go b.pumpConnToChannel()
	return b
}

// HandleMessage forwards channel bytes into the TCP conn.
func (b *Bridge) HandleMessage(data []byte) {
	if _, err := b.conn.Write(data); err != nil {
		b.shutdown()
	}
}

// HandleClose is called when the data channel closed.
func (b *Bridge) HandleClose() { b.shutdown() }

func (b *Bridge) pumpConnToChannel() {
	buf := make([]byte, maxFrame)
	for {
		n, err := b.conn.Read(buf)
		if n > 0 {
			if sendErr := b.ch.Send(append([]byte{}, buf[:n]...)); sendErr != nil {
				break
			}
		}
		if err != nil {
			break
		}
	}
	b.shutdown()
}

func (b *Bridge) shutdown() {
	b.closeOne.Do(func() {
		_ = b.conn.Close()
		_ = b.ch.Close()
	})
}
