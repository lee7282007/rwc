package faces

import (
	"cmp"
	"slices"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/personal"
)

// mePromptFaces is how many faces the "这是你吗？" question shows.
const mePromptFaces = 5

// MePromptJSON is the "这是你吗？" question: the candidate and up to 5 of its faces.
type MePromptJSON struct {
	Key   string    `json:"key"`
	Faces []FaceRef `json:"faces"`
}

// mePhotos is grouping.InferMe's input (contract §6.10.5): one MePhoto per
// library photo with an assigned face, carrying the faces of visible,
// non-hidden identities.
func (v *peopleView) mePhotos() []grouping.MePhoto {
	ids := make([]string, 0, len(v.byPhoto))
	for pid := range v.byPhoto {
		ids = append(ids, pid)
	}
	slices.Sort(ids)
	var out []grouping.MePhoto
	for _, pid := range ids {
		assigned := false
		mp := grouping.MePhoto{PhotoID: pid, DeviceID: v.photos[pid].DeviceID, Front: v.front[pid]}
		_, mp.Selfie = v.selfie[pid]
		for _, f := range v.byPhoto[pid] {
			if f.key == "" {
				continue
			}
			assigned = true
			if id := v.byKey[f.key]; id != nil && id.visible && !id.hidden {
				mp.Faces = append(mp.Faces, grouping.MeFace{Key: f.key, WidthPx: f.WidthPx})
			}
		}
		if assigned {
			out = append(out, mp)
		}
	}
	return out
}

// mePrompt is the "这是你吗？" question, asked once: only when the index is
// clustered, nobody is me, the question was never answered and InferMe has
// a candidate. It shows the candidate's cover and up to 4 more of its faces,
// best quality first.
func (v *peopleView) mePrompt() *MePromptJSON {
	if !v.clustered || v.me != nil || v.prefs[personal.PrefMePrompt] != "" {
		return nil
	}
	cands := grouping.InferMe(v.mePhotos())
	if len(cands) == 0 {
		return nil
	}
	id := v.byKey[cands[0].Key]
	if id == nil || id.hidden {
		return nil
	}
	out := &MePromptJSON{Key: id.key, Faces: []FaceRef{}}
	if id.cover != nil {
		out.Faces = append(out.Faces, faceRef(id.cover))
	}
	rest := slices.Clone(id.faces)
	slices.SortStableFunc(rest, func(a, b *viewFace) int {
		if a.Quality != b.Quality {
			return cmp.Compare(b.Quality, a.Quality)
		}
		return cmp.Compare(a.FaceID, b.FaceID)
	})
	for _, f := range rest {
		if len(out.Faces) == mePromptFaces {
			break
		}
		if f != id.cover {
			out.Faces = append(out.Faces, faceRef(f))
		}
	}
	return out
}
