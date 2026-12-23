//go:build windows

package mesh

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// runWithPTY runs cmd in a Windows pseudo console (ConPTY), so shells and
// full-screen programs behave as in a terminal window.
func runWithPTY(cmd *exec.Cmd, ch io.ReadWriter, cols, rows uint32, resize <-chan [2]uint32, stop <-chan struct{}) (int, error) {
	c, r := winsize(cols, rows)
	if c == 0 {
		c = 80
	}
	if r == 0 {
		r = 24
	}
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return 0, err
	}
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		windows.CloseHandle(inR)
		windows.CloseHandle(inW)
		return 0, err
	}
	var hpc windows.Handle
	err := windows.CreatePseudoConsole(windows.Coord{X: int16(c), Y: int16(r)}, inR, outW, 0, &hpc)
	// The pseudo console holds its own references to these two ends.
	windows.CloseHandle(inR)
	windows.CloseHandle(outW)
	in := os.NewFile(uintptr(inW), "conpty-in")
	out := os.NewFile(uintptr(outR), "conpty-out")
	defer in.Close()
	defer out.Close()
	if err != nil {
		return 0, fmt.Errorf("create pseudo console: %w", err)
	}
	closed := false
	closePC := func() {
		if !closed {
			closed = true
			windows.ClosePseudoConsole(hpc)
		}
	}
	defer closePC()

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return 0, err
	}
	defer attrs.Delete()
	// The attribute's value is the console handle itself.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&hpc)), unsafe.Sizeof(hpc)); err != nil {
		return 0, err
	}
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(*si))
	// No inherited standard handles: the child talks to the console only.
	si.Flags = windows.STARTF_USESTDHANDLES

	cmdLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(cmd.Args))
	if err != nil {
		return 0, err
	}
	var dir *uint16
	if cmd.Dir != "" {
		if dir, err = windows.UTF16PtrFromString(cmd.Dir); err != nil {
			return 0, err
		}
	}
	env := envBlock(cmd.Env)
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, cmdLine, nil, nil, false,
		windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT,
		&env[0], dir, &si.StartupInfo, &pi); err != nil {
		return 0, fmt.Errorf("start %s: %w", cmd.Args[0], err)
	}
	defer windows.CloseHandle(pi.Process)
	windows.CloseHandle(pi.Thread)

	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case sz := <-resize:
				c, r := winsize(sz[0], sz[1])
				_ = windows.ResizePseudoConsole(hpc, windows.Coord{X: int16(c), Y: int16(r)})
			case <-stop:
				// Closing the console afterwards ends what it started.
				_ = windows.TerminateProcess(pi.Process, 1)
				stop = nil
			case <-done:
				return
			}
		}
	}()
	go func() { _, _ = io.Copy(in, ch) }()
	outDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(ch, out)
		close(outDone)
	}()

	_, _ = windows.WaitForSingleObject(pi.Process, windows.INFINITE)
	var code uint32
	_ = windows.GetExitCodeProcess(pi.Process, &code)
	// Closing the console flushes its last output and ends the reader.
	closePC()
	<-outDone
	return int(code), nil
}

// envBlock is a Windows environment block: KEY=VALUE\0 ... \0.
func envBlock(env []string) []uint16 {
	if len(env) == 0 {
		return []uint16{0, 0}
	}
	var b []uint16
	for _, kv := range env {
		if strings.IndexByte(kv, 0) >= 0 {
			continue
		}
		b = append(b, utf16.Encode([]rune(kv))...)
		b = append(b, 0)
	}
	return append(b, 0)
}
