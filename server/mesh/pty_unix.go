//go:build !windows

package mesh

import (
	"io"
	"os/exec"
	"time"

	"github.com/creack/pty"
)

func runWithPTY(cmd *exec.Cmd, ch io.ReadWriter, cols, rows uint32, resize <-chan [2]uint32, stop <-chan struct{}) (int, error) {
	c, r := winsize(cols, rows)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: c, Rows: r})
	if err != nil {
		return 0, err
	}
	defer f.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case sz := <-resize:
				c, r := winsize(sz[0], sz[1])
				_ = pty.Setsize(f, &pty.Winsize{Cols: c, Rows: r})
			case <-stop:
				_ = cmd.Process.Kill()
				stop = nil
			case <-done:
				return
			}
		}
	}()
	go func() { _, _ = io.Copy(f, ch) }()
	out := make(chan struct{})
	go func() {
		_, _ = io.Copy(ch, f)
		close(out)
	}()
	err = cmd.Wait()
	// The last output can still be in the terminal after the shell exits.
	select {
	case <-out:
	case <-time.After(500 * time.Millisecond):
	}
	return exitCode(err), nil
}
