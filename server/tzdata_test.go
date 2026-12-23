package main

import (
	"go/build"
	"slices"
	"testing"
)

// The calendar and contacts tools show times in the phone calendar's zone,
// an IANA name such as Asia/Shanghai. Go reads those names from the system
// zoneinfo, which a Windows PC does not have (nor a slim Docker image), and
// a zone the node cannot read makes the vote pass to a GMT feed or a
// GMT-0500 invite instead. So the node binary embeds its own copy, which
// Go uses only after the system zoneinfo.
func TestServerCarriesItsOwnTimeZoneDatabase(t *testing.T) {
	for _, goos := range []string{"windows", "linux", "darwin"} {
		ctxt := build.Default
		ctxt.GOOS = goos
		pkg, err := ctxt.ImportDir(".", 0)
		if err != nil {
			t.Fatalf("%s: ImportDir: %v", goos, err)
		}
		if !slices.Contains(pkg.Imports, "time/tzdata") {
			t.Errorf("%s: package main does not import time/tzdata; a node without system zoneinfo cannot read Asia/Shanghai", goos)
		}
	}
}
