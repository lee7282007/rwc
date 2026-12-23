package remote

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/mesh"
	"golang.org/x/crypto/ssh"
)

// TerminalHandler gives the phone a terminal on a host of 主机互联: a
// WebSocket here becomes an SSH session, over the network, with the
// target's built-in SSH server. The target's host key is checked against
// the network map; no password is involved.
type TerminalHandler struct{}

func NewTerminalHandler() *TerminalHandler { return &TerminalHandler{} }

// wsWriter wraps a WebSocket connection as an io.Writer (thread-safe).
type wsWriter struct {
	conn *websocket.Conn
	ctx  context.Context
	mu   sync.Mutex
}

func (w *wsWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := make([]byte, len(p))
	copy(b, p)
	if err := w.conn.Write(w.ctx, websocket.MessageBinary, b); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Connect handles GET /api/terminal/ws?host=<name or mesh address>&nodeId=<id>.
// ip= is accepted as another name for host=.
func (h *TerminalHandler) Connect(c *gin.Context) {
	nodeId := c.Query("nodeId")
	host := c.Query("host")
	if host == "" {
		host = c.Query("ip")
	}
	if host == "" {
		c.String(http.StatusBadRequest, "host required")
		return
	}
	var m *mesh.Mesh
	if g := mesh.Global(); g != nil {
		m = g.Mesh()
	}
	if m == nil {
		c.String(http.StatusServiceUnavailable, "这台电脑没有打开主机互联")
		return
	}
	hostKey, isWindows, err := m.HostKeyFor(host)
	if errors.Is(err, mesh.ErrNoSuchHost) {
		c.String(http.StatusNotFound, "主机互联里没有 "+host)
		return
	}
	if err != nil {
		c.String(http.StatusConflict, err.Error())
		return
	}

	conn, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		log.Printf("[terminal] ws accept: %v", err)
		return
	}
	defer conn.CloseNow()

	// 15s for connection setup (dial + SSH handshake).
	setupCtx, setupCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer setupCancel()
	// Unbounded context for the live session; cancelled on WS close.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	raw, err := m.Dial(setupCtx, host, 22)
	if err != nil {
		conn.Close(websocket.StatusInternalError, "dial failed")
		log.Printf("[terminal] dial %s: %v", host, err)
		return
	}
	defer raw.Close()
	if deadline, ok := setupCtx.Deadline(); ok {
		raw.SetDeadline(deadline) //nolint:errcheck
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(raw, host+":22", &ssh.ClientConfig{
		User:            "rwc",
		HostKeyCallback: ssh.FixedHostKey(hostKey),
	})
	if err != nil {
		conn.Close(websocket.StatusInternalError, "ssh failed")
		log.Printf("[terminal] ssh %s: %v", host, err)
		return
	}
	raw.SetDeadline(time.Time{}) //nolint:errcheck
	setupCancel()
	client := ssh.NewClient(sshConn, chans, reqs)
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		conn.Close(websocket.StatusInternalError, "session failed")
		return
	}
	defer session.Close()

	if err := session.RequestPty("xterm-256color", 24, 80, ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 38400,
		ssh.TTY_OP_OSPEED: 38400,
	}); err != nil {
		conn.Close(websocket.StatusInternalError, "pty failed")
		return
	}

	sessionName := "rwc"
	if len(nodeId) >= 8 {
		sessionName = "rwc-" + nodeId[:8]
	}
	for _, c := range sessionName {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
			conn.Close(websocket.StatusPolicyViolation, "invalid nodeId")
			return
		}
	}

	stdin, err := session.StdinPipe()
	if err != nil {
		conn.Close(websocket.StatusInternalError, "stdin failed")
		return
	}

	out := &wsWriter{conn: conn, ctx: ctx}
	session.Stdout = out
	session.Stderr = out

	// tmux keeps the session when the phone drops; without it, a shell.
	var start error
	if isWindows {
		start = session.Shell()
	} else {
		start = session.Start("command -v tmux >/dev/null 2>&1 && exec tmux new-session -A -s " + sessionName + `; exec "${SHELL:-/bin/sh}" -l`)
	}
	if start != nil {
		conn.Close(websocket.StatusInternalError, "start failed")
		log.Printf("[terminal] start shell on %s: %v", host, start)
		return
	}

	// WebSocket read loop: forwards input to SSH stdin, handles resize messages.
	go func() {
		defer cancel()
		for {
			msgType, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if msgType == websocket.MessageText {
				var msg struct {
					Type string `json:"type"`
					Cols int    `json:"cols"`
					Rows int    `json:"rows"`
				}
				if json.Unmarshal(data, &msg) == nil && msg.Type == "resize" {
					session.WindowChange(msg.Rows, msg.Cols)
				}
			} else {
				if _, err := stdin.Write(data); err != nil {
					return
				}
			}
		}
	}()

	done := make(chan error, 1)
	go func() { done <- session.Wait() }()

	select {
	case <-ctx.Done():
		client.Close()
		<-done
	case <-done:
	}
	conn.Close(websocket.StatusNormalClosure, "")
}
