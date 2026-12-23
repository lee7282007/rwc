package projsync

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/lee7282007/rwc/server/sharedcfg"
)

// Node is one host's part. Before a turn in a project's folder it takes
// the project's lease and pulls the project memory from the 主节点; after
// the turn it pushes back the memory the turn wrote and lets go.
//
// The project's files are not copied. They stay on the 主节点's drive (the
// 8T), the one copy, and the AI on another host fetches the few it needs
// over 主机互联, as its CLAUDE.md block says (2026-11-18, the owner: 每个
// 主机节点只同步记忆，取素材还是要到 8T 上面). Copying whole projects was
// slow, and the material in them does not fit on the other hosts.
type Node struct {
	// Primary is the 主节点: self when this host is it, ok false when it is
	// unknown or offline.
	Primary func() (rm Remote, self bool, ok bool)
	// Leases are the 主节点's own, used when this host is it.
	Leases *Leases
	// Store is the 项目名册, whose memory the 主节点 keeps.
	Store func() *sharedcfg.Store
	// Self is this host's name on 主机互联, the lease holder.
	Self func() string
	// Folders maps each project to its folder here.
	Folders func() map[string]string
	// ClaudeProjects is ~/.claude/projects of the account Claude Code runs
	// as, where it keeps each folder's memory.
	ClaudeProjects string
	Logf           func(format string, args ...any)

	mu    sync.Mutex
	turns map[string]*turn // by folder
}

type turn struct {
	project string
	rm      Remote // the 主节点 to push to; nil on it or when it was out of reach
	self    bool
	leased  bool
	stop    chan struct{}
}

// project is the project whose folder dir is, "" when none.
func (n *Node) project(dir string) string {
	if n.Folders == nil {
		return ""
	}
	dir = filepath.Clean(dir)
	real := realPath(dir)
	for name, f := range n.Folders() {
		f = filepath.Clean(f)
		// A folder reached through a symlink (~/Documents/project on the
		// Mac points at the 8T) is the same folder.
		if samePath(f, dir) || samePath(realPath(f), real) {
			return name
		}
	}
	return ""
}

func samePath(a, b string) bool {
	return a == b || runtime.GOOS != "linux" && strings.EqualFold(a, b)
}

// realPath is p with its symlinks followed, p itself when that fails.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(r)
	}
	return p
}

// SyncMemory pushes back the memory a conversation rwc did not start
// wrote in dir: Claude Code opened on this computer directly, through its
// Stop hook (rwc-server claude hook). It is one turn's worth: the
// project is borrowed, the 主节点's memory brought, what changed here pushed
// and the project given back. With nothing changed here nothing is sent.
func (n *Node) SyncMemory(ctx context.Context, dir string) (string, error) {
	if n.project(dir) == "" {
		return "", nil
	}
	mem, _ := n.memDir(dir)
	if mem == "" {
		return "", nil
	}
	if changed, err := sharedcfg.ChangedMemory(mem); err != nil || len(changed) == 0 {
		return "", err
	}
	note, err := n.Begin(ctx, dir)
	if err != nil {
		return "", err
	}
	_, err = n.End(ctx, dir)
	return note, err
}

func (n *Node) self() string {
	if n.Self == nil {
		return ""
	}
	return n.Self()
}

// Begin readies dir for a turn. What it returns is told to the owner in the
// conversation; an error refuses the turn.
func (n *Node) Begin(ctx context.Context, dir string) (string, error) {
	name := n.project(dir)
	if name == "" || n.Primary == nil {
		return "", nil
	}
	rm, self, ok := n.Primary()
	holder := n.self()
	t := &turn{project: name, self: self}
	var notes []string
	switch {
	case self:
		if err := n.Leases.Take(name, holder, LeaseTTL); err != nil {
			return "", busy(err, name)
		}
		t.leased = true
	case !ok:
		notes = append(notes, "主节点现在连不上：这一轮拿不到主节点上的项目文件，记忆也没同步")
	default:
		err := rm.Lease(ctx, name, holder, LeaseTTL)
		var held *HeldError
		switch {
		case errors.As(err, &held):
			return "", busy(err, name)
		case err != nil:
			notes = append(notes, "没能向主节点借到这个项目（"+err.Error()+"）：这一轮的记忆先不推回去")
		default:
			t.rm, t.leased = rm, true
		}
	}
	if t.leased {
		t.stop = n.renew(name, holder, t)
	}
	n.mu.Lock()
	if n.turns == nil {
		n.turns = map[string]*turn{}
	}
	n.turns[filepath.Clean(dir)] = t
	n.mu.Unlock()

	if err := n.pullMemory(ctx, t, dir); err != nil {
		notes = append(notes, "项目记忆没同步过来："+err.Error())
	}
	return strings.Join(notes, "；"), nil
}

