package burst

import (
	"log"
	"os"
	"sync"
	"time"

	"github.com/disintegration/imaging"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
)

// Indexer keeps the node's burst grouping current.
//
// Signatures come from the 64px "tiny" thumbnail, so they cost a JPEG decode
// of a few kilobytes each: a library of twenty thousand takes a minute or two
// on first run and nothing after. Grouping is rebuilt whole, debounced, since
// it is a single pass per device.
type Indexer struct {
	db    *database.DB
	store *storage.Storage

	mu       sync.Mutex
	timer    *time.Timer
	regroupC chan struct{}

	// RegroupDelay is how long after the last new signature the grouping is
	// rebuilt; a backup session's uploads share one rebuild.
	RegroupDelay time.Duration
}

func NewIndexer(db *database.DB, store *storage.Storage) *Indexer {
	return &Indexer{db: db, store: store, RegroupDelay: 10 * time.Second}
}

// SignatureFromThumb computes a photo's signature from its tiny thumbnail on
// disk.
func (ix *Indexer) SignatureFromThumb(photoID string) (Signature, error) {
	f, err := os.Open(ix.store.ThumbnailPath(photoID, "tiny"))
	if err != nil {
		return Signature{}, err
	}
	defer f.Close()
	img, err := imaging.Decode(f)
	if err != nil {
		return Signature{}, err
	}
	return SignatureOf(img), nil
}

// Backfill signs every still that has a thumbnail but no signature, then
// regroups. Safe to run at every start: with nothing to sign it only
// regroups, which keeps the grouping honest after deletions.
func (ix *Indexer) Backfill() {
	photos, err := ix.db.ListImagesWithoutSignature()
	if err != nil {
		log.Printf("burst backfill: list failed: %v", err)
		return
	}
	if len(photos) > 0 {
		log.Printf("burst backfill: %d photo(s) to sign", len(photos))
	}
	batch := make([]database.PhotoSignature, 0, 200)
	signed, failed := 0, 0
	flush := func() {
		if err := ix.db.SaveSignatures(batch); err != nil {
			log.Printf("burst backfill: save failed: %v", err)
		}
		batch = batch[:0]
	}
	for _, p := range photos {
		sig, err := ix.SignatureFromThumb(p.ID)
		if err != nil {
			failed++
			continue
		}
		batch = append(batch, database.PhotoSignature{PhotoID: p.ID, Hash: sig.Hash, Sharpness: sig.Sharpness})
		signed++
		if len(batch) == cap(batch) {
			flush()
		}
	}
	flush()
	if signed > 0 || failed > 0 {
		log.Printf("burst backfill: signed %d, unreadable %d", signed, failed)
	}
	if err := ix.Regroup(); err != nil {
		log.Printf("burst regroup: %v", err)
	}
}

// Enqueue signs one newly thumbnailed photo and schedules a regroup.
func (ix *Indexer) Enqueue(photoID string) {
	sig, err := ix.SignatureFromThumb(photoID)
	if err != nil {
		log.Printf("burst: sign %s: %v", photoID, err)
		return
	}
	if err := ix.db.SaveSignatures([]database.PhotoSignature{{PhotoID: photoID, Hash: sig.Hash, Sharpness: sig.Sharpness}}); err != nil {
		log.Printf("burst: save %s: %v", photoID, err)
		return
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.timer != nil {
		ix.timer.Stop()
	}
	ix.timer = time.AfterFunc(ix.RegroupDelay, func() {
		if err := ix.Regroup(); err != nil {
			log.Printf("burst regroup: %v", err)
		}
	})
}

// Regroup rebuilds burst_members from every stored signature, one device at
// a time so two people photographing the same scene are never merged.
func (ix *Indexer) Regroup() error {
	rows, err := ix.db.ListSignatures()
	if err != nil {
		return err
	}
	byDevice := map[string][]Candidate{}
	for _, r := range rows {
		byDevice[r.DeviceID] = append(byDevice[r.DeviceID], Candidate{
			ID: r.PhotoID, TakenAt: r.TakenAt,
			Signature: Signature{Hash: r.Hash, Sharpness: r.Sharpness},
		})
	}
	members := map[string]string{}
	groups := 0
	for _, cands := range byDevice {
		for _, g := range GroupPhotos(cands, DefaultMaxGap, DefaultMaxDistance) {
			groups++
			for _, m := range g.Members {
				members[m.ID] = g.Representative
			}
		}
	}
	if err := ix.db.ReplaceBurstMembers(members); err != nil {
		return err
	}
	log.Printf("burst: %d group(s) covering %d photo(s)", groups, len(members))
	return nil
}
