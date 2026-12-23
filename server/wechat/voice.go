package wechat

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// VoiceExportReport contains aggregate-only results from one media database.
// Individual source identifiers and message content never leave the process.
type VoiceExportReport struct {
	Exported, Reused, Unmatched, Invalid int
}

// VoiceStatus describes the voice export run in flight, or else the latest
// one. Its counts are summed over the media shards exported in that run, so
// far; Skipped counts the shards left alone, because nothing in them could
// match anew or because they were read less than voiceMinInterval ago.
// Waiting counts, over every shard seen, the voice rows that had no voice
// message when their shard was last exported: they are retried once new
// voice messages arrive.
type VoiceStatus struct {
	VoiceExportReport
	Running   bool
	MediaDBs  int // media shards seen
	Skipped   int
	Waiting   int
	Errors    []string
	LastRunAt time.Time // when the run started
	// While a run is in flight: what it is doing ("decrypt", "scan",
	// "write"), in which shard, and how many of that shard's voice rows it
	// has settled out of how many. Empty once the run ends.
	Phase               string
	Shard               string
	RowsDone, RowsTotal int
	// LastCompleted is the latest run that went through every shard. It is
	// kept while the next run is in flight, and when a run stops early
	// (no media volume), so neither hides what that run did and why.
	LastCompleted VoiceRunSummary
}

// VoiceRunSummary is what a finished voice export run did.
type VoiceRunSummary struct {
	VoiceExportReport
	MediaDBs, Skipped, Waiting int
	Errors                     []string
	StartedAt, FinishedAt      time.Time
}

const (
	voicePhaseDecrypt = "decrypt"
	voicePhaseScan    = "scan"
	voicePhaseWrite   = "write"
)

const (
	// A shard is read again at most this often while it keeps changing:
	// each read copies and decrypts all of it (hundreds of MB) onto the
	// local disk.
	defaultVoiceMinInterval = 20 * time.Minute
	// Exported voices are recorded, and linked to their messages, this many
	// at a time: one store transaction per batch instead of several store
	// calls per voice, and voices become playable during a long shard.
	defaultVoiceBatch = 200
	// Free local disk a shard export leaves at the least, beyond the
	// plaintext and the decrypt hook's staged copy.
	voiceDiskHeadroom = 5 << 30
)

var (
	silkV3Header = []byte("#!SILK_V3")

	errNoVoiceTempDir = errors.New("wechat: voice export has no local temp folder")
	errVoiceDiskLow   = errors.New("not enough local disk space for voice export")
)

// voiceAttempt is when a shard was last read (copied and decrypted) and how
// that ended.
type voiceAttempt struct {
	at  time.Time
	err string
}

// SetVoiceTempDir sets the local folder for the short-lived plaintext copies
// of the media shards; ExportVoiceOnce refuses to run without one. It must be
// on the node's own disk (the state dir), never on the media volume, which is
// removable and mirrored to the secondary backup, and it must be used by
// nothing else: every run removes it whole before it starts.
func (m *MediaImporter) SetVoiceTempDir(dir string) {
	m.voiceMu.Lock()
	defer m.voiceMu.Unlock()
	m.voiceTmp = dir
}

