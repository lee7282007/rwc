package wechat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// LocalPort is the loopback-only port that serves the WeChat MCP endpoint and
// the desktop management endpoints. It is deliberately not the node's main
// port (18081), which the relay tunnel and P2P bridge reach on loopback; 18083
// is never forwarded, so decrypted chat history stays on this machine.
const LocalPort = 18083

// Report summarizes one sync pass.
type Report struct {
	ChangedDBs  int
	NewMessages int
	// RenumberedChats counts chats whose source numbering restarted (a
	// WeChat reinstall); Mismatches counts source rows skipped because our
	// row at their id is another message.
	RenumberedChats int
	Mismatches      int
	// PagesWritten is how many decrypted pages went to disk; Busy counts
	// databases WeChat was writing while they were read, left for next pass.
	PagesWritten int
	Busy         int
	Errors       []string
	// matched counts source rows found already stored under another id.
	matched   int
	LastRunAt time.Time
}

// Syncer copies changed WeChat databases, decrypts them, and folds new
// messages into the store. It never modifies the source databases.
type Syncer struct {
	store  *Store
	acct   *Account
	tmpDir string

	// keyFn returns the hex key for a source db by its db_storage-relative
	// path; decryptFn turns an encrypted source into a plaintext SQLite file.
	// Both are fields so tests can substitute them.
	keyFn func(relPath string) (string, error)
	// decryptFn, when set (tests), replaces the page mirror: it writes the
	// whole plaintext to outPath, which is removed after the pass.
	decryptFn func(srcAbs, key, outPath string) error

	// mirrorDir returns where the decrypted copies are kept between passes,
	// or "" when that disk is not there; then each pass decrypts into tmpDir
	// and removes it (see plainCopy).
	mirrorDir func() string
	pages     pageKeys

	mu   sync.Mutex
	last Report
	keys KeysStatus
}

// NewSyncer builds a Syncer that reads keys from the keychain and decrypts with
// the SQLCipher implementation in this package.
func NewSyncer(store *Store, acct *Account, tmpDir string) *Syncer {
	s := &Syncer{store: store, acct: acct, tmpDir: tmpDir}
	s.keyFn = func(relPath string) (string, error) {
		return LoadKey(acct.WxID, relPath)
	}
	return s
}

// SetMirrorDir sets where the decrypted copies are kept between passes (see
// mirror.go); dir returns "" while that disk is not there.
func (s *Syncer) SetMirrorDir(dir func() string) { s.mirrorDir = dir }

// defaultDecrypt copies the source to the temp dir (so a live WeChat can keep
// writing), verifies the key, and decrypts into outPath.
func defaultDecrypt(srcAbs, key, outPath string) error {
	tmpCopy := outPath + ".enc"
	if err := copyFile(srcAbs, tmpCopy); err != nil {
		return err
	}
	defer os.Remove(tmpCopy)
	if err := VerifyKey(tmpCopy, key); err != nil {
		return err
	}
	return DecryptDB(tmpCopy, key, outPath)
}

// Status returns the most recent sync report.
func (s *Syncer) Status() Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// Run syncs immediately and then on every tick until ctx is cancelled. Each
// pass is guarded against panics so a bad database can never take the node down.
func (s *Syncer) Run(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		s.safeSync(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Syncer) safeSync(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("wechat: sync panicked: %v", r)
		}
	}()
	if _, err := s.SyncOnce(ctx); err != nil {
		log.Printf("wechat: sync failed: %v", err)
	}
}

// SyncOnce runs one incremental pass: it detects changed source databases,
// decrypts them (contact and session first so names and chats resolve), and
// inserts new messages. A failure on one database is recorded and skipped; the
// rest still sync.
func (s *Syncer) SyncOnce(ctx context.Context) (Report, error) {
	report := Report{LastRunAt: time.Now()}
	backfillMediaHints, err := s.store.mediaHintBackfillPending()
	if err != nil {
		return report, err
	}

	dbs, err := ListDBs(s.acct)
	if err != nil {
		return report, err
	}
	// contact.db, then session.db, then message shards.
	sort.Slice(dbs, func(i, j int) bool { return dbRank(dbs[i].RelPath) < dbRank(dbs[j].RelPath) })

	if err := os.MkdirAll(s.tmpDir, 0700); err != nil {
		return report, err
	}

	backfillComplete := true
	var keys keyPass
	for _, ref := range dbs {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		stampTime, stampSize := ref.stamp()
		mtime, size, ok := s.store.GetDBState(ref.RelPath)
		if ok && mtime == stampTime && size == stampSize {
			continue // unchanged
		}
		report.ChangedDBs++

		if err := s.syncDB(ref, &report, backfillMediaHints); err != nil {
			if errors.Is(err, ErrSourceChanged) {
				report.Busy++
				backfillComplete = false
				continue // WeChat was writing it; the next pass reads it again
			}
			keys.record(err)
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", ref.RelPath, err))
			if strings.HasPrefix(ref.RelPath, "message/") {
				backfillComplete = false
			}
			continue // leave sync_state untouched so it retries next pass
		}
		if err := s.store.SetDBState(ref.RelPath, stampTime, stampSize); err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: record state: %v", ref.RelPath, err))
		}
	}
	if report.RenumberedChats > 0 || report.Mismatches > 0 || report.matched > 0 {
		// Counts only: no names, wxids or ids.
		log.Printf("wechat: sync pass: %d chats renumbered at source, %d messages already stored under another id, %d skipped as another message at their id",
			report.RenumberedChats, report.matched, report.Mismatches)
	}
	if backfillMediaHints && backfillComplete {
		if err := s.store.markMediaHintsBackfilled(); err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("media hint backfill: %v", err))
		}
	}
	// New messages may be the account's first of its own: look for its
	// sender id (a no-op once it is known).
	if report.NewMessages > 0 {
		if err := s.store.SetSelf(s.acct.WxID); err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("self account: %v", err))
		}
	}

	s.mu.Lock()
	s.last = report
	s.mu.Unlock()
	s.updateKeys(keys, report.LastRunAt)
	return report, nil
}

