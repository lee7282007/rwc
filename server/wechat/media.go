package wechat

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var errSkipMedia = fmt.Errorf("not an importable media file")

// MediaImportReport describes one local, read-only media import pass.
type MediaImportReport struct {
	Running                                     bool
	Scanned, Imported, Reused, Unlinked, Failed int
	Decoded, DecodeFailed                       int
	DecodeFailureReasons                        map[string]int
	Errors                                      []string
	LastRunAt                                   time.Time
}

// MediaImporter copies media already downloaded by WeChat into the configured
// RWC data directory. It never changes the WeChat account tree.
type MediaImporter struct {
	runMu        sync.Mutex
	store        *Store
	acct         *Account
	dataDir      string
	decoder      *imageDATDecoder
	voiceKey     func(string) (string, error)
	voiceDecrypt func(string, string, string) error
	// voiceMu serializes voice export runs, and guards the voice fields
	// below it.
	voiceMu sync.Mutex
	// voiceTmp is the local folder for plaintext shard copies (see
	// SetVoiceTempDir); voiceFreeSpace reports a folder's free disk.
	voiceTmp       string
	voiceFreeSpace func(string) (uint64, error)
	// voiceWrite writes one voice file onto the media volume.
	voiceWrite       func(dest string, data []byte) error
	voiceMinInterval time.Duration
	voiceBatch       int
	voiceAttempts    map[string]voiceAttempt // by shard relPath
	voiceLegacySwept bool
	mu               sync.Mutex
	last             MediaImportReport
	lastVoice        VoiceStatus
	lastVoiceDone    VoiceRunSummary
	// A pass links what it has imported so far before it imports more, once
	// linkEveryFiles new files or linkEvery have gone by since it last linked.
	linkEveryFiles int
	linkEvery      time.Duration
}

// A walk of a migrated history takes about a day; it links at least this
// often, so new files do not wait for the whole walk.
const (
	defaultLinkEveryFiles = 20000
	defaultLinkEvery      = 20 * time.Minute
)

func NewMediaImporter(store *Store, acct *Account, dataDir string) *MediaImporter {
	return &MediaImporter{
		store: store, acct: acct, dataDir: dataDir,
		voiceKey:         func(relPath string) (string, error) { return LoadKey(acct.WxID, relPath) },
		voiceDecrypt:     defaultDecrypt,
		voiceFreeSpace:   diskFree,
		voiceWrite:       atomicWrite,
		voiceMinInterval: defaultVoiceMinInterval,
		voiceBatch:       defaultVoiceBatch,
		voiceAttempts:    map[string]voiceAttempt{},
		linkEveryFiles:   defaultLinkEveryFiles,
		linkEvery:        defaultLinkEvery,
	}
}

func (m *MediaImporter) Status() MediaImportReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	rep := m.last
	rep.DecodeFailureReasons = map[string]int{}
	for k, v := range m.last.DecodeFailureReasons {
		rep.DecodeFailureReasons[k] = v
	}
	rep.Errors = append([]string(nil), m.last.Errors...)
	return rep
}

// VoiceStatus returns the voice export run in flight, or else the latest
// one, with the latest run that went through every shard.
func (m *MediaImporter) VoiceStatus() VoiceStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	status := m.lastVoice
	status.Errors = append([]string(nil), m.lastVoice.Errors...)
	status.LastCompleted = m.lastVoiceDone
	status.LastCompleted.Errors = append([]string(nil), m.lastVoiceDone.Errors...)
	return status
}

func (m *MediaImporter) publishVoice(status VoiceStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastVoice = status
	m.lastVoice.Errors = append([]string(nil), status.Errors...)
}

// finishVoice publishes a run that ended; completed says it went through
// every shard, and then it becomes the latest completed run too.
func (m *MediaImporter) finishVoice(status VoiceStatus, completed bool) {
	m.publishVoice(status)
	if !completed {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastVoiceDone = VoiceRunSummary{
		VoiceExportReport: status.VoiceExportReport,
		MediaDBs:          status.MediaDBs, Skipped: status.Skipped, Waiting: status.Waiting,
		Errors:    append([]string(nil), status.Errors...),
		StartedAt: status.LastRunAt, FinishedAt: time.Now(),
	}
}

func (m *MediaImporter) publishReport(report MediaImportReport) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last = report
	m.last.DecodeFailureReasons = map[string]int{}
	for k, v := range report.DecodeFailureReasons {
		m.last.DecodeFailureReasons[k] = v
	}
	m.last.Errors = append([]string(nil), report.Errors...)
}