// ExportVoiceOnce exports voice audio from every one of WeChat's encrypted
// media_N.db shards, which the text-sync database list leaves out. Run calls
// it on its own ticker, apart from the media passes; runs are serialized.
// Each shard's short-lived encrypted and plain copies live in a folder of
// their own in the local voice temp folder, removed as soon as that shard is
// done, whatever the outcome; plaintext a killed run left behind is removed
// when the next run starts. A failure on one shard is recorded and the rest
// are still exported. The run stops as soon as ctx is cancelled, keeping what
// it exported so far. Its progress is published as it goes (VoiceStatus).
func (m *MediaImporter) ExportVoiceOnce(ctx context.Context) (status VoiceStatus, err error) {
	m.voiceMu.Lock()
	defer m.voiceMu.Unlock()
	status = VoiceStatus{Running: true, LastRunAt: time.Now()}
	m.publishVoice(status)
	defer func() {
		if err != nil && ctx.Err() == nil {
			status.Errors = append(status.Errors, err.Error())
		}
		status.Running = false
		status.Phase, status.Shard, status.RowsDone, status.RowsTotal = "", "", 0, 0
		m.finishVoice(status, err == nil)
	}()
	if m.voiceTmp != "" {
		// Runs are serialized and nothing else uses the folder.
		if err := os.RemoveAll(m.voiceTmp); err != nil {
			return status, err
		}
	}
	shards, err := listMediaDBs(m.acct)
	if err != nil {
		return status, err
	}
	status.MediaDBs = len(shards)
	m.publishVoice(status)
	if st, statErr := os.Stat(m.dataDir); statErr != nil || !st.IsDir() {
		return status, ErrMediaVolumeUnavailable
	}
	if err := m.sweepLegacyVoiceTmp(); err != nil {
		status.Errors = append(status.Errors, "old voice temp folder: "+err.Error())
	}
	if m.voiceTmp == "" {
		return status, errNoVoiceTempDir
	}
	if _, err := m.store.LinkStoredVoiceExports(); err != nil {
		return status, err
	}
	// Taken before any shard reads the hints, so a voice message that arrives
	// during this run changes the mark and the next run looks again.
	mark, err := m.store.voiceHintMark()
	if err != nil {
		return status, err
	}
	for _, shard := range shards {
		if err := ctx.Err(); err != nil {
			return status, err
		}
		if err := m.exportVoiceShard(ctx, shard, mark, &status); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return status, ctxErr
			}
			status.Errors = append(status.Errors, shard.RelPath+": "+err.Error())
		}
	}
	return status, nil
}

// sweepLegacyVoiceTmp removes, once per process, the media volume's
// wechat-media/.voice-tmp, where older nodes put the plaintext copies and
// where a killed run left them.
func (m *MediaImporter) sweepLegacyVoiceTmp() error {
	if m.voiceLegacySwept {
		return nil
	}
	if err := os.RemoveAll(filepath.Join(m.dataDir, "wechat-media", ".voice-tmp")); err != nil {
		return err
	}
	m.voiceLegacySwept = true
	return nil
}

// exportVoiceShard exports one media shard, through the same per-database key
// and decrypt hooks as text sync, unless its checkpoint (the sync_state row
// under its relPath) shows nothing in it could match anew, or it was read
// less than voiceMinInterval ago. mark is the voice-hint watermark taken at
// the start of the run.
func (m *MediaImporter) exportVoiceShard(ctx context.Context, shard DBRef, mark string, status *VoiceStatus) (err error) {
	prior, found, err := m.store.voiceShardCheckpoint(shard.RelPath)
	if err != nil {
		return err
	}
	if found && prior.covers(shard, mark) {
		status.Skipped++
		status.Waiting += prior.Unmatched
		return nil
	}
	if last, ok := m.voiceAttempts[shard.RelPath]; ok && time.Since(last.at) < m.voiceMinInterval {
		status.Skipped++
		if found {
			status.Waiting += prior.Unmatched
		}
		if last.err != "" {
			return fmt.Errorf("%s (tried at %s, trying again after %s)", last.err,
				last.at.Format("15:04"), last.at.Add(m.voiceMinInterval).Format("15:04"))
		}
		return nil
	}
	if err := os.MkdirAll(m.voiceTmp, 0700); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(m.voiceTmp, "shard-*")
	if err != nil {
		return err
	}
	// The plaintext, the decrypt hook's staged copy and any SQLite sidecar
	// all go with the folder.
	defer os.RemoveAll(scratch)
	free, err := m.voiceFreeSpace(scratch)
	if err != nil {
		return err
	}
	if need := 2*uint64(max(shard.Size, 0)) + voiceDiskHeadroom; free < need {
		return fmt.Errorf("%w (%d MB free, %d MB needed)", errVoiceDiskLow, free>>20, need>>20)
	}
	key, err := m.voiceKey(shard.RelPath)
	if err != nil {
		return err
	}
	base := *status
	progress := func(phase string, rep VoiceExportReport, done, total int) {
		cur := base
		cur.Phase, cur.Shard, cur.RowsDone, cur.RowsTotal = phase, shard.RelPath, done, total
		cur.Exported += rep.Exported
		cur.Reused += rep.Reused
		cur.Unmatched += rep.Unmatched
		cur.Invalid += rep.Invalid
		m.publishVoice(cur)
	}
	progress(voicePhaseDecrypt, VoiceExportReport{}, 0, 0)
	started := time.Now()
	defer func() {
		if ctx.Err() != nil {
			return // stopping: the next run reads this shard at once
		}
		attempt := voiceAttempt{at: started}
		if err != nil {
			attempt.err = err.Error()
		}
		if m.voiceAttempts == nil {
			m.voiceAttempts = map[string]voiceAttempt{}
		}
		m.voiceAttempts[shard.RelPath] = attempt
	}()
	plainPath := filepath.Join(scratch, "plain.db")
	if err := m.voiceDecrypt(shard.AbsPath, key, plainPath); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	report, err := m.exportVoiceRecords(ctx, plainPath, progress)
	status.Exported += report.Exported
	status.Reused += report.Reused
	status.Unmatched += report.Unmatched
	status.Invalid += report.Invalid
	if err != nil {
		return err
	}
	status.Waiting += report.Unmatched
	return m.store.setVoiceShardCheckpoint(shard.RelPath, voiceShardCheckpoint{
		MTime: shard.ModTime.Unix(), Size: shard.Size, HintMark: mark, Unmatched: report.Unmatched,
	})
}

