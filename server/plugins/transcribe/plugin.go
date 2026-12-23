// Package transcribe is the 录音转写 plugin: whisper turns what was said in
// recordings, videos and WeChat voice messages into text, so AI tools can
// find it (rwc 核心与插件分层, step 3, 2026-11-18). Recording and
// keeping the files is backup, the core's; this is only the speech-to-text.
//
// The engine stays in package transcribe of the core for now: its worker
// reads the library's database and files, which the plugin interface does
// not give yet. The plugin owns its switch (transcribe.SetEnabled) and its
// worker's life. Off, the core takes uploads and recordings as always and
// nothing is transcribed; switched back on, the backfill catches up.
package transcribe

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/pluginhost"
	asr "github.com/lee7282007/rwc/server/transcribe"
)

// Plugin is 录音转写.
type Plugin struct {
	w       *asr.Worker
	missing []string
}

// New is the plugin around the library's worker, nil when whisper or its
// models are missing (what is, in missing). Speech-to-text is off until
// the host starts the plugin.
func New(w *asr.Worker, missing []string) *Plugin {
	asr.SetEnabled(false)
	return &Plugin{w: w, missing: missing}
}

func (p *Plugin) ID() string { return "transcribe" }

func (p *Plugin) Manifest() pluginhost.Manifest {
	return pluginhost.Manifest{
		Name:        "录音转写",
		Description: "把录音、视频和微信语音里说的话转成文字，AI 能按说过的话找到它们",
		Permissions: []string{"read:recordings", "read:photos", "exec"},
		DefaultOn:   true,
	}
}

func (p *Plugin) Routes(*gin.RouterGroup) {}

func (p *Plugin) Start(context.Context, pluginhost.Core) error {
	asr.SetEnabled(true)
	if p.w != nil {
		p.w.Start()
		go p.w.Backfill(time.Now())
	}
	return nil
}

func (p *Plugin) Stop(context.Context) error {
	asr.SetEnabled(false)
	return nil
}

func (p *Plugin) Health() pluginhost.Health {
	switch {
	case p.w == nil:
		return pluginhost.Health{Status: "degraded", Detail: "这台电脑没装语音转写工具：缺少 " + strings.Join(p.missing, "、")}
	case !asr.Enabled():
		return pluginhost.Health{Status: "ok", Detail: "没有在运行"}
	case p.w.QueueLen() > 0:
		return pluginhost.Health{Status: "ok", Detail: fmt.Sprintf("还有 %d 条等着转写", p.w.QueueLen())}
	}
	return pluginhost.Health{Status: "ok", Detail: "在运行"}
}
