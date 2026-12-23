package ai

import (
	"context"
	"errors"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/database"
)

type routes struct {
	mounted  int
	attached []*agents.Manager
}

func (r *routes) Mount(*gin.RouterGroup)   { r.mounted++ }
func (r *routes) Attach(m *agents.Manager) { r.attached = append(r.attached, m) }

type core struct{ dir string }

func (core) Logf(string, ...any)              {}
func (core) StorageState() string             { return "ok" }
func (c core) DataDir(string) (string, error) { return c.dir, nil }
func (c core) StateDir() string               { return c.dir }
func (core) AccessToken() string              { return "" }
func (core) LocalOnly() gin.HandlerFunc       { return func(c *gin.Context) { c.Next() } }
func (core) OwnerOnly() gin.HandlerFunc       { return func(c *gin.Context) { c.Next() } }

type noClaude struct{}

func (noClaude) Find(string) (agents.Install, error) {
	return agents.Install{}, agents.ErrProviderMissing
}
func (noClaude) Launch(agents.Spec) (agents.Process, error) { return nil, errors.New("no claude") }

// Each start opens the plugin's own database in its folder and hands the
// routes a fresh manager; a stop closes them; what was saved is still
// there at the next start.
func TestEachStartHandsTheRoutesItsManager(t *testing.T) {
	dir := t.TempDir()
	r := &routes{}
	var dbs []*database.DB
	p := New(Options{
		Routes: r,
		Open: func(d string) (Store, error) {
			if d != dir {
				t.Errorf("database in %s, not the plugin folder", d)
			}
			db, err := database.Open(d)
			dbs = append(dbs, db)
			return db, err
		},
		New: func(s agents.Store) *agents.Manager {
			return agents.New(s, agents.Options{Launcher: noClaude{}, ClaudeProjects: t.TempDir()})
		},
	})
	p.LegacyRoutes(nil)
	if r.mounted != 1 {
		t.Fatalf("mounted %d", r.mounted)
	}
	if err := p.Start(context.Background(), core{dir}); err != nil {
		t.Fatal(err)
	}
	if len(r.attached) != 1 || r.attached[0] == nil {
		t.Fatalf("attached %v", r.attached)
	}
	if err := dbs[0].SetAgentSetting(agents.SettingOperate, "1"); err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(context.Background(), core{dir}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Stop(context.Background()) })
	if len(r.attached) != 2 || r.attached[1] == r.attached[0] {
		t.Fatalf("second start reused the stopped manager: %v", r.attached)
	}
	if v, _ := dbs[1].AgentSetting(agents.SettingOperate); v != "1" {
		t.Fatalf("setting after restart %q", v)
	}
}

func TestItIsOnByDefault(t *testing.T) {
	if m := New(Options{}).Manifest(); !m.DefaultOn || m.Name != "电脑上的 AI" {
		t.Fatalf("manifest %+v", m)
	}
	if err := New(Options{}).Start(context.Background(), core{t.TempDir()}); err == nil {
		t.Fatal("started without being wired")
	}
}
