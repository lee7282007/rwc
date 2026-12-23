// Package parentwatch lets the node stop together with the desktop app that
// started it.
//
// The app stops its node when it quits, but an app that is killed or crashes
// cannot, and quitting it once left the node running for minutes as an orphan
// that still held the backup port. The app passes its own pid with
// --parent-pid; a node started without the flag (on its own, or headless) is
// not watched.
package parentwatch

import (
	"strconv"
	"strings"
	"time"
)

// Flag names the pid of the process the node stops with.
const Flag = "--parent-pid"

// FromArgs returns the pid given as "--parent-pid N" or "--parent-pid=N".
func FromArgs(args []string) (int, bool) {
	for i, arg := range args {
		var value string
		switch {
		case arg == Flag && i+1 < len(args):
			value = args[i+1]
		case strings.HasPrefix(arg, Flag+"="):
			value = strings.TrimPrefix(arg, Flag+"=")
		default:
			continue
		}
		pid, err := strconv.Atoi(value)
		if err != nil || pid <= 0 {
			return 0, false
		}
		return pid, true
	}
	return 0, false
}

// Gone returns a channel that is closed once the process pid has gone,
// checked now and then every interval.
func Gone(pid int, every time.Duration) <-chan struct{} {
	gone := make(chan struct{})
	alive := probe(pid)
	go func() {
		defer close(gone)
		tick := time.NewTicker(every)
		defer tick.Stop()
		for alive() {
			<-tick.C
		}
	}()
	return gone
}
