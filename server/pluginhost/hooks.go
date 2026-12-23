package pluginhost

import (
	"context"

	"github.com/gin-gonic/gin"
)

// Hooks are a built-in plugin's life while its work still lives in the
// core (人物识别, 微信聊天记录, 时间线 and the MCP server, step 5): package
// main hands them in, and the plugin package keeps only what it is.
type Hooks struct {
	Start  func(ctx context.Context) error
	Stop   func(ctx context.Context) error
	Health func() Health
}

// Hooked is a plugin made of an id, a manifest and Hooks, with no routes
// of its own.
type Hooked struct {
	PluginID string
	Man      Manifest
	Hooks    Hooks
}

func (p Hooked) ID() string            { return p.PluginID }
func (p Hooked) Manifest() Manifest    { return p.Man }
func (Hooked) Routes(*gin.RouterGroup) {}

func (p Hooked) Start(ctx context.Context, _ Core) error {
	if p.Hooks.Start == nil {
		return nil
	}
	return p.Hooks.Start(ctx)
}

func (p Hooked) Stop(ctx context.Context) error {
	if p.Hooks.Stop == nil {
		return nil
	}
	return p.Hooks.Stop(ctx)
}

func (p Hooked) Health() Health {
	if p.Hooks.Health == nil {
		return Health{Status: "ok", Detail: "在运行"}
	}
	return p.Hooks.Health()
}
