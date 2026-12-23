package library

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/vision"
)

const (
	DefaultLimit = 50
	MaxLimit     = 200
)

// Library is what the service reads from the node's main database, and the
// album calls it makes there; *database.DB implements it.
type Library interface {
	Photos
	GetPhoto(id string) (*model.Photo, error)
	GetDeviceNames(ids []string) (map[string]string, error)
	AlbumPhotoIDs(name string) (map[string]bool, error)
	PhotoAlbumNames(photoID string) ([]string, error)
	LibraryAlbums() ([]database.LibraryAlbum, error)
	GetTranscript(kind, mediaID string) (*model.Transcript, error)
	TranscriptProgress() (done, total int, err error)
	CreateAlbum(a *model.SharedAlbum) error
	AddPhotosToAlbum(albumID string, photoIDs []string, addedBy string) error
	RemovePhotoFromAlbum(albumID, photoID string) error
}

// Service answers the AI tools' questions about the photo library.
type Service struct {
	index *Index
	db    Library
	files Files
	owner string // the node owner's account, owner of albums the AI makes
}

func NewService(index *Index, db Library, files Files, owner string) *Service {
	return &Service{index: index, db: db, files: files, owner: owner}
}

// Available reports whether the photo files can be opened now: false when
// the store is unavailable or its drive was unplugged while the node runs.
func (s *Service) Available() bool { return usable(s.files) }

// Query narrows a search; zero values mean "any".
type Query struct {
	From, To time.Time
	Place    string // matched against any part of the place's names
	Text     string // matched against the text read from the picture and its labels
	Album    string // album name, phone or RWC
	Device   string // device name
	Kind     string // "photo", "video" or ""
	Limit    int    // DefaultLimit when 0, at most MaxLimit
	After    string // the previous page's Next
	// Only keeps just these photo ids (an empty set matches nothing); nil
	// means any photo. The MCP person filter fills it from the people
	// service, so this package never needs to know about faces.
	Only map[string]bool
}

// Hit is one photo or video found.
type Hit struct {
	ID      string
	At      time.Time
	Kind    string // "photo" or "video"
	Place   string // label, "" when unknown
	Device  string
	Preview string // absolute path of the 1080 preview
	Text    string // text read from the picture
	Labels  []vision.Label
	Heard   string // what was said, for videos with a transcript
}

// Page is one page of hits; Next is the cursor for the next page, "" at the end.
type Page struct {
	Hits []Hit
	Next string
}

func kindOf(p *model.Photo) string {
	if isVideo(p) {
		return "video"
	}
	return "photo"
}

// cursor marks a position in the newest-first order.
func cursor(p *model.Photo) string {
	return strconv.FormatInt(photoTime(p).UnixNano(), 10) + "|" + p.ID
}

// after reports whether p comes after the cursor in newest-first order
// (newestFirst: time, then id, both descending).
func after(p *model.Photo, cur string) bool {
	nanos, id, ok := strings.Cut(cur, "|")
	n, err := strconv.ParseInt(nanos, 10, 64)
	if !ok || err != nil {
		return true
	}
	t := photoTime(p).UnixNano()
	return t < n || (t == n && p.ID < id)
}

// Search finds photos and videos matching q, newest first.
func (s *Service) Search(q Query) (Page, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		limit = MaxLimit
	}
	photos, err := s.db.LibraryPhotos()
	if err != nil {
		return Page{}, err
	}
	newestFirst(photos)
	places, err := s.index.Places()
	if err != nil {
		return Page{}, err
	}
	keep, err := s.filters(q, photos, places)
	if err != nil {
		return Page{}, err
	}
	var picked []*model.Photo
	var next string
	for _, p := range photos {
		if q.After != "" && !after(p, q.After) {
			continue
		}
		if !keep(p) {
			continue
		}
		if len(picked) == limit {
			next = cursor(picked[len(picked)-1])
			break
		}
		picked = append(picked, p)
	}
	hits, err := s.hits(picked, places)
	return Page{Hits: hits, Next: next}, err
}