// Run imports independently of text sync so a large first import never delays
// a chat query. Voice export runs beside the media passes on its own ticker,
// so a long file walk (hours, for a migrated history) never holds it back.
// Both stop when ctx is cancelled, and Run returns once both have. Each pass
// is safe to retry after a partial failure.
func (m *MediaImporter) Run(ctx context.Context, every time.Duration) {
	var voice sync.WaitGroup
	voice.Add(1)
	go func() {
		defer voice.Done()
		m.runVoice(ctx, every)
	}()
	defer voice.Wait()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		_, _ = m.ImportOnce(ctx)
		_, _, _ = m.ReconcileMappings()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// runVoice exports voice audio now and then on every tick until ctx is
// cancelled. A run where no shard changed and no voice message arrived only
// lists the shards and reads one watermark.
func (m *MediaImporter) runVoice(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		_, _ = m.ExportVoiceOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (m *MediaImporter) ImportOnce(ctx context.Context) (MediaImportReport, error) {
	m.runMu.Lock()
	defer m.runMu.Unlock()
	report := MediaImportReport{LastRunAt: time.Now(), DecodeFailureReasons: map[string]int{}}
	report.Running = true
	m.publishReport(report)
	defer func() { report.Running = false; m.publishReport(report) }()
	if st, err := os.Stat(m.dataDir); err != nil || !st.IsDir() {
		return report, ErrMediaVolumeUnavailable
	}
	accountRoot := filepath.Dir(m.acct.DBStorageDir)
	if err := m.store.MarkCacheSourcesSkipped(); err != nil {
		return report, err
	}
	// A decoder is used only after it was proved against at least two local V2
	// samples. Failure to prove it leaves the original backup untouched.
	m.decoder = nil
	if decoder, err := imageDecoderForAccount(m.acct); err == nil {
		m.decoder = decoder
		if err := m.store.prepareImageDecode(); err != nil {
			return report, err
		}
	}
	if err := m.refreshSourceMetadata(); err != nil {
		return report, err
	}
	// Link what earlier passes imported before walking: a pass cut short (the
	// node restarted mid-walk) must not leave its files unlinked for a walk.
	var links passLinks
	m.linkDuringPass(&report, &links)
	for _, root := range []string{"msg/file", "msg/video", "msg/attach", "msg/audio", "msg/voice", "msg/image", "msg/img"} {
		base := filepath.Join(accountRoot, filepath.FromSlash(root))
		if _, err := os.Stat(base); os.IsNotExist(err) {
			continue
		} else if err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", root, err))
			continue
		}
		err := filepath.WalkDir(base, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if m.store.MediaSourceUnchanged(path, info.ModTime().Unix(), info.Size()) {
				return nil
			}
			if links.due(root, m.linkEveryFiles, m.linkEvery) {
				m.linkDuringPass(&report, &links)
			}
			links.waiting++
			links.root = root
			report.Scanned++
			if err := m.importFile(path, info, root, &report); err != nil {
				if err == errSkipMedia {
					return nil
				}
				report.Failed++
				report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", root, err))
				_ = m.store.SetMediaSource(path, "", info.ModTime().Unix(), info.Size(), "failed")
			}
			if report.Scanned%25 == 0 {
				m.publishReport(report)
			}
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return report, ctx.Err()
			}
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", root, err))
		}
	}
	report.Running = false
	return report, nil
}

// passLinks is what a pass has imported since it last linked.
type passLinks struct {
	at      time.Time // when the pass last linked
	waiting int       // files imported since then
	root    string    // the top-level folder the latest of them came from
}

// due reports whether to link before importing another file from root: when
// the walk has moved on to another top-level folder, or everyFiles files or
// every have gone by since the last link. It is checked only before a file is
// imported, so a walk never links right before its pass's final link.
func (l passLinks) due(root string, everyFiles int, every time.Duration) bool {
	if l.waiting == 0 {
		return false
	}
	return root != l.root || l.waiting >= everyFiles || time.Since(l.at) >= every
}