// covers reports whether exporting shard again could find nothing new: the
// shard is as it was, and either every row matched last time or no voice
// message has arrived since. A checkpoint without a watermark never covers.
func (c voiceShardCheckpoint) covers(shard DBRef, mark string) bool {
	if c.HintMark == "" || c.MTime != shard.ModTime.Unix() || c.Size != shard.Size {
		return false
	}
	return c.Unmatched == 0 || c.HintMark == mark
}

// voiceProgressFunc receives a shard's progress: its phase, its counts so
// far, and how many of its voice rows are settled out of how many.
type voiceProgressFunc func(phase string, report VoiceExportReport, done, total int)

// pendingVoice is a voice row whose audio must be read and written.
type pendingVoice struct {
	rowid    int64
	serverID string
}

// exportVoiceRecords reads a decrypted WeChat media database and exports only
// voice records whose server ID exactly matches an existing voice message.
// It never writes to the supplied SQLite file, nor creates anything beside
// it.
//
// It reads in two passes. The first reads each row's server ID and audio
// size only. A row exported before, whose file is on the media volume at that
// size, is settled there: no audio read, no file write, no store write. That
// is what lets an interrupted shard resume, and a shard read again for a new
// voice message cost only its new rows. The second pass reads, writes and
// records the remaining matched rows, in batches, stopping as soon as ctx is
// cancelled; what it wrote by then is recorded. progress may be nil.
func (m *MediaImporter) exportVoiceRecords(ctx context.Context, plainDB string, progress voiceProgressFunc) (report VoiceExportReport, err error) {
	if progress == nil {
		progress = func(string, VoiceExportReport, int, int) {}
	}
	hints, err := m.store.VoiceHintsByServerID()
	if err != nil {
		return report, err
	}
	exports, err := m.store.voiceExportsByServerID()
	if err != nil {
		return report, err
	}
	assets, err := m.store.voiceAssets()
	if err != nil {
		return report, err
	}
	db, err := openPlainImmutable(plainDB)
	if err != nil {
		return report, err
	}
	defer db.Close()

	pending, done, total, err := m.scanVoiceRows(ctx, db, hints, exports, assets, &report, progress)
	if err != nil {
		return report, err
	}
	progress(voicePhaseWrite, report, done, total)
	if len(pending) == 0 {
		return report, nil
	}
	read, err := db.PrepareContext(ctx, `SELECT voice_data FROM VoiceInfo WHERE rowid=?`)
	if err != nil {
		return report, err
	}
	defer read.Close()
	var batch []voiceExportRow
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := m.store.recordVoiceExports(batch); err != nil {
			return err
		}
		batch = batch[:0]
		_, err := m.store.LinkStoredVoiceExports()
		return err
	}
	defer func() {
		if flushErr := flush(); err == nil {
			err = flushErr
		}
	}()
	for _, row := range pending {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		var payload []byte
		if err := read.QueryRowContext(ctx, row.rowid).Scan(&payload); err != nil {
			return report, err
		}
		if !isWeChatSilk(payload) {
			report.Invalid++
		} else {
			sha := sha256HexBytes(payload)
			rel := voiceRelPath(sha)
			known, found := assets[sha]
			// Equal content stored under another path is written again: a
			// voice export must keep a voice-typed path for the MCP/media
			// layer.
			found = found && known.RelPath == rel
			if err := m.writeVoiceFile(rel, payload, found && known.Size == int64(len(payload))); err != nil {
				return report, err
			}
			asset := MediaAsset{SHA256: sha, RelPath: rel, MIME: "audio/x-silk", Kind: "voice", Size: int64(len(payload))}
			assets[sha] = asset
			exports[row.serverID] = sha
			batch = append(batch, voiceExportRow{ServerID: row.serverID, Asset: asset})
			if found {
				report.Reused++
			} else {
				report.Exported++
			}
			if len(batch) >= m.voiceBatch {
				if err := flush(); err != nil {
					return report, err
				}
			}
		}
		done++
		progress(voicePhaseWrite, report, done, total)
	}
	return report, nil
}

