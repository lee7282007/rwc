//go:build !lite

package main

import (
	"fmt"
	"log"
	"os"
	"time"

	"github.com/lee7282007/rwc/server/parentwatch"
)

// orphanShutdownGrace bounds a shutdown that starts because the app is gone.
// The app forces a stuck shutdown after a few seconds when it stops the node
// itself; with the app gone nothing else would, and a node left half stopped
// would keep the backup port from the app's next node.
const orphanShutdownGrace = 10 * time.Second

// watchApp watches the desktop app that started the node, named by
// --parent-pid, and returns a channel closed once it has gone. A node started
// without the flag gets nil, which never fires.
func watchApp(args []string) <-chan struct{} {
	pid, ok := parentwatch.FromArgs(args)
	if !ok {
		return nil
	}
	log.Printf("Stops with the app that started it (pid %d)", pid)
	return parentwatch.Gone(pid, time.Second)
}

// waitForStop blocks until the node is asked to stop, by a signal or by the
// app that started it going away, and says why; orphaned is true for the
// latter.
func waitForStop(signals <-chan os.Signal, appGone <-chan struct{}) (reason string, orphaned bool) {
	select {
	case sig := <-signals:
		return fmt.Sprintf("received %s", sig), false
	case <-appGone:
		return "the app that started it is gone", true
	}
}
