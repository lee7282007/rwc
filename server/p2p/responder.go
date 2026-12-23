package p2p

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lee7282007/rwc/server/registry"
	"github.com/pion/webrtc/v4"
)

var activeSessions atomic.Int64

// Status reports P2P responder state for the diagnostics endpoint.
func Status() map[string]any {
	return map[string]any{
		"enabled":         true,
		"active_sessions": activeSessions.Load(),
	}
}

// StartResponder long-polls the registry for WebRTC offers and answers
// them. Each incoming data channel is bridged to 127.0.0.1:localPort.
// Non-trickle ICE: the full SDP (with candidates) goes in one round trip.
func StartResponder(ctx context.Context, rc *registry.Client, nodeID string, localPort int, stunHost string) {
	go func() {
		for ctx.Err() == nil {
			sessionID, payload, ok, err := rc.PollP2POffer(nodeID)
			if err != nil {
				log.Printf("[p2p] poll error: %v", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
				continue
			}
			if !ok {
				continue
			}
			if err := answer(sessionID, payload, rc, localPort, stunHost); err != nil {
				log.Printf("[p2p] answer %s failed: %v", sessionID, err)
			}
		}
	}()
}

func answer(sessionID, offerJSON string, rc *registry.Client, localPort int, stunHost string) error {
	var offer webrtc.SessionDescription
	if err := json.Unmarshal([]byte(offerJSON), &offer); err != nil {
		return fmt.Errorf("bad offer: %w", err)
	}

	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{
		ICEServers: []webrtc.ICEServer{{URLs: []string{"stun:" + stunHost + ":3478"}}},
	})
	if err != nil {
		return err
	}

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		log.Printf("[p2p] data channel announced: %s", dc.Label())
		if dc.Label() == "ctrl" {
			return // SDP 占位通道,不承载流量
		}
		// 消息处理器必须在 OnOpen 之前注册:首个 HTTP 请求字节紧跟
		// 通道打开到达,晚注册会被 pion 丢弃。桥就绪前先缓冲。
		var (
			mu      sync.Mutex
			bridge  *Bridge
			pending [][]byte
		)
		dc.OnMessage(func(m webrtc.DataChannelMessage) {
			mu.Lock()
			defer mu.Unlock()
			if bridge == nil {
				pending = append(pending, append([]byte{}, m.Data...))
				return
			}
			bridge.HandleMessage(m.Data)
		})
		dc.OnClose(func() {
			mu.Lock()
			defer mu.Unlock()
			if bridge != nil {
				bridge.HandleClose()
			}
		})
		dc.OnOpen(func() {
			conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", localPort))
			if err != nil {
				log.Printf("[p2p] local dial failed: %v", err)
				_ = dc.Close()
				return
			}
			mu.Lock()
			bridge = NewBridge(dcChannel{dc}, conn)
			buffered := pending
			pending = nil
			for _, data := range buffered {
				bridge.HandleMessage(data)
			}
			mu.Unlock()
		})
	})

	// counted guards the active-session gauge: a PeerConnection can emit
	// several terminal states (Disconnected -> Closed) or a terminal state
	// without ever connecting, so increment/decrement at most once each —
	// otherwise the gauge drifts negative.
	var counted atomic.Bool
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		switch s {
		case webrtc.PeerConnectionStateConnected:
			if counted.CompareAndSwap(false, true) {
				activeSessions.Add(1)
			}
			log.Printf("[p2p] session %s connected", sessionID)
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed,
			webrtc.PeerConnectionStateDisconnected:
			if counted.CompareAndSwap(true, false) {
				activeSessions.Add(-1)
			}
			_ = pc.Close()
		}
	})

	if err := pc.SetRemoteDescription(offer); err != nil {
		return err
	}
	ans, err := pc.CreateAnswer(nil)
	if err != nil {
		return err
	}
	gatherDone := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(ans); err != nil {
		return err
	}
	select {
	case <-gatherDone:
	case <-time.After(5 * time.Second):
	}
	full, err := json.Marshal(pc.LocalDescription())
	if err != nil {
		return err
	}
	return rc.SendP2PAnswer(sessionID, string(full))
}

// dcChannel adapts *webrtc.DataChannel to the bridge Channel interface.
type dcChannel struct{ dc *webrtc.DataChannel }

func (d dcChannel) Send(b []byte) error { return d.dc.Send(b) }
func (d dcChannel) Close() error        { return d.dc.Close() }