// syncDB decrypts one source database and folds its rows into the store.
func (s *Syncer) syncDB(ref DBRef, report *Report, backfillMediaHints bool) error {
	key, err := s.keyFn(ref.RelPath)
	if err != nil {
		return err
	}
	plain, done, err := s.plainCopy(ref, key, report)
	if err != nil {
		return err
	}
	defer done()

	switch {
	case ref.RelPath == "contact/contact.db":
		contacts, err := ReadContacts(plain)
		if err != nil {
			return err
		}
		return s.store.UpsertContacts(contacts)

	case ref.RelPath == "session/session.db":
		chats, err := ReadChats(plain)
		if err != nil {
			return err
		}
		s.resolveNames(chats)
		return s.store.UpsertChats(chats)

	default: // message shard
		chatIDs, err := ChatIDsIn(plain)
		if err != nil {
			return err
		}
		for _, id := range chatIDs {
			if err := s.syncChat(plain, id, report, backfillMediaHints); err != nil {
				return err
			}
		}
		return nil
	}
}

// plainCopy returns the decrypted database for ref, and what to call once it
// has been read. Normally that is the page mirror kept on the data disk,
// brought up to date; while that disk is away, a mirror made from scratch in
// tmpDir and removed after.
func (s *Syncer) plainCopy(ref DBRef, key string, report *Report) (string, func(), error) {
	if s.decryptFn != nil {
		plain := filepath.Join(s.tmpDir, mirrorName(ref.RelPath)+".plain")
		if err := s.decryptFn(ref.AbsPath, key, plain); err != nil {
			return "", nil, err
		}
		return plain, func() { os.Remove(plain) }, nil
	}
	dir, keep := "", false
	if s.mirrorDir != nil {
		dir = s.mirrorDir()
		keep = dir != ""
	}
	if !keep {
		dir = filepath.Join(s.tmpDir, "once")
	}
	plain, st, err := s.pages.mirrorDB(dir, ref.AbsPath, ref.RelPath, key)
	report.PagesWritten += st.Written
	done := func() {}
	if !keep {
		done = func() { RemoveMirror(dir, ref.RelPath) }
	}
	if err != nil {
		done()
		return "", nil, err
	}
	return plain, done, nil
}

// syncChat folds one chat's new source rows into the store, through the
// chat's mapping (ChatSource): it starts a new generation first when the
// source has renumbered the chat, reads the source rows past those already
// read (all of them for a media-hint backfill), stores them at their stored
// ids, and records the mapping in the same transaction.
func (s *Syncer) syncChat(plain, chatID string, report *Report, backfillMediaHints bool) error {
	src, recorded, err := s.store.chatSource(chatID)
	if err != nil {
		return err
	}
	loaded := src
	if src.AnchorSourceLocalID > 0 {
		probe, err := probeSource(plain, chatID, src.AnchorSourceLocalID)
		if err != nil {
			return err
		}
		stored := func(localID int64) (string, int64, bool, error) { return s.store.storedMessage(chatID, localID) }
		renumber, err := renumbered(src, probe, stored)
		if err != nil {
			return err
		}
		if renumber {
			if src, err = s.store.newGeneration(src); err != nil {
				return err
			}
			kept, err := s.store.chatMessageCount(chatID)
			if err != nil {
				return err
			}
			// Counts only: no names, wxids or ids.
			log.Printf("wechat: chat renumbered at source (gen %d); %d stored messages kept as they are", src.Gen, kept)
			report.RenumberedChats++
		}
	}
	after := src.LastSourceLocalID
	if backfillMediaHints {
		after = 0
	}
	msgs, err := ReadMessages(plain, chatID, after)
	if err != nil {
		return err
	}
	next := src.advanced(msgs)
	if len(msgs) == 0 && recorded && next == loaded {
		return nil // nothing read, nothing to record
	}
	res, err := s.store.insertMessages(next.stored(msgs), &next)
	if err != nil {
		return err
	}
	report.NewMessages += res.Inserted
	report.Mismatches += res.Mismatches
	report.matched += res.Deduped
	return nil
}

// resolveNames fills each chat's display name from a stored contact's remark or
// nick, falling back to the wxid.
func (s *Syncer) resolveNames(chats []Chat) {
	for i := range chats {
		matches, err := s.store.FindContact(chats[i].ID)
		if err != nil {
			continue
		}
		for _, c := range matches {
			if c.WxID != chats[i].ID {
				continue
			}
			if c.Remark != "" {
				chats[i].DisplayName = c.Remark
			} else if c.Nick != "" {
				chats[i].DisplayName = c.Nick
			}
		}
	}
}

// dbRank orders databases so contacts load before sessions before messages.
func dbRank(rel string) int {
	switch rel {
	case "contact/contact.db":
		return 0
	case "session/session.db":
		return 1
	default:
		return 2
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
