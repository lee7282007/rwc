package mesh

import (
	"io"
	"os/exec"
)

// RunInTerminal runs cmd in a pseudo-terminal of cols×rows: what is read
// from in is typed into it, and what it shows is written to out. Closing
// stop kills it. It returns the exit code.
func RunInTerminal(cmd *exec.Cmd, in io.Reader, out io.Writer, cols, rows uint32, stop <-chan struct{}) (int, error) {
	return runWithPTY(cmd, struct {
		io.Reader
		io.Writer
	}{in, out}, cols, rows, nil, stop)
}