// filters turns q into one predicate over photos.
func (s *Service) filters(q Query, photos []*model.Photo, places map[string]Place) (func(*model.Photo) bool, error) {
	var sets []map[string]bool
	if q.Text != "" {
		set, err := s.index.SearchText(q.Text)
		if err != nil {
			return nil, err
		}
		sets = append(sets, set)
	}
	if q.Album != "" {
		set, err := s.db.AlbumPhotoIDs(q.Album)
		if err != nil {
			return nil, err
		}
		sets = append(sets, set)
	}
	if q.Only != nil {
		sets = append(sets, q.Only)
	}
	placeKeys := map[string]bool{}
	for key, p := range places {
		if q.Place != "" && strings.Contains(strings.Join([]string{p.Country, p.Province, p.City, p.District, p.Name, p.POI}, " "), q.Place) {
			placeKeys[key] = true
		}
	}
	devices := map[string]bool{}
	if q.Device != "" {
		names, err := s.deviceNames(photos)
		if err != nil {
			return nil, err
		}
		for id, name := range names {
			if strings.Contains(name, q.Device) {
				devices[id] = true
			}
		}
	}
	return func(p *model.Photo) bool {
		at := photoTime(p)
		if (!q.From.IsZero() && at.Before(q.From)) || (!q.To.IsZero() && at.After(q.To)) {
			return false
		}
		if q.Kind != "" && kindOf(p) != q.Kind {
			return false
		}
		if q.Place != "" {
			key, ok := PlaceKey(p.Latitude, p.Longitude)
			if !ok || !placeKeys[key] {
				return false
			}
		}
		if q.Device != "" && !devices[p.DeviceID] {
			return false
		}
		for _, set := range sets {
			if !set[p.ID] {
				return false
			}
		}
		return true
	}, nil
}

// deviceNames names the devices that took photos.
func (s *Service) deviceNames(photos []*model.Photo) (map[string]string, error) {
	seen := map[string]bool{}
	var ids []string
	for _, p := range photos {
		if p.DeviceID != "" && !seen[p.DeviceID] {
			seen[p.DeviceID] = true
			ids = append(ids, p.DeviceID)
		}
	}
	return s.db.GetDeviceNames(ids)
}

// hits fills in what the tools show for each photo.
func (s *Service) hits(photos []*model.Photo, places map[string]Place) ([]Hit, error) {
	names, err := s.deviceNames(photos)
	if err != nil {
		return nil, err
	}
	out := make([]Hit, 0, len(photos))
	for _, p := range photos {
		h := Hit{ID: p.ID, At: photoTime(p), Kind: kindOf(p), Device: names[p.DeviceID], Preview: s.files.ThumbnailPath(p.ID, "preview")}
		if key, ok := PlaceKey(p.Latitude, p.Longitude); ok {
			h.Place = places[key].Label()
		}
		a, ok, err := s.index.Analysis(p.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			h.Text, h.Labels = a.Text, a.Labels
		}
		if isVideo(p) {
			t, err := s.db.GetTranscript(model.TranscriptVideo, p.ID)
			if err != nil {
				return nil, err
			}
			if t != nil && t.Status == model.TranscriptDone {
				h.Heard = t.Text
			}
		}
		out = append(out, h)
	}
	return out, nil
}

// Detail is everything the tools show about one photo or video.
type Detail struct {
	Hit
	Coordinates string // "lat,lon", "" without GPS
	Original    string // path of the original, "" when it cannot be found
	Albums      []string
	Width       int
	Height      int
	Size        int64
	Transcript  *model.Transcript // videos only; nil before transcription
}

// Photo returns one photo's details; ok is false when there is no such photo.
func (s *Service) Photo(id string) (Detail, bool, error) {
	p, err := s.db.GetPhoto(id)
	if err != nil || p == nil {
		return Detail{}, false, err
	}
	places, err := s.index.Places()
	if err != nil {
		return Detail{}, false, err
	}
	hits, err := s.hits([]*model.Photo{p}, places)
	if err != nil {
		return Detail{}, false, err
	}
	d := Detail{Hit: hits[0], Width: p.Width, Height: p.Height, Size: p.Size}
	if p.Latitude != nil && p.Longitude != nil {
		d.Coordinates = fmt.Sprintf("%.5f,%.5f", *p.Latitude, *p.Longitude)
	}
	if path, err := s.files.OriginalPath(p.ID, filepath.Ext(p.Filename)); err == nil {
		d.Original = path
	}
	if d.Albums, err = s.db.PhotoAlbumNames(p.ID); err != nil {
		return Detail{}, false, err
	}
	if isVideo(p) {
		if d.Transcript, err = s.db.GetTranscript(model.TranscriptVideo, p.ID); err != nil {
			return Detail{}, false, err
		}
	}
	return d, true, nil
}

// PlaceCount is how many photos were taken at a place, and when.
type PlaceCount struct {
	Label       string
	Count       int
	First, Last time.Time
}

