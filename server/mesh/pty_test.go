//go:build !windows

package mesh

import (
	"bytes"
	"io"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestAProgramInATerminalReadsWhatIsTyped(t *testing.T) {
	in, typed := io.Pipe()
	var out lockedBuf
	cmd := exec.Command("sh", "-c", `[ -t 0 ] && echo tty; read x; echo "got:$x"`)
	done := make(chan int)
	go func() {
		code, err := RunInTerminal(cmd, in, &out, 200, 20, nil)
		if err != nil {
			t.Error(err)
		}
		done <- code
	}()
	typed.Write([]byte("abc\r"))
	select {
	case code := <-done:
		if code != 0 || !strings.Contains(out.String(), "tty") || !strings.Contains(out.String(), "got:abc") {
			t.Fatalf("exit %d, showed %q", code, out.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("did not end; showed %q", out.String())
	}
	typed.Close()
}

func TestStoppingATerminalProgramKillsIt(t *testing.T) {
	in, typed := io.Pipe()
	defer typed.Close()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		_, _ = RunInTerminal(exec.Command("sleep", "60"), in, io.Discard, 80, 24, stop)
		close(done)
	}()
	time.Sleep(200 * time.Millisecond)
	close(stop)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still running after stop")
	}
}