// linkDuringPass links what the pass has imported so far. A failure is
// reported and the walk goes on; the pass's final link tries again.
func (m *MediaImporter) linkDuringPass(report *MediaImportReport, links *passLinks) {
	if _, _, err := m.ReconcileMappings(); err != nil {
		report.Errors = append(report.Errors, fmt.Sprintf("link: %v", err))
	}
	*links = passLinks{at: time.Now()}
}

// ReconcileMappings links only unambiguous imported files to messages, then
// records at chat level the images no message claimed. It deliberately does
// not use timestamps: nearby files are not proof of origin.
func (m *MediaImporter) ReconcileMappings() (linked, unlinked int, err error) {
	hints, err := m.store.MediaHints()
	if err != nil {
		return 0, 0, err
	}
	// An image queued for re-decoding keeps matching until the walk re-reads
	// it, so a link during a pass does not drop it meanwhile.
	sources, err := m.store.LinkableMediaSources()
	if err != nil {
		return 0, 0, err
	}
	index := newSourceIndex(withoutSupersededCopies(sources))
	// A pass links every few minutes, mostly finding nothing new: a message's
	// image links are rewritten only when they change, so such a link writes
	// nothing (rewriting all of them was about 0.8 GB of WAL per link at 60k
	// image messages).
	imageLinks, err := m.store.messageImageLinks()
	if err != nil {
		return 0, 0, err
	}
	chatIDs := map[string]string{} // chat folder hash -> chat id
	for _, hint := range hints {
		chatIDs[chatHash(hint.ChatID)] = hint.ChatID
		candidates, method := index.match(hint)
		variants, ambiguous := resolveVariants(candidates)
		if hint.Kind == "image" {
			current := variants
			if ambiguous {
				current = nil
			}
			if !sameImageLinks(imageLinks[messageRef{hint.ChatID, hint.LocalID}], current, method) {
				if err := m.store.replaceMessageImages(hint.ChatID, hint.LocalID, current, method); err != nil {
					return linked, unlinked, err
				}
			}
		}
		if len(variants) > 0 && !ambiguous {
			for _, source := range variants {
				if err := m.store.LinkMessageMedia(hint.ChatID, hint.LocalID, source.SHA256, method); err != nil {
					return linked, unlinked, err
				}
				if err := m.store.ClearUnlinkedMedia(source.SourcePath); err != nil {
					return linked, unlinked, err
				}
			}
			linked++
			continue
		}
		reason := "no_match"
		if ambiguous {
			reason = "ambiguous"
		}
		for _, source := range candidates {
			if err := m.store.SetUnlinkedMedia(source.SourcePath, source.SHA256, reason); err != nil {
				return linked, unlinked, err
			}
			unlinked++
		}
	}
	claimed, err := m.store.MessageLinkedSHAs()
	if err != nil {
		return linked, unlinked, err
	}
	if err := m.store.ReplaceChatMedia(index.unclaimedChatImages(chatIDs, claimed)); err != nil {
		return linked, unlinked, err
	}
	return linked, unlinked, nil
}

// withoutSupersededCopies drops each pending_decode source that a re-read
// copy of the same version of the same file in the same chat folder
// supersedes: the old decoder's output must not compete with the new one's.
func withoutSupersededCopies(sources []MediaSource) []MediaSource {
	version := func(source MediaSource) string {
		return source.Kind + "\x00" + source.ChatHash + "\x00" + strings.ToLower(source.FileKey) + "\x00" + source.Variant
	}
	reread := map[string]bool{}
	for _, source := range sources {
		if !source.PendingDecode {
			reread[version(source)] = true
		}
	}
	out := sources[:0:0]
	for _, source := range sources {
		if !source.PendingDecode || !reread[version(source)] {
			out = append(out, source)
		}
	}
	return out
}

