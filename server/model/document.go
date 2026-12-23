package model

import "time"

// Where a document came from.
const (
	DocSourceUpload  = "upload"  // dropped on the desktop or shared from the phone
	DocSourceProject = "project" // 归档到文档 from a project folder
	DocSourceImport  = "import"  // picked from the one-off import list
	DocSourceDisk    = "disk"    // put into documents/ by hand (Finder)
	DocSourceWechat  = "wechat"  // a file received in WeChat; the file stays in wechat-media
)

// The states of a document's text (插件「文档检索」).
const (
	DocTextPending     = "pending"     // not read yet
	DocTextOK          = "ok"          // read in full
	DocTextTruncated   = "truncated"   // read, cut at the size limit
	DocTextNone        = "none"        // read, no text in it (a scan, an image-only PDF)
	DocTextUnsupported = "unsupported" // a format the node cannot read
	DocTextFailed      = "failed"      // reading it went wrong
)

// Document is one file in the 文档区: its current version, where it lives
// under the data folder, and where it came from. A WeChat file is kept by
// the WeChat sync under wechat-media; the 文档区 only lists it.
type Document struct {
	ID     int64  `json:"id"`
	Folder string `json:"folder"` // "a/b"; "" for a WeChat file
	Name   string `json:"name"`
	Ext    string `json:"ext"` // lower case, no dot
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Source string `json:"source"`
	// SourceRef says more about Source: the project and path it was
	// archived from ("rwc:docs/a.docx"), or the WeChat chat id.
	SourceRef string `json:"source_ref,omitempty"`
	// SourceName is for people: the chat's name for a WeChat file.
	SourceName string `json:"source_name,omitempty"`
	// RelPath is the file under the data folder.
	RelPath     string     `json:"rel_path"`
	Rev         int        `json:"rev"`
	TextStatus  string     `json:"text_status"`
	OwnerUserID string     `json:"owner_user_id,omitempty"`
	SentAt      *time.Time `json:"sent_at,omitempty"` // a WeChat file: when it was sent
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	DeletedAt   *time.Time `json:"deleted_at,omitempty"`
	// Snippet is the words around a search hit.
	Snippet string `json:"snippet,omitempty"`
	// Sources lists every place the same content came in from, the first
	// one included, when asked for.
	Sources []DocumentSource `json:"sources,omitempty"`
}

// DocumentSource is one place a document's content came in from.
type DocumentSource struct {
	Source    string    `json:"source"`
	SourceRef string    `json:"source_ref,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// DocumentVersion is an older version of a document, kept under
// document-versions/ in the data folder.
type DocumentVersion struct {
	ID        int64     `json:"id"`
	Rev       int       `json:"rev"`
	RelPath   string    `json:"rel_path"`
	SHA256    string    `json:"sha256"`
	Size      int64     `json:"size"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

// DocumentChat is a WeChat chat that sent the owner files, with how many.
type DocumentChat struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name"`
	Count  int    `json:"count"`
}

// DocumentFolder is a folder of the 文档区 with how many documents are in it
// (sub-folders not counted).
type DocumentFolder struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}
