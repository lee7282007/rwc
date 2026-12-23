package dispatch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/sharedcfg"
)

// The 项目名册 is where each project's files are: on the 主节点 that is the
// 8T (红盘). The assistant goes by it, not by which folders a host opened
// last, since a host's folder named after a project may hold only its
// memory (2026-11-21: it sent a rwc task to Windows' C:\project\rwc).

// rosterText is the 项目名册 as the model reads it, one project a line. A
// "~" path on this host is spelled out, and one that lands on another disk
// says so.
func (d *Dispatcher) rosterText() string {
	if d.opts.Projects == nil {
		return ""
	}
	ps, err := d.opts.Projects()
	if err != nil {
		d.opts.Logf("dispatch: 项目名册: %v", err)
		return ""
	}
	self := ""
	for _, h := range d.opts.Hosts.List() {
		if h.Self {
			self = h.Name
		}
	}
	home, _ := os.UserHomeDir()
	var b strings.Builder
	for _, p := range ps {
		fmt.Fprintf(&b, "- %s", p.Name)
		if p.Title != "" {
			fmt.Fprintf(&b, "（%s）", p.Title)
		}
		var locs []string
		for _, c := range p.Code {
			host := sharedcfg.CodeHost(c.Host)
			path := c.Path
			if strings.EqualFold(host, self) {
				path = localPath(path, home)
			}
			locs = append(locs, host+" "+path)
		}
		if len(locs) > 0 {
			b.WriteString("：项目文件在 " + strings.Join(locs, "；"))
		}
		if n := oneLine(p.Notes["*"]); n != "" {
			b.WriteString("。" + truncate(n, 120))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// localPath spells out "~" with home and notes where a symlinked path really
// is, keeping the path itself: Claude Code keys a project's memory by it.
func localPath(path, home string) string {
	if home != "" && (path == "~" || strings.HasPrefix(path, "~/")) {
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	if real, err := filepath.EvalSymlinks(path); err == nil && filepath.Clean(real) != filepath.Clean(path) {
		path += "（就是 " + real + "）"
	}
	return path
}

// quotaText is a host's Claude plan as the model reads it: used up says
// until when, and a nearly used-up window says so.
func quotaText(q *agents.Quota, problem string, now time.Time) string {
	if q == nil {
		if problem != "" {
			return "Claude 额度查不到（" + problem + "）"
		}
		return ""
	}
	if q.Status == "rejected" && now.Before(q.ResetsAt) {
		return "Claude 额度已经用完，" + q.ResetsAt.Local().Format("01-02 15:04") + " 恢复，不要派到这台"
	}
	var ws []string
	most := 0.0
	add := func(name string, w *agents.QuotaWindow) {
		if w == nil {
			return
		}
		used := w.Utilization
		if !w.ResetsAt.IsZero() && !now.Before(w.ResetsAt) {
			used = 0
		}
		most = math.Max(most, used)
		ws = append(ws, fmt.Sprintf("%s已用 %d%%", name, int(math.Round(used*100))))
	}
	add("5 小时内", q.FiveHour)
	add("7 天内", q.SevenDay)
	if len(ws) == 0 {
		return ""
	}
	s := "Claude 额度" + strings.Join(ws, "，")
	if most >= 0.9 {
		s += "，快用完了，不要派到这台"
	}
	if !q.SeenAt.IsZero() && now.Sub(q.SeenAt) > 6*time.Hour {
		s += "（" + q.SeenAt.Local().Format("01-02 15:04") + " 查到的）"
	}
	return s
}

// --- what the owner asked it to keep in mind ------------------------------

// Note is a rule the owner asked the assistant to keep (「这个记下来」).
type Note struct {
	ID   int64
	Text string
	At   time.Time
}

func (s *Store) initNotes() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS notes (
		id   INTEGER PRIMARY KEY AUTOINCREMENT,
		text TEXT NOT NULL,
		at   INTEGER NOT NULL
	)`)
	return err
}

func (s *Store) AddNote(text string) (Note, error) {
	n := Note{Text: text, At: time.Now()}
	r, err := s.db.Exec(`INSERT INTO notes(text, at) VALUES(?, ?)`, text, n.At.UnixMilli())
	if err != nil {
		return n, err
	}
	n.ID, err = r.LastInsertId()
	return n, err
}

func (s *Store) Notes() ([]Note, error) {
	rows, err := s.db.Query(`SELECT id, text, at FROM notes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Note
	for rows.Next() {
		var n Note
		var at int64
		if err := rows.Scan(&n.ID, &n.Text, &at); err != nil {
			return nil, err
		}
		n.At = time.UnixMilli(at)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) DeleteNote(id int64) error {
	r, err := s.db.Exec(`DELETE FROM notes WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (d *Dispatcher) notesText() string {
	ns, err := d.store.Notes()
	if err != nil {
		d.opts.Logf("dispatch: notes: %v", err)
		return ""
	}
	var b strings.Builder
	for _, n := range ns {
		fmt.Fprintf(&b, "- #%d %s\n", n.ID, n.Text)
	}
	return b.String()
}

func (d *Dispatcher) toolRemember(_ context.Context, a toolArgs) (string, error) {
	text := strings.TrimSpace(a.Text)
	if text == "" {
		return "", errors.New("text 是空的")
	}
	n, err := d.store.AddNote(text)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("记下了（#%d），以后每次都会照这条做。", n.ID), nil
}

func (d *Dispatcher) toolForget(_ context.Context, a toolArgs) (string, error) {
	if err := d.store.DeleteNote(a.NoteID); errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("没有第 #%d 条", a.NoteID)
	} else if err != nil {
		return "", err
	}
	return fmt.Sprintf("第 #%d 条删掉了。", a.NoteID), nil
}
