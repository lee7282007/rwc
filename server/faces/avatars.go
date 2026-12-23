package faces

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/faces/grouping"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/vision"
)

// Contact avatars (contract §6.10.6, D30): the AvatarWorker embeds the phone
// contacts' avatars with the photos' engine, and Detail suggests a contact
// ("可能是：某某") whose avatar looks like the person shown. A suggestion is
// never linked by itself; the user taps 对上.
const (
	avatarBatch = 20               // avatars per engine run
	AvatarIdle  = 30 * time.Minute // wait between passes (startFaces)
	avatarRetry = 24 * time.Hour   // a failed avatar is tried again after this
)

// avatar_faces statuses.
const (
	avatarStatusFace   = "face"
	avatarStatusNoFace = "noface"
	avatarStatusFailed = "failed"
)

// avatarSuggestMax is how many "可能是" suggestions a Detail shows.
const avatarSuggestMax = 3

// AvatarFace is one contact avatar's row in avatar_faces.
type AvatarFace struct {
	ContactID                     int64
	Fingerprint, Pipeline, Status string    // status "face" | "noface" | "failed"
	Vec                           []float32 // unit; status "face" only
	AnalyzedAt                    int64
}

// AvatarFaces returns every avatar_faces row, by contact id. A "face" row
// whose embedding does not decode to EmbeddingDim values has Vec nil.
func (x *Index) AvatarFaces() ([]AvatarFace, error) {
	rows, err := x.db.Query(`SELECT contact_id, fingerprint, pipeline, status, embedding, analyzed_at
		FROM avatar_faces ORDER BY contact_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AvatarFace{}
	for rows.Next() {
		var a AvatarFace
		var blob []byte
		if err := rows.Scan(&a.ContactID, &a.Fingerprint, &a.Pipeline, &a.Status, &blob, &a.AnalyzedAt); err != nil {
			return nil, err
		}
		if a.Status == avatarStatusFace {
			if v, err := vision.DecodeHalf(blob); err == nil && len(v) == EmbeddingDim && vision.Normalize(v) > 0 {
				a.Vec = v
			}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SaveAvatarFace upserts a's row. The embedding is half-encoded like
// faces.embedding, and stored for status "face" only.
func (x *Index) SaveAvatarFace(a AvatarFace) error {
	var blob any // nil binds NULL
	if a.Status == avatarStatusFace && len(a.Vec) > 0 {
		blob = vision.EncodeHalf(a.Vec)
	}
	if _, err := x.db.Exec(`INSERT INTO avatar_faces (contact_id, fingerprint, pipeline, status, embedding, analyzed_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(contact_id) DO UPDATE SET fingerprint = excluded.fingerprint, pipeline = excluded.pipeline,
			status = excluded.status, embedding = excluded.embedding, analyzed_at = excluded.analyzed_at`,
		a.ContactID, a.Fingerprint, a.Pipeline, a.Status, blob, a.AnalyzedAt); err != nil {
		return err
	}
	x.gen.Add(1)
	return nil
}

// ForgetAvatars deletes the rows of contacts not in live (deleted, or no
// longer with an avatar): the ids are read and the rows closed first, then
// one tx of per-id deletes.
func (x *Index) ForgetAvatars(live map[int64]bool) error {
	rows, err := x.db.Query(`SELECT contact_id FROM avatar_faces`)
	if err != nil {
		return err
	}
	var gone []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if !live[id] {
			gone = append(gone, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(gone) == 0 {
		return nil
	}
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`DELETE FROM avatar_faces WHERE contact_id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range gone {
		if _, err := stmt.Exec(id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	x.gen.Add(1)
	return nil
}

// AvatarWorker embeds the owner's phone-contact avatars in the background.
type AvatarWorker struct {
	index  *Index
	users  UserStore
	engine Engine
	owner  string
	tmpDir string
	now    func() time.Time // tests set it

	mu      sync.Mutex
	stopped bool
	cancel  context.CancelFunc // the running Run's; nil before Run
	done    chan struct{}      // closed when that Run has returned
}

// NewAvatarWorker makes the worker. tmpDir (<StateDir>/faces-tmp, created
// 0700 and emptied by startFaces) holds each avatar while the engine reads it.
func NewAvatarWorker(index *Index, users UserStore, engine Engine, owner, tmpDir string) *AvatarWorker {
	return &AvatarWorker{index: index, users: users, engine: engine, owner: owner, tmpDir: tmpDir, now: time.Now}
}

// avatarJob is one avatar handed to the engine.
type avatarJob struct {
	id          int64
	fingerprint string
	path        string
}

// RunOnce embeds up to avatarBatch avatars that are new, changed (another
// fingerprint), from another pipeline, or failed more than avatarRetry ago,
// after dropping the rows of contacts that are gone. It returns how many rows
// it wrote. Each avatar goes to the engine as <tmpDir>/ct<id> (0600), removed
// afterwards. A whole-run engine failure is retried one avatar at a time; an
// avatar that still fails is stored "failed". When ctx ends nothing is stored.
func (a *AvatarWorker) RunOnce(ctx context.Context) (int, error) {
	avatars, err := a.users.ContactAvatars(a.owner)
	if err != nil {
		return 0, err
	}
	live := make(map[int64]bool, len(avatars))
	for _, c := range avatars {
		live[c.ID] = true
	}
	if err := a.index.ForgetAvatars(live); err != nil {
		return 0, err
	}
	rows, err := a.index.AvatarFaces()
	if err != nil {
		return 0, err
	}
	have := make(map[int64]AvatarFace, len(rows))
	for _, r := range rows {
		have[r.ContactID] = r
	}
	info := a.engine.Info()
	pipeline := info.Pipeline()
	now := a.now()
	var todo []personal.ContactAvatar
	for _, c := range avatars {
		r, ok := have[c.ID]
		if ok && r.Fingerprint == c.Fingerprint && r.Pipeline == pipeline &&
			(r.Status != avatarStatusFailed || now.Sub(time.Unix(r.AnalyzedAt, 0)) < avatarRetry) {
			continue
		}
		todo = append(todo, c)
		if len(todo) == avatarBatch {
			break
		}
	}
	if len(todo) == 0 {
		return 0, nil
	}
	if err := os.MkdirAll(a.tmpDir, 0o700); err != nil {
		return 0, avatarFileError(err)
	}
	jobs := make([]avatarJob, len(todo))
	paths := make([]string, len(todo))
	for i, c := range todo {
		paths[i] = filepath.Join(a.tmpDir, "ct"+strconv.FormatInt(c.ID, 10))
		jobs[i] = avatarJob{id: c.ID, fingerprint: c.Fingerprint, path: paths[i]}
	}
	defer func() {
		for _, p := range paths {
			os.Remove(p)
		}
	}()
	for i, c := range todo {
		os.Remove(paths[i]) // a leftover keeps its old mode; start afresh
		if err := os.WriteFile(paths[i], c.Avatar, 0o600); err != nil {
			return 0, avatarFileError(err)
		}
	}
	found, err := a.detect(ctx, paths, faceRunTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		found = map[string]ImageFaces{}
		for _, p := range paths {
			one, err := a.detect(ctx, []string{p}, faceRetryTimeout)
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			if err == nil {
				if r, ok := one[p]; ok {
					found[p] = r
				}
			}
		}
	}
	p, ok := grouping.ParamsFor(info.Model)
	if !ok {
		p = grouping.ParamsAuraFaceV1
	}
	saved := 0
	for _, j := range jobs {
		row := AvatarFace{ContactID: j.id, Fingerprint: j.fingerprint, Pipeline: pipeline, AnalyzedAt: now.Unix()}
		switch r, ok := found[j.path]; {
		case !ok || !r.OK:
			row.Status = avatarStatusFailed
		default:
			row.Vec = largestAvatarFace(r, p.MinWidthPx)
			row.Status = avatarStatusNoFace
			if row.Vec != nil {
				row.Status = avatarStatusFace
			}
		}
		if err := a.index.SaveAvatarFace(row); err != nil {
			return saved, err
		}
		saved++
	}
	return saved, nil
}

// detect runs the engine on paths with a deadline.
func (a *AvatarWorker) detect(ctx context.Context, paths []string, timeout time.Duration) (map[string]ImageFaces, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return a.engine.Detect(ctx, paths)
}

// largestAvatarFace is the embedding of r's widest face that has one and is
// at least minWidth pixels wide (box clamped to the image); nil when none.
func largestAvatarFace(r ImageFaces, minWidth float64) []float32 {
	var best []float32
	bestWidth := 0.0
	for _, f := range r.Faces {
		if len(f.Embedding) != EmbeddingDim {
			continue
		}
		box, ok := f.Box.Clamp()
		if !ok {
			continue
		}
		if w := box.W * float64(r.Width); w >= minWidth && w > bestWidth {
			best, bestWidth = f.Embedding, w
		}
	}
	return append([]float32(nil), best...)
}

// avatarFileError drops the file name from a temp-file error: a log line
// never carries a path.
func avatarFileError(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("faces: avatar temp file: %s: %w", pe.Op, pe.Err)
	}
	return fmt.Errorf("faces: avatar temp file: %w", err)
}

// Run embeds avatars until ctx ends or Stop. Before each pass it reads
// photoBacklog (nil = none): above 0 it waits idle instead, so photos go
// first; else it runs a pass, and the next one at once while passes find
// work. startFaces passes Worker.Backlog, which stays 0 until the photo
// worker's first pass has returned, so at node start the avatar passes can
// overlap that first photo pass. Nil-safe; it returns at once after Stop.
func (a *AvatarWorker) Run(ctx context.Context, idle time.Duration, photoBacklog func() int) {
	if a == nil {
		return
	}
	a.mu.Lock()
	if a.stopped || a.done != nil {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	a.cancel, a.done = cancel, done
	a.mu.Unlock()
	defer close(done)
	defer cancel()
	for ctx.Err() == nil {
		if photoBacklog == nil || photoBacklog() == 0 {
			n, err := a.RunOnce(ctx)
			if err != nil && ctx.Err() == nil {
				log.Printf("faces: contact avatars: %v", err)
			}
			if err == nil && n > 0 {
				continue
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(idle):
		}
	}
}

// Stop cancels a run in flight and returns once Run has returned. Run never
// starts again. Safe on nil and when Run never started.
func (a *AvatarWorker) Stop() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.stopped = true
	cancel, done := a.cancel, a.done
	a.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// avatarSuggestions is Detail's "可能是：某某" (contract §6.10.6): up to
// avatarSuggestMax phone contacts, best score first, whose avatar's best
// identity (Grouper.ScoreVec) is d's, with a score of at least AvatarLink and
// a margin of AvatarMargin over the runner-up. Each is the contact's kind, ref
// and display name, without a subtitle. None when d already has an effective
// phone-contact link; a contact linked to any person is never suggested. A
// read error is logged and gives none: it must not cost the desktop the
// whole Detail. people.go's Detail calls it.
func (s *Service) avatarSuggestions(owner string, d Detail) []LinkJSON {
	out := []LinkJSON{}
	users, grouper, index := s.c.Users, s.c.Grouper, s.c.Index
	if users == nil || grouper == nil || index == nil {
		return out
	}
	for _, l := range d.Links {
		if l.Kind == personal.LinkPhoneContact {
			return out
		}
	}
	p, ok := grouping.ParamsFor(s.c.Info.Model)
	if !ok {
		return out
	}
	avatars, err := index.AvatarFaces()
	if err != nil {
		log.Printf("faces: avatar suggestions: %v", err)
		return out
	}
	links, err := users.PeopleLinks(owner)
	if err != nil {
		log.Printf("faces: avatar suggestions: %v", err)
		return out
	}
	linked := map[string]bool{}
	for _, l := range links {
		if l.Kind == personal.LinkPhoneContact {
			linked[l.Ref] = true
		}
	}
	type match struct {
		id    int64
		score float64
	}
	var found []match
	pipeline := s.c.Info.Pipeline()
	for _, a := range avatars {
		if a.Status != avatarStatusFace || a.Vec == nil || a.Pipeline != pipeline || linked[strconv.FormatInt(a.ContactID, 10)] {
			continue
		}
		key, s1, s2 := grouper.ScoreVec(a.Vec)
		if key != "" && key == d.Key && s1 >= p.AvatarLink && s1-s2 >= p.AvatarMargin {
			found = append(found, match{id: a.ContactID, score: s1})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].score != found[j].score {
			return found[i].score > found[j].score
		}
		return found[i].id < found[j].id
	})
	for _, m := range found {
		if len(out) == avatarSuggestMax {
			break
		}
		c, err := users.GetContact(owner, m.id)
		if err != nil {
			log.Printf("faces: avatar suggestions: %v", err)
			return out
		}
		if c == nil || !c.DeletedAt.IsZero() {
			continue
		}
		out = append(out, LinkJSON{Kind: personal.LinkPhoneContact, Ref: strconv.FormatInt(c.ID, 10), Name: c.DisplayName})
	}
	return out
}
