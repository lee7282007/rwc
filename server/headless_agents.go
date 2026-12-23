package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/agents"
	"github.com/lee7282007/rwc/server/api"
	"github.com/lee7282007/rwc/server/auth"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/pluginhost"
	"github.com/lee7282007/rwc/server/plugins/remote"
	"github.com/lee7282007/rwc/server/registry"
)

// startHeadlessAgents serves 电脑上的 AI on a server (rwc-server mesh
// run): the desktop on another host starts and steers Claude Code here
// through 主机互联, as the owner's account even when the node runs as root.
// It listens on loopback only, which 主机互联 forwards the other hosts to,
// and returns the port to offer them; 0 when it serves nothing.
// RWC_AGENTS=0 turns it off, RWC_AGENTS_USER picks the account.
// headlessPlugins is a server's plugin host; meshRun starts it once the
// network is up.
var headlessPlugins *pluginhost.Host

func startHeadlessAgents(cfg *config.Config) int {
	// The plugins run whether or not the AI is served here.
	headlessPlugins = newHeadlessPluginHost(cfg)
	if os.Getenv("RWC_AGENTS") == "0" {
		return servePeerAPI(cfg)
	}
	u, err := agentsUser()
	if err != nil {
		log.Printf("agents: %v; not serving the AI here", err)
		return servePeerAPI(cfg)
	}
	home, _ := os.UserHomeDir()
	if u != nil {
		home = u.Home
	}
	db, err := openAgentsDB(cfg)
	if err != nil {
		log.Printf("agents: %v; not serving the AI here", err)
		return 0
	}
	port := cfg.Port
	if port == 0 {
		port = config.DefaultPort
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		log.Printf("agents: %v; not serving the AI here", err)
		db.Close()
		return 0
	}
	m := agents.New(db, agents.Options{
		Launcher:       agents.ExecLauncher{User: u},
		ClaudeProjects: filepath.Join(home, ".claude", "projects"),
		// As on the desktop: a snapshot of the project after each turn,
		// taken as the account Claude Code runs as.
		Checkpoints: true,
		AutoTitle:   true,
	})
	// A terminal on this server gets in as the desktop app would
	// (rwc-server claude login): the token is set before the routes
	// read it, and left for the account Claude Code runs as.
	var b [32]byte
	_, _ = rand.Read(b[:])
	tok := hex.EncodeToString(b[:])
	os.Setenv("RWC_LOCAL_TOKEN", tok)
	if err := writeLocalAccess(home, u, localAccess{Port: port, Token: tok}); err != nil {
		log.Printf("agents: %v; rwc-server claude login will not work here", err)
	}
	verifier := auth.NewFromRegistry(registry.NewClient(cfg.RegistryURL))
	srv := &http.Server{
		Handler:           api.HeadlessRouter(cfg, verifier, m, home, headlessProjectRoot(cfg, home), headlessPlugins),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("agents: %v", err)
		}
	}()
	log.Printf("agents: serving the AI on %s for 主机互联, Claude Code running in %s", ln.Addr(), home)
	return port
}

// headlessPeerRouter is the API of a server that serves no AI: only what
// the account's other hosts need for 远程桌面.
func headlessPeerRouter(cfg *config.Config, verifier *auth.Verifier) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	g := r.Group("/api")
	g.Use(api.ShadowAuth(verifier, api.NewAuthStats(), nil))
	g.GET("/system/status", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "running", "headless": true})
	})
	remote.New(nodeCore{cfg}).PeerRoutes(g)
	return r
}

// servePeerAPI serves headlessPeerRouter on loopback and returns the port
// for 主机互联 to offer; 0 when it could not listen.
func servePeerAPI(cfg *config.Config) int {
	port := cfg.Port
	if port == 0 {
		port = config.DefaultPort
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		log.Printf("remote: %v; other hosts cannot get this computer's remote desktop password", err)
		return 0
	}
	srv := &http.Server{
		Handler:           headlessPeerRouter(cfg, auth.NewFromRegistry(registry.NewClient(cfg.RegistryURL))),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("remote: %v", err)
		}
	}()
	log.Printf("remote: serving 远程桌面 only on %s for 主机互联", ln.Addr())
	return port
}

// openAgentsDB is where a server keeps its conversations and settings.
func openAgentsDB(cfg *config.Config) (*database.DB, error) {
	dir := filepath.Join(cfg.StateDir(), "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return database.Open(dir)
}

// agentsUser is the account Claude Code runs as: RWC_AGENTS_USER, or
// when the node runs as root, the one person with a home under /home. nil
// runs it as the node itself.
func agentsUser() (*agents.User, error) {
	name := os.Getenv("RWC_AGENTS_USER")
	if name == "" {
		if os.Geteuid() != 0 {
			return nil, nil
		}
		var people []string
		ents, _ := os.ReadDir("/home")
		for _, e := range ents {
			if u, err := user.Lookup(e.Name()); err == nil && u.HomeDir == filepath.Join("/home", e.Name()) {
				people = append(people, e.Name())
			}
		}
		if len(people) != 1 {
			return nil, fmt.Errorf("/home 下有 %d 个用户，用 RWC_AGENTS_USER 指定 Claude Code 用哪个账号跑", len(people))
		}
		name = people[0]
	}
	u, err := user.Lookup(name)
	if err != nil {
		return nil, err
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return nil, err
	}
	var groups []uint32
	if ids, err := u.GroupIds(); err == nil {
		for _, id := range ids {
			if g, err := strconv.ParseUint(id, 10, 32); err == nil {
				groups = append(groups, uint32(g))
			}
		}
	}
	return &agents.User{Name: u.Username, Uid: uint32(uid), Gid: uint32(gid), Groups: groups, Home: u.HomeDir}, nil
}

// meshAI turns on or off the other hosts starting conversations here. Like
// 「允许手机控制 AI」 on a desktop, only someone on this server can.
func meshAI(args []string) int {
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		fmt.Fprint(os.Stderr, meshUsage)
		return 2
	}
	db, err := openAgentsDB(config.Load())
	if err != nil {
		fmt.Fprintf(os.Stderr, "打不开 AI 对话的数据：%v\n", err)
		return 1
	}
	defer db.Close()
	v := "0"
	if args[0] == "on" {
		v = "1"
	}
	if err := db.SetAgentSetting(agents.SettingOperate, v); err != nil {
		fmt.Fprintf(os.Stderr, "保存失败：%v\n", err)
		return 1
	}
	if v == "1" {
		fmt.Println("已允许：其他主机可以在这台服务器上开 AI 对话。")
	} else {
		fmt.Println("已关闭：其他主机不能再在这台服务器上开新的 AI 对话（正在跑的不受影响）。")
	}
	return 0
}

// headlessProjectRoot is where a server keeps its project folders: the
// configured projects_dir, else ~/rwc/projects of the account Claude
// Code runs as.
func headlessProjectRoot(cfg *config.Config, home string) string {
	if cfg.ProjectsDir != "" {
		return cfg.ProjectsDir
	}
	return filepath.Join(home, "rwc", "projects")
}
