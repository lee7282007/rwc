package faces

import "slices"

// NamedPeopleByPhoto maps each library photo to the canonical people.id (no
// "p-") of every named person and "me" in it — hidden ones included,
// unnamed groups never — sorted; photos with none are absent. Built from the
// people view (same faces as NamesIn). Another owner: ErrOtherAccount; no
// people store: an empty map. The timeline stores these ids and drops hidden
// people when it reads them back.
func (s *Service) NamedPeopleByPhoto(owner string) (map[string][]string, error) {
	v, err := s.readView(owner)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	if v == nil {
		return out, nil
	}
	for photoID, faces := range v.byPhoto {
		var ids []string
		for _, f := range faces {
			id := v.byKey[f.key]
			if id == nil || id.person == nil || !id.named {
				continue
			}
			if !slices.Contains(ids, id.person.ID) {
				ids = append(ids, id.person.ID)
			}
		}
		if len(ids) > 0 {
			slices.Sort(ids)
			out[photoID] = ids
		}
	}
	return out, nil
}
