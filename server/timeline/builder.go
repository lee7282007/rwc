package timeline

import (
	"database/sql"
	"time"

	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/library"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/personal"
	"github.com/lee7282007/rwc/server/wechat"
)

// PeopleProgress is 人物识别 as the timeline sees it (adapted in package main).
type PeopleProgress struct {
	Available   bool // a faces runtime can name people: index not deleted, switch on or a grouping kept (D11)
	Enabled     bool // the switch
	Ready       bool // a first grouping has run (faces Status.Clustered)
	Done, Total int  // photos read / library items
}

// PeopleSource says who is in each photo.
type PeopleSource interface {
	NamedPeopleByPhoto(owner string) (map[string][]string, error)
	PeopleProgress() PeopleProgress
}

// MainDB is what the timeline reads from rwc.db (*database.DB).
type MainDB interface {
	LibraryPhotos() ([]*model.Photo, error)
	BurstReps() (map[string]string, error)
	TranscriptStats() ([]database.TranscriptStat, error)
	ListRecordings(owner string) ([]*model.Recording, error)
	ListTranscriptEntries(f database.TranscriptFilter) ([]model.TranscriptEntry, error)
}

// PlaceSource names positions (*library.Service).
type PlaceSource interface {
	PlaceIndex() (map[string]library.Place, error)
}

// TextSource finds photos by their text (*library.Service). Task 8.
type TextSource interface {
	TextHits(keyword string) (map[string]bool, error)
	PhotoText(photoID string) (text string, ok bool, err error)
}

var _ TextSource = (*library.Service)(nil)

// WechatState is WeChat at one moment. Three cases without a store: off
// (!On), starting (On && Starting) and failed (On && !Starting: startWechat
// returned nil, e.g. FindAccount failed or a Windows node). Only starting is
// worth waiting for (§7.8), and it keeps the wechat sources row as stored
// (§7.9); off and failed read as off everywhere.
type WechatState struct {
	On        bool          // WeChat sync is switched on (cfg.WechatSyncEnabled)
	Starting  bool          // On and startWechat has not returned yet (wechatHolder.starting())
	Store     *wechat.Store // nil while starting, after a failed start, or when off
	LastRunAt time.Time     // the syncer's last pass; zero before the first
}

// Config is what the Builder, the Runner and the Service share.
type Config struct {
	Index  *Index
	Owner  string                // cfg.UserID: the timeline is the node owner's only
	Home   func() *time.Location // cfg.HomeLocation; nil = config.DefaultHomeLocation
	DB     MainDB
	People PeopleSource       // nil: no faces runtime
	Users  *personal.Store    // nil: no names, links or events
	Places PlaceSource        // nil: no place names (home_country stays "")
	Wechat func() WechatState // nil: WeChat off
	Text   TextSource         // Task 8; nil: photo_text searches nothing
	Kick   func()             // the Runner's ZoneMaybeChanged, set by package main before NewService; the Service calls it on a home-zone mismatch; nil = none
	Now    func() time.Time   // nil = time.Now
}

// homeZone is Home(), or the default home zone when Home is nil.
func (c Config) homeZone() *time.Location {
	if c.Home != nil {
		if loc := c.Home(); loc != nil {
			return loc
		}
	}
	return config.DefaultHomeLocation()
}

// nowTime is Now(), or time.Now when Now is nil.
func (c Config) nowTime() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// wechatState is Wechat(), or WeChat off when Wechat is nil.
func (c Config) wechatState() WechatState {
	if c.Wechat == nil {
		return WechatState{}
	}
	return c.Wechat()
}

// Source names (sources.source, and the Builder's failure flags) and states
// (sources.state), contract §5.1 and §7.9.
const (
	SourcePhoto      = "photo"
	SourceWechat     = "wechat"
	SourceTranscript = "transcript"
	SourceRecording  = "recording"
	SourceCalendar   = "calendar"
	SourcePeople     = "people"

	SourceOK    = "ok"
	SourceOff   = "off"
	SourceEmpty = "empty"
	SourceError = "error"
)

// Builder writes the index. Only the Runner's goroutine calls it. It keeps
// no copy of any source: a failed read falls back to what the index holds
// (§7.7 step 1). It keeps one failure flag per Source* name: set when that
// source's latest read failed, cleared when it next succeeds.
type Builder struct {
	c      Config
	failed map[string]bool  // Source* name → its latest read failed
	synced map[string]int64 // Source* name → synced_at seen by its latest successful read
}

func NewBuilder(c Config) *Builder {
	return &Builder{c: c, failed: map[string]bool{}, synced: map[string]int64{}}
}

// FullReset empties every data table and writes meta schema_version,
// rules_version, home_zone (Home().String()), state=building,
// wechat_done_from="", home_cell="", home_country="", self_wxid="",
// wechat_media_rows="", wechat_reparse="", rebuild_reason=reason, in one tx.
// Every other meta key is deleted.
func (b *Builder) FullReset(reason string) error {
	zone := b.c.homeZone().String()
	return b.c.Index.tx(func(tx *sql.Tx) error {
		for _, table := range dataTables {
			if _, err := tx.Exec(`DELETE FROM ` + table); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM meta`); err != nil {
			return err
		}
		for _, kv := range [][2]string{
			{MetaSchema, SchemaVersion}, {MetaRules, RulesVersion}, {MetaHomeZone, zone}, {MetaState, StateBuilding},
			{MetaWechatDoneFrom, ""}, {MetaHomeCell, ""}, {MetaHomeCountry, ""}, {MetaSelf, ""},
			{MetaWechatMediaRows, ""}, {MetaWechatReparse, ""}, {MetaRebuildReason, reason},
		} {
			if err := setMetaTx(tx, kv[0], kv[1]); err != nil {
				return err
			}
		}
		return nil
	})
}

// ClearPeople deletes every day_people and moment_people row and sets every
// moment_photos.people to the empty string, in one tx.
func (b *Builder) ClearPeople() error {
	return b.c.Index.tx(func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM day_people`,
			`DELETE FROM moment_people`,
			`UPDATE moment_photos SET people = '' WHERE people != ''`,
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return nil
	})
}