// resolveVariants accepts one content-hash per logical variant. Multiple
// source paths with the same SHA are duplicated copies, while two different
// SHAs for the same variant are a genuine conflict.
func resolveVariants(candidates []MediaSource) ([]MediaSource, bool) {
	byVariant := map[string]MediaSource{}
	for _, source := range candidates {
		variant := source.Variant
		if prior, found := byVariant[variant]; found {
			if prior.SHA256 != source.SHA256 {
				return nil, true
			}
			continue
		}
		byVariant[variant] = source
	}
	variants := make([]MediaSource, 0, len(byVariant))
	for _, variant := range []string{"original", "hd", "thumb"} {
		if source, found := byVariant[variant]; found {
			variants = append(variants, source)
			delete(byVariant, variant)
		}
	}
	for _, source := range byVariant {
		variants = append(variants, source)
	}
	return variants, false
}

type sourceIndex struct {
	contentMD5 map[string][]MediaSource
	nameSize   map[string][]MediaSource
	fileKey    map[string][]MediaSource
	imageKey   map[string][]MediaSource
	chatImages map[string][]MediaSource
}

func newSourceIndex(sources []MediaSource) sourceIndex {
	idx := sourceIndex{contentMD5: map[string][]MediaSource{}, nameSize: map[string][]MediaSource{}, fileKey: map[string][]MediaSource{}, imageKey: map[string][]MediaSource{}, chatImages: map[string][]MediaSource{}}
	for _, source := range sources {
		if source.ContentMD5 != "" {
			idx.contentMD5[source.Kind+"\x00"+strings.ToLower(source.ContentMD5)] = append(idx.contentMD5[source.Kind+"\x00"+strings.ToLower(source.ContentMD5)], source)
		}
		idx.nameSize[source.Kind+"\x00"+normalizedName(filepath.Base(source.SourcePath))+"\x00"+strconv.FormatInt(source.Size, 10)+"\x00"+source.Month] = append(idx.nameSize[source.Kind+"\x00"+normalizedName(filepath.Base(source.SourcePath))+"\x00"+strconv.FormatInt(source.Size, 10)+"\x00"+source.Month], source)
		if key := strings.ToLower(source.FileKey); key != "" {
			idx.fileKey[source.Kind+"\x00"+key] = append(idx.fileKey[source.Kind+"\x00"+key], source)
			if source.Kind == "image" {
				idx.imageKey[source.ChatHash+"\x00"+key] = append(idx.imageKey[source.ChatHash+"\x00"+key], source)
			}
		}
		if source.Kind == "image" && source.ChatHash != "" {
			idx.chatImages[source.ChatHash] = append(idx.chatImages[source.ChatHash], source)
		}
	}
	return idx
}

// match returns a message's candidate files and how they were found. Files
// match by content MD5, else by exact name and size in the same month. Videos
// match by content MD5 (bringing their thumbnail along), else by file key.
// Images match by file key, only within their own chat's folder.
func (idx sourceIndex) match(hint StoredMediaHint) ([]MediaSource, string) {
	switch hint.Kind {
	case "file":
		if hint.MD5 != "" {
			return idx.contentMD5[hint.Kind+"\x00"+strings.ToLower(hint.MD5)], "content_md5"
		}
		if hint.Size > 0 && hint.Month != "" {
			return idx.nameSize[hint.Kind+"\x00"+normalizedName(hint.FileName)+"\x00"+strconv.FormatInt(hint.Size, 10)+"\x00"+hint.Month], "unique_name_size"
		}
	case "video":
		if hint.MD5 != "" {
			if found := idx.contentMD5[hint.Kind+"\x00"+strings.ToLower(hint.MD5)]; len(found) > 0 {
				keys := make([]string, 0, len(found))
				for _, source := range found {
					keys = append(keys, strings.ToLower(source.FileKey))
				}
				return lookup(idx.fileKey, hint.Kind+"\x00", keys, found...), "content_md5"
			}
		}
		return lookup(idx.fileKey, hint.Kind+"\x00", hintKeys(hint)), "file_key"
	case "image":
		return lookup(idx.imageKey, chatHash(hint.ChatID)+"\x00", hintKeys(hint)), "file_key"
	}
	return nil, ""
}

