//go:build lite

package main

import (
	"fmt"
	"os"
)

// The server edition (go build -tags lite): 主机互联, SSH, and the AI and
// project sync that go with it, for a Linux server with no screen. No
// photos, albums, people, maps, recordings or WeChat are built in; the
// node itself (what the desktop app starts) is not either.
func main() {
	if code, ok := runSubcommand(os.Args[1:]); ok {
		os.Exit(code)
	}
	fmt.Fprint(os.Stderr, "rwc 服务器版\n\n"+meshUsage)
	os.Exit(2)
}

// openBrowser has no browser to open on a server: the link is printed for
// the owner to open elsewhere.
func openBrowser(string) {}
