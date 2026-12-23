package model

import "time"

// The kinds of a wiki page.
const (
	WikiPerson  = "person"  // 人物
	WikiTrip    = "trip"    // 旅行
	WikiPlace   = "place"   // 地点
	WikiProject = "project" // 项目
	WikiTopic   = "topic"   // 其他主题
)

// WikiKinds lists every kind, in the order the tools show them.
var WikiKinds = []string{WikiPerson, WikiTrip, WikiPlace, WikiProject, WikiTopic}

// WikiPage is one page of the owner's wiki: what AI tools distilled from the
// raw data (chats, photos, transcripts, calendar) about one person, trip,
// place or project, so the next conversation starts from it instead of
// searching everything again. Pages link to each other with [[slug]].
type WikiPage struct {
	ID int64 `json:"id"`
	// Slug names the page, e.g. "何伟" or "2026-05 京都"; unique per owner.
	Slug  string `json:"slug"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
	// Body is Markdown.
	Body string `json:"body"`
	// Sources say where the facts came from, e.g. "微信 何伟 2026-05-03".
	Sources     []string `json:"sources"`
	OwnerUserID string   `json:"owner_user_id,omitempty"`
	// Rev counts the writes, from 1; a write must name the rev it started from.
	Rev       int       `json:"rev"`
	UpdatedBy string    `json:"updated_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// WikiRevision is a page as one write left it; Deleted marks the write that
// removed it, which keeps the last content.
type WikiRevision struct {
	Rev       int       `json:"rev"`
	Title     string    `json:"title"`
	Kind      string    `json:"kind"`
	Body      string    `json:"body"`
	Sources   []string  `json:"sources"`
	Author    string    `json:"author"`
	Deleted   bool      `json:"deleted,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}