// hintKeys lists the file keys a message may name its media by: the keys from
// packed_info_data, then the declared MD5, which WeChat also uses as a name.
func hintKeys(hint StoredMediaHint) []string {
	return strings.Fields(strings.ToLower(hint.FileKey + " " + hint.MD5))
}

// lookup gathers seed plus the sources filed under prefix+key for each key,
// each source once.
func lookup(table map[string][]MediaSource, prefix string, keys []string, seed ...MediaSource) []MediaSource {
	seen := map[string]bool{}
	var out []MediaSource
	add := func(source MediaSource) {
		if !seen[source.SourcePath] {
			seen[source.SourcePath] = true
			out = append(out, source)
		}
	}
	for _, source := range seed {
		add(source)
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		for _, source := range table[prefix+key] {
			add(source)
		}
	}
	return out
}

// unclaimedChatImages picks, per chat and per image, the clearest version of
// every image none of whose versions a message has claimed. Folders of chats
// with no known messages are skipped: there is no chat id to file them under.
func (idx sourceIndex) unclaimedChatImages(chatIDs map[string]string, claimed map[string]bool) []ChatMedia {
	var out []ChatMedia
	for hash, images := range idx.chatImages {
		chatID, known := chatIDs[hash]
		if !known {
			continue
		}
		best := map[string]MediaSource{}
		taken := map[string]bool{}
		for _, source := range images {
			key := strings.ToLower(source.FileKey)
			if claimed[source.SHA256] {
				taken[key] = true
			}
			if prior, found := best[key]; !found || variantRank(source.Variant) > variantRank(prior.Variant) {
				best[key] = source
			}
		}
		for key, source := range best {
			if !taken[key] {
				out = append(out, ChatMedia{ChatID: chatID, SHA256: source.SHA256})
			}
		}
	}
	return out
}

// variantRank orders a file's versions by usefulness: a clearer image before
// a smaller one, and a video itself before its cover and thumbnail.
func variantRank(variant string) int {
	switch variant {
	case "hd":
		return 4
	case "original":
		return 3
	case "cover":
		return 2
	case "thumb":
		return 1
	}
	return 0
}

func normalizedName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func chatHash(chatID string) string {
	sum := md5.Sum([]byte(chatID))
	return hex.EncodeToString(sum[:])
}

func (m *MediaImporter) importFile(source string, info os.FileInfo, root string, report *MediaImportReport) error {
	kind, mimeType, ext, err := mediaInfo(source, root)
	if err != nil {
		return err
	}
	sha, err := fileSHA256(source)
	if err != nil {
		return err
	}
	contentMD5, err := fileMD5(source)
	if err != nil {
		return err
	}
	metadata := sourceMetadata(source, root, kind)
	metadata.ContentMD5 = contentMD5
	rawFound, err := m.ensureSourceAsset(source, info, sha, ext, mimeType, kind)
	if err != nil {
		return err
	}
	if m.decoder != nil && kind == "image" {
		if decoded, decodedExt, err := m.decoder.decodeFile(source); err == nil {
			decodedSHA := sha256HexBytes(decoded)
			decodedMIME := mime.TypeByExtension(filepath.Ext("image" + decodedExt))
			if decodedMIME == "" {
				decodedMIME = "application/octet-stream"
			}
			if err := m.ensureDecodedAsset(decodedSHA, decodedExt, decodedMIME, decoded); err != nil {
				return err
			}
			if rawFound {
				report.Reused++
			} else {
				report.Imported++
			}
			if err := m.store.SetMediaSourceMetadata(source, decodedSHA, info.ModTime().Unix(), info.Size(), "imported", metadata); err != nil {
				return err
			}
			state := "readable"
			if decodedExt == ".preview.png" {
				state = "preview"
			}
			if err := m.store.recordImageResult(source, sha, decodedSHA, info.ModTime().Unix(), info.Size(), state, ""); err != nil {
				return err
			}
			report.Decoded++
			return nil
		} else {
			// Retain the original opaque .dat if a particular file is malformed or
			// not an image; it remains available for a later decoder improvement.
			report.DecodeFailed++
			report.DecodeFailureReasons[imageDecodeFailureKind(err)]++
			if err := m.store.recordImageResult(source, sha, "", info.ModTime().Unix(), info.Size(), "failed", imageDecodeFailureKind(err)); err != nil {
				return err
			}
		}
	}
	if rawFound {
		report.Reused++
	} else {
		report.Imported++
	}
	if err := m.store.SetMediaSourceMetadata(source, sha, info.ModTime().Unix(), info.Size(), "imported", metadata); err != nil {
		return err
	}
	return nil
}

