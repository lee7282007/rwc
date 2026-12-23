//go:build lite

package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// The server edition (go build -tags lite) leaves out the system routes and
// voice input. AuthStatus, which auth_middleware.go defines on
// SystemHandler, still needs the type to compile.
type SystemHandler struct{ authStats *AuthStats }

// Dictate is voice input, which needs whisper and the photo library's
// storage. Neither is on a server, so it answers that.
func (h *AgentsHandler) Dictate(c *gin.Context) {
	c.JSON(http.StatusNotImplemented, gin.H{"error": "unsupported", "message": "服务器版没有语音输入"})
}
