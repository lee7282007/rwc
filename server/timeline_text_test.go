package main

import (
	"testing"

	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/timeline"
)

// The timeline reads place names and picture text from the photo library.
// Without a library runtime both stay nil interfaces, so the timeline never
// calls a nil *library.Service (search_timeline then searches no picture text).
func TestTimelineLibraryGivesPlacesAndText(t *testing.T) {
	places, text := timelineLibrary(nil)
	if places != nil || text != nil {
		t.Fatalf("no library runtime: places %v, text %v; want nil interfaces", places, text)
	}
	svc := library.NewService(nil, nil, nil, "u1")
	places, text = timelineLibrary(&libraryRuntime{svc: svc})
	if places != timeline.PlaceSource(svc) || text != timeline.TextSource(svc) {
		t.Fatalf("library runtime: places %v, text %v; want the library service", places, text)
	}
}
