//go:build !lite

package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lee7282007/rwc/server/transcribe"
)

// DictateNow turns a short spoken clip into text with this node's whisper:
// voice input in an AI conversation on the phone. Nil where whisper or its
// models are missing.
var DictateNow func(ctx context.Context, path string) (string, error)

// maxDictation bounds a clip: two minutes of speech is well under it.
const maxDictation = 25 << 20

// dictationExts are the recordings accepted, by extension; the phone sends
// AAC in an .m4a.
var dictationExts = map[string]bool{".m4a": true, ".aac": true, ".mp4": true, ".wav": true, ".mp3": true, ".ogg": true, ".webm": true}

// Dictate is POST /api/agents/dictate, a multipart "audio" file → {text}.
// The text is empty when nothing was said.
func (h *AgentsHandler) Dictate(c *gin.Context) {
	run := DictateNow
	if run == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "这台电脑不能把语音转成文字：没装 whisper 或它的模型", "code": "no_asr"})
		return
	}
	if !transcribe.Enabled() {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "录音转写插件关着。到电脑上 rwc 的 设置 › 插件 打开它，才能语音输入", "code": "asr_off"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxDictation+1<<20)
	fh, err := c.FormFile("audio")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "没收到录音", "code": "bad_request"})
		return
	}
	if fh.Size > maxDictation {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "这段录音太长了", "code": "too_large"})
		return
	}
	ext := strings.ToLower(filepath.Ext(fh.Filename))
	if !dictationExts[ext] {
		ext = ".m4a"
	}
	dir, err := os.MkdirTemp("", "rwc-dictate-")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "internal"})
		return
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "voice"+ext)
	if err := c.SaveUploadedFile(fh, src); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "internal"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Minute)
	defer cancel()
	text, err := run(ctx, src)
	if err != nil {
		if errors.Is(err, transcribe.ErrOff) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "录音转写插件关着。到电脑上 rwc 的 设置 › 插件 打开它，才能语音输入", "code": "asr_off"})
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": "转写失败：" + err.Error(), "code": "asr_failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"text": text})
}
