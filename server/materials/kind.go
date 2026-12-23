package materials

import (
	"strings"

	"github.com/lee7282007/rwc/server/documents"
	"github.com/lee7282007/rwc/server/model"
)

// kinds is what each extension is. .ts is left out on purpose: in a folder of
// code it is TypeScript, hardly ever video.
var kinds = map[string]string{}

func init() {
	for kind, exts := range map[string]string{
		model.MaterialImage: "jpg jpeg png heic heif webp gif tif tiff bmp svg",
		model.MaterialVideo: "mp4 mov m4v mkv webm avi wmv flv mpg",
		model.MaterialAudio: "mp3 wav m4a aac flac ogg weba",
	} {
		for _, e := range strings.Fields(exts) {
			kinds[e] = kind
		}
	}
}

// Kind is what a file is by its name: image, video, audio, or "" when it is
// not a material.
func Kind(name string) string { return kinds[documents.Ext(name)] }
