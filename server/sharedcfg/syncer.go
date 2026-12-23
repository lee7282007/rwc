package sharedcfg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

// Path is where the 主节点 serves the shared settings, and ProjectsPath the
// 项目名册.
const (
	Path         = "/api/agents/claude-shared"
	ProjectsPath = "/api/agents/project-registry"
	// maxRegistry bounds a pulled 项目名册 with all its memory.
	maxRegistry = 32 << 20
)

// Target is the 主节点's rwc API, reached through 主机互联.
type Target struct {
	Name string // xxx.pb
	Port int
}

// Syncer pulls the shared settings from the 主节点 into this computer.
type Syncer struct {
	// Primary finds the account's 主节点. ok is false when there is nothing
	// to pull from: this host is the 主节点, or it is unknown or offline.
	Primary func() (t Target, ok bool)
	// Client reaches "name:port" through 主机互联.
	Client *http.Client
	// Token is the account login the 主节点 checks.
	Token func() string
	// Homes are the home directories to keep (default: Homes).
	Homes func() []string
	// ProjectRoot is where projects get their folders in home; nil leaves
	// projects alone.
	ProjectRoot func(home string) string
	// Self is this host's name (xxx.pb), for the notes meant for it.
	Self func() string
	// Every is how often to pull (default 10 minutes).
	Every time.Duration
	Logf  func(format string, args ...any)
}

// ErrNoPrimary means there is no 主节点 to pull from right now.
var ErrNoPrimary = errors.New("no 主节点 to pull from")

// Run pulls soon after start and then every Every, until ctx ends.
func (s *Syncer) Run(ctx context.Context) {
	every := s.Every
	if every <= 0 {
		every = 10 * time.Minute
	}
	wait := 30 * time.Second // let 主机互联 connect first
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = every
		if err := s.Once(ctx); err != nil && !errors.Is(err, ErrNoPrimary) && ctx.Err() == nil {
			s.logf("claude settings: %v", err)
		}
	}
}

// Once pulls the shared settings and the 项目名册 and applies them to every
// home.
func (s *Syncer) Once(ctx context.Context) error {
	t, ok := s.Primary()
	if !ok {
		return ErrNoPrimary
	}
	homes := Homes
	if s.Homes != nil {
		homes = s.Homes
	}
	err := s.settings(ctx, t, homes())
	if s.ProjectRoot != nil {
		if perr := s.projects(ctx, t, projectHomes(homes())); err == nil {
			err = perr
		}
	}
	return err
}

func (s *Syncer) settings(ctx context.Context, t Target, homes []string) error {
	var sh Shared
	if err := s.get(ctx, t, Path, 2*MaxSize, &sh); err != nil {
		return fmt.Errorf("pull from %s: %w", t.Name, err)
	}
	if !sh.Exists {
		return nil // the 主节点 has none: leave what each host has
	}
	if Sum([]byte(sh.Content)) != sh.SHA256 {
		return fmt.Errorf("pull from %s: content does not match its checksum", t.Name)
	}
	var firstErr error
	for _, h := range homes {
		changed, err := Apply(h, []byte(sh.Content))
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", h, err)
			}
			continue
		}
		if changed {
			s.logf("claude settings: updated %s from %s", h, t.Name)
		}
	}
	return firstErr
}

func (s *Syncer) projects(ctx context.Context, t Target, homes []string) error {
	var reg Registry
	if err := s.get(ctx, t, ProjectsPath, maxRegistry, &reg); err != nil {
		return fmt.Errorf("pull projects from %s: %w", t.Name, err)
	}
	self := ""
	if s.Self != nil {
		self = s.Self()
	}
	var firstErr error
	for _, h := range homes {
		changed, err := ApplyProjects(h, s.ProjectRoot(h), self, reg)
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", h, err)
		}
		if len(changed) > 0 {
			s.logf("claude projects: %d change(s) in %s from %s", len(changed), h, t.Name)
		}
	}
	return firstErr
}

// projectHomes leaves root's home out when people have their own: on a
// server, projects belong to the accounts that use Claude there.
func projectHomes(homes []string) []string {
	var out []string
	for _, h := range homes {
		if h != "/root" {
			out = append(out, h)
		}
	}
	if len(out) == 0 {
		return homes
	}
	return out
}

func (s *Syncer) get(ctx context.Context, t Target, path string, limit int64, out any) error {
	url := "http://" + net.JoinHostPort(t.Name, strconv.Itoa(t.Port)) + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if s.Token != nil {
		if tok := s.Token(); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := s.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

func (s *Syncer) logf(format string, args ...any) {
	if s.Logf != nil {
		s.Logf(format, args...)
	}
}