// End pushes the memory the turn in dir wrote back to the 主节点 and gives
// the project back.
func (n *Node) End(ctx context.Context, dir string) (string, error) {
	n.mu.Lock()
	t := n.turns[filepath.Clean(dir)]
	delete(n.turns, filepath.Clean(dir))
	n.mu.Unlock()
	if t == nil {
		return "", nil
	}
	if t.stop != nil {
		close(t.stop)
	}
	holder := n.self()
	var firstErr error
	if t.leased {
		if err := n.pushMemory(ctx, t, dir); err != nil {
			firstErr = fmt.Errorf("项目记忆没推回主节点：%w", err)
		}
	}
	switch {
	case t.self:
		n.Leases.Release(t.project, holder)
	case t.rm != nil:
		if err := t.rm.Release(ctx, t.project, holder); err != nil {
			n.logf("projsync: giving %s back: %v", t.project, err)
		}
	}
	return "", firstErr
}

// Prepare brings the project memory from the 主节点 ahead of a
// conversation, without taking the project.
func (n *Node) Prepare(ctx context.Context, dir string) (string, error) {
	name := n.project(dir)
	if name == "" || n.Primary == nil {
		return "", nil
	}
	rm, self, ok := n.Primary()
	if !self && !ok {
		return "", errors.New("主节点现在连不上")
	}
	// On the 主节点 the memory comes from its own 项目名册, which the other
	// hosts push to.
	t := &turn{project: name, rm: rm, self: self}
	return "", n.pullMemory(ctx, t, dir)
}

// renew keeps the lease while the turn lasts.
func (n *Node) renew(name, holder string, t *turn) chan struct{} {
	stop := make(chan struct{})
	go func() {
		tick := time.NewTicker(LeaseTTL / 3)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			var err error
			if t.self {
				err = n.Leases.Take(name, holder, LeaseTTL)
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				err = t.rm.Lease(ctx, name, holder, LeaseTTL)
				cancel()
			}
			if err != nil {
				n.logf("projsync: renewing %s: %v", name, err)
			}
		}
	}()
	return stop
}

func busy(err error, name string) error {
	var held *HeldError
	if errors.As(err, &held) {
		return &BusyError{Holder: held.Holder, Project: name}
	}
	return err
}

// BusyError: another host is changing the project now. A turn waits for it
// (agents queues the message) rather than failing.
type BusyError struct{ Holder, Project string }

func (e *BusyError) Error() string {
	return fmt.Sprintf("%s 正在改项目 %s：等它这一轮做完再来", e.Holder, e.Project)
}

// Busy marks it for packages that cannot name the type.
func (e *BusyError) Busy() bool { return true }

func (n *Node) memDir(dir string) (mem, ref string) {
	if n.ClaudeProjects == "" {
		return "", ""
	}
	return filepath.Join(n.ClaudeProjects, sharedcfg.ProjectKey(filepath.Clean(dir)), "memory"), filepath.Dir(n.ClaudeProjects)
}

func (n *Node) pullMemory(ctx context.Context, t *turn, dir string) error {
	mem, ref := n.memDir(dir)
	if mem == "" {
		return nil
	}
	var files map[string]string
	switch {
	case t.self:
		if n.Store == nil {
			return nil
		}
		reg, err := n.Store().Load()
		if err != nil {
			return err
		}
		for _, p := range reg.Projects {
			if p.Name == t.project {
				files = p.Memory
			}
		}
	case t.rm != nil:
		var err error
		if files, err = t.rm.Memory(ctx, t.project); err != nil {
			return err
		}
	}
	if len(files) == 0 {
		return nil
	}
	_, err := sharedcfg.ApplyMemory(mem, files, ref)
	return err
}

func (n *Node) pushMemory(ctx context.Context, t *turn, dir string) error {
	mem, ref := n.memDir(dir)
	if mem == "" {
		return nil
	}
	changed, err := sharedcfg.ChangedMemory(mem)
	if err != nil || len(changed) == 0 {
		return err
	}
	pushed := map[string][]byte{}
	for f, b := range changed {
		switch {
		case t.self && n.Store != nil:
			err = n.Store().PutMemory(t.project, f, b)
		case t.rm != nil:
			err = t.rm.PutMemory(ctx, t.project, f, b)
		default:
			continue
		}
		if err != nil {
			break
		}
		pushed[f] = b
	}
	if merr := sharedcfg.MarkMemory(mem, pushed, ref); err == nil {
		err = merr
	}
	return err
}

func (n *Node) logf(format string, args ...any) {
	if n.Logf != nil {
		n.Logf(format, args...)
	}
}