func imageDecodeFailureKind(err error) string {
	if err == nil {
		return "none"
	}
	message := err.Error()
	switch {
	case strings.Contains(message, "layout"):
		return "layout"
	case strings.Contains(message, "key did not validate"):
		return "key_validation"
	case strings.Contains(message, "magic unknown"):
		return "unknown_image_magic"
	case strings.Contains(message, "size is unsupported"):
		return "size_limit"
	default:
		return "other"
	}
}

// ensureSourceAsset makes a byte-for-byte external backup of a source before
// any derived image is produced. It returns whether that immutable source
// asset was already known.
func (m *MediaImporter) ensureSourceAsset(source string, info os.FileInfo, sha, ext, mimeType, kind string) (bool, error) {
	if asset, found, err := m.store.MediaAsset(sha); err != nil {
		return false, err
	} else if found {
		dest := filepath.Join(m.dataDir, "wechat-media", asset.RelPath)
		if _, err := os.Stat(dest); os.IsNotExist(err) {
			if err := atomicCopy(source, dest, info.Size()); err != nil {
				return false, err
			}
		} else if err != nil {
			return false, err
		}
		if kind == "image" && mimeType == "application/octet-stream" && strings.HasPrefix(asset.MIME, "image/") {
			mimeType = asset.MIME
		}
		if err := m.store.UpsertMediaAsset(MediaAsset{SHA256: sha, RelPath: asset.RelPath, MIME: mimeType, Kind: kind, Size: info.Size()}); err != nil {
			return false, err
		}
		return true, nil
	}
	rel := filepath.Join(sha[:2], sha+ext)
	dest := filepath.Join(m.dataDir, "wechat-media", rel)
	if err := atomicCopy(source, dest, info.Size()); err != nil {
		return false, err
	}
	if err := m.store.UpsertMediaAsset(MediaAsset{SHA256: sha, RelPath: rel, MIME: mimeType, Kind: kind, Size: info.Size()}); err != nil {
		_ = os.Remove(dest)
		return false, err
	}
	return false, nil
}

func (m *MediaImporter) ensureDecodedAsset(sha, ext, mimeType string, data []byte) error {
	rel := filepath.Join(sha[:2], sha+ext)
	dest := filepath.Join(m.dataDir, "wechat-media", rel)
	if st, err := os.Stat(dest); os.IsNotExist(err) || err == nil && st.Size() != int64(len(data)) {
		if err := atomicWrite(dest, data); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	// Repair extension and MIME even when these bytes were previously stored
	// as an opaque asset. A successful decode must publish a readable path.
	if err := m.store.UpsertMediaAsset(MediaAsset{SHA256: sha, RelPath: rel, MIME: mimeType, Kind: "image", Size: int64(len(data))}); err != nil {
		return err
	}
	return nil
}

func sha256HexBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func mediaInfo(path, root string) (kind, mimeType, ext string, err error) {
	ext = strings.ToLower(filepath.Ext(path))
	kind = mediaKind(root)
	if root == "msg/attach" && strings.Contains(strings.ToLower(filepath.ToSlash(path)), "/img/") {
		kind = "image"
	}
	mimeType = mime.TypeByExtension(ext)
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return kind, mimeType, ext, nil
}

func sourceMetadata(source, root, kind string) MediaSource {
	parts := strings.Split(filepath.ToSlash(source), "/")
	metadata := MediaSource{Kind: kind, Variant: "original"}
	for _, part := range parts {
		if len(part) == 7 && part[4] == '-' {
			metadata.Month = part
		}
	}
	base := strings.TrimSuffix(filepath.Base(source), filepath.Ext(source))
	metadata.FileKey = base
	if root == "msg/video" || root == "msg/attach" && strings.Contains(strings.ToLower(filepath.ToSlash(source)), "/img/") {
		for _, variant := range []struct {
			name, suffix string
		}{{"thumb", "thumb"}, {"hd", "hd"}, {"thumb", "t"}, {"hd", "h"}} {
			if key := trimVariantSuffix(base, variant.suffix); key != base {
				metadata.Variant = variant.name
				metadata.FileKey = key
				break
			}
		}
		// Beside <key>.mp4, msg/video keeps the video's cover as <key>.jpg.
		if root == "msg/video" && metadata.Variant == "original" && isImageExt(filepath.Ext(source)) {
			metadata.Variant = "cover"
		}
	}
	if root == "msg/attach" {
		for i, part := range parts {
			if part == "attach" && i+1 < len(parts) {
				metadata.ChatHash = parts[i+1]
				break
			}
		}
	}
	return metadata
}

func isImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".heic":
		return true
	}
	return false
}