// scanVoiceRows is exportVoiceRecords' first pass. It counts the rows with
// audio (total), settles the unmatched ones and the ones already exported
// (done), and returns the matched rows left to read.
func (m *MediaImporter) scanVoiceRows(ctx context.Context, db *sql.DB, hints map[string][]StoredMediaHint,
	exports map[string]string, assets map[string]MediaAsset, report *VoiceExportReport, progress voiceProgressFunc,
) (pending []pendingVoice, done, total int, err error) {
	// length() of a blob reads the record header only, not the audio. A row
	// without audio (NULL) has no length and is not a voice row.
	progress(voicePhaseScan, *report, 0, 0)
	rows, err := db.QueryContext(ctx, `SELECT rowid, CAST(svr_id AS TEXT), length(voice_data) FROM VoiceInfo`)
	if err != nil {
		return nil, 0, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, done, total, err
		}
		var rowid int64
		var serverID sql.NullString
		var size sql.NullInt64
		if err := rows.Scan(&rowid, &serverID, &size); err != nil {
			return nil, done, total, err
		}
		if !size.Valid {
			continue
		}
		total++
		id := strings.TrimSpace(serverID.String)
		switch {
		case len(hints[id]) == 0:
			report.Unmatched++
			done++
		case m.voiceExported(exports[id], size.Int64, assets):
			report.Reused++
			done++
		default:
			pending = append(pending, pendingVoice{rowid: rowid, serverID: id})
		}
		if total%1000 == 0 {
			progress(voicePhaseScan, *report, done, total)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, done, total, err
	}
	return pending, done, total, nil
}

// voiceExported reports whether sha, the voice a server ID was exported as,
// is a voice asset of the given size whose file is on the media volume.
func (m *MediaImporter) voiceExported(sha string, size int64, assets map[string]MediaAsset) bool {
	if sha == "" {
		return false
	}
	asset, ok := assets[sha]
	if !ok || asset.RelPath != voiceRelPath(sha) || asset.Size != size {
		return false
	}
	st, err := os.Stat(filepath.Join(m.dataDir, "wechat-media", asset.RelPath))
	return err == nil && st.Size() == size
}

// writeVoiceFile puts a voice's audio on the managed external volume, under
// the same content-addressed convention as imported files. known says the
// store already has this voice at this path and size: then a file of that
// size is left as it is. Otherwise the file is written without looking for
// it first; on the drive a lookup that misses costs about as much as the
// write, and a file of equal content is replaced by the same bytes.
func (m *MediaImporter) writeVoiceFile(rel string, data []byte, known bool) error {
	dest := filepath.Join(m.dataDir, "wechat-media", rel)
	if known {
		st, err := os.Stat(dest)
		if err == nil && st.Size() == int64(len(data)) {
			return nil
		}
		if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return m.voiceWrite(dest, data)
}

// voiceRelPath is where a voice with this SHA-256 lives under wechat-media.
func voiceRelPath(sha string) string {
	return filepath.Join(sha[:2], sha+".silk")
}

// openPlainImmutable opens a decrypted database copy, which nothing else
// writes, truly read-only. It passes a "file:" URI, so the driver hands
// mode=ro on to SQLite instead of dropping it (for a plain path it strips
// the query and opens the file read-write), and immutable=1, so SQLite takes
// no locks and creates no -wal or -shm beside the copy, though its header
// says WAL.
func openPlainImmutable(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed // a Windows drive path
	}
	return sql.Open("sqlite", "file:"+(&url.URL{Path: slashed}).EscapedPath()+"?mode=ro&immutable=1")
}

// isWeChatSilk accepts WeChat's leading 0x02 container byte as well as a
// standard SILK V3 stream. The managed original retains its exact bytes; a
// future WAV decoder removes the wrapper only for its derived output.
func isWeChatSilk(payload []byte) bool {
	return bytes.HasPrefix(payload, silkV3Header) ||
		len(payload) > 1 && payload[0] == 2 && bytes.HasPrefix(payload[1:], silkV3Header)
}