// Places summarizes where photos in [from, to] were taken, by city ("city")
// or by spot ("spot"), most photos first. Photos without a named place are
// left out.
func (s *Service) Places(level string, from, to time.Time, limit int) ([]PlaceCount, error) {
	photos, err := s.db.LibraryPhotos()
	if err != nil {
		return nil, err
	}
	places, err := s.index.Places()
	if err != nil {
		return nil, err
	}
	byLabel := map[string]*PlaceCount{}
	for _, p := range photos {
		at := photoTime(p)
		if (!from.IsZero() && at.Before(from)) || (!to.IsZero() && at.After(to)) {
			continue
		}
		key, ok := PlaceKey(p.Latitude, p.Longitude)
		if !ok {
			continue
		}
		place, ok := places[key]
		if !ok {
			continue
		}
		label := place.CityLabel()
		if level == "spot" {
			label = place.Label()
		}
		if label == "" {
			continue
		}
		c := byLabel[label]
		if c == nil {
			c = &PlaceCount{Label: label, First: at, Last: at}
			byLabel[label] = c
		}
		c.Count++
		if at.Before(c.First) {
			c.First = at
		}
		if at.After(c.Last) {
			c.Last = at
		}
	}
	out := make([]PlaceCount, 0, len(byLabel))
	for _, c := range byLabel {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Label < out[j].Label
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// PlaceIndex is every named position by place key (Index.Places). The
// timeline names its place keys through it when it reads them.
func (s *Service) PlaceIndex() (map[string]Place, error) {
	return s.index.Places()
}

// PlaceLabels names where each photo was taken: spot = Place.Label(), city = Place.CityLabel(); photos without a named place are absent.
func (s *Service) PlaceLabels(photos []*model.Photo) (spot, city map[string]string, err error) {
	places, err := s.index.Places()
	if err != nil {
		return nil, nil, err
	}
	spot, city = map[string]string{}, map[string]string{}
	for _, p := range photos {
		key, ok := PlaceKey(p.Latitude, p.Longitude)
		if !ok {
			continue
		}
		place, ok := places[key]
		if !ok {
			continue
		}
		if label := place.Label(); label != "" {
			spot[p.ID] = label
		}
		if label := place.CityLabel(); label != "" {
			city[p.ID] = label
		}
	}
	return spot, city, nil
}

// Album is an album as the tools list it.
type Album struct {
	database.LibraryAlbum
	ByAI bool
}

// Albums lists phone and RWC albums, marking those the AI made.
func (s *Service) Albums() ([]Album, error) {
	all, err := s.db.LibraryAlbums()
	if err != nil {
		return nil, err
	}
	mine, err := s.index.aiAlbums()
	if err != nil {
		return nil, err
	}
	out := make([]Album, 0, len(all))
	for _, a := range all {
		out = append(out, Album{LibraryAlbum: a, ByAI: !a.Phone && mine[a.ID]})
	}
	return out, nil
}

// Progress is one background job's progress.
type Progress struct {
	Done   int `json:"done"`
	Failed int `json:"failed"`
	Total  int `json:"total"`
}

// Status is the index's progress for the settings page.
type Status struct {
	OCR         Progress `json:"ocr"`
	Places      Progress `json:"places"`
	Transcripts Progress `json:"transcripts"`
}

func (s *Service) Status() (Status, error) {
	var st Status
	photos, err := s.db.LibraryPhotos()
	if err != nil {
		return st, err
	}
	st.OCR.Total = len(photos)
	if st.OCR.Done, st.OCR.Failed, err = s.index.AnalysisCounts(); err != nil {
		return st, err
	}
	keys := map[string]bool{}
	for _, p := range photos {
		if key, ok := PlaceKey(p.Latitude, p.Longitude); ok {
			keys[key] = true
		}
	}
	st.Places.Total = len(keys)
	if st.Places.Done, st.Places.Failed, err = s.index.PlaceCounts(); err != nil {
		return st, err
	}
	st.Transcripts.Done, st.Transcripts.Total, err = s.db.TranscriptProgress()
	return st, err
}

// TextHits is the photos whose recognized text or labels match keyword
// (Index.SearchText); a blank keyword matches none.
func (s *Service) TextHits(keyword string) (map[string]bool, error) {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return map[string]bool{}, nil
	}
	return s.index.SearchText(keyword)
}

// PhotoText is the photo's recognized text and, when it has labels, a last
// line "标签：<id>, <id>"; ok false when the photo was not read.
func (s *Service) PhotoText(photoID string) (text string, ok bool, err error) {
	a, read, err := s.index.Analysis(photoID)
	if err != nil || !read {
		return "", false, err
	}
	text = a.Text
	if len(a.Labels) > 0 {
		ids := make([]string, 0, len(a.Labels))
		for _, l := range a.Labels {
			ids = append(ids, l.ID)
		}
		if text != "" {
			text += "\n"
		}
		text += "标签：" + strings.Join(ids, ", ")
	}
	return text, true, nil
}

var _ Library = (*database.DB)(nil)