// refreshSourceMetadata re-derives every imported source's path metadata, so a
// classification fix reaches files imported before it without re-reading them.
func (m *MediaImporter) refreshSourceMetadata() error {
	sources, err := m.store.MediaSources()
	if err != nil {
		return err
	}
	accountRoot := filepath.Dir(m.acct.DBStorageDir)
	for _, source := range sources {
		rel, err := filepath.Rel(accountRoot, source.SourcePath)
		if err != nil {
			continue
		}
		parts := strings.SplitN(filepath.ToSlash(rel), "/", 3)
		if len(parts) < 3 || parts[0] != "msg" {
			continue
		}
		meta := sourceMetadata(source.SourcePath, parts[0]+"/"+parts[1], source.Kind)
		if meta.Variant == source.Variant && meta.FileKey == source.FileKey && meta.Month == source.Month && meta.ChatHash == source.ChatHash {
			continue
		}
		if err := m.store.UpdateSourcePathMetadata(source.SourcePath, meta); err != nil {
			return err
		}
	}
	return nil
}

func trimVariantSuffix(key, variant string) string {
	lower := strings.ToLower(key)
	for _, suffix := range []string{"_" + variant, "-" + variant, "." + variant} {
		if strings.HasSuffix(lower, suffix) {
			return key[:len(key)-len(suffix)]
		}
	}
	return key
}

func mediaKind(root string) string {
	switch root {
	case "msg/video":
		return "video"
	case "msg/image", "msg/img":
		return "image"
	case "msg/audio", "msg/voice":
		return "audio"
	default:
		return "file"
	}
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fileMD5(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var mediaWrittenHook atomic.Pointer[func(dest string)]

// SetMediaWrittenHook makes fn run with dest's path each time a media file
// has been put in place under wechat-media (atomicCopy, atomicWrite: every
// copy, decoded image and voice); nil clears it. fn must not block. main
// points it at the mirror's copy queue, so the secondary backup copies just
// the new file instead of walking every tree.
func SetMediaWrittenHook(fn func(dest string)) {
	if fn == nil {
		mediaWrittenHook.Store(nil)
		return
	}
	mediaWrittenHook.Store(&fn)
}

// mediaWritten tells the media hook that dest is in place.
func mediaWritten(dest string) {
	if hook := mediaWrittenHook.Load(); hook != nil {
		(*hook)(dest)
	}
}

func atomicCopy(source, dest string, expectedSize int64) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".media-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	n, err := io.Copy(tmp, in)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if n != expectedSize {
		return fmt.Errorf("copied %d bytes, want %d", n, expectedSize)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		if os.IsExist(err) {
			return nil
		}
		return err
	}
	mediaWritten(dest)
	return nil
}

func atomicWrite(dest string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".media-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	// Removed only when it was not renamed into place: after a rename, a
	// remove fails twice (unlink, then rmdir), each a lookup that misses in
	// a folder of thousands of files on the external drive.
	renamed := false
	defer func() {
		if !renamed {
			os.Remove(tmpName)
		}
	}()
	n, err := tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if n != len(data) {
		return fmt.Errorf("wrote %d bytes, want %d", n, len(data))
	}
	if err := os.Rename(tmpName, dest); err != nil {
		if os.IsExist(err) {
			return nil
		}
		return err
	}
	renamed = true
	mediaWritten(dest)
	return nil
}
