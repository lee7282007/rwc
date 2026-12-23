//go:build !lite

package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/storage"
	"github.com/skip2/go-qrcode"
)

//go:embed templates/setup.html
var setupFS embed.FS

var setupTmpl = template.Must(template.ParseFS(setupFS, "templates/setup.html"))

// Node address and connection state, set by main.go.
var (
	tsInfoMu      sync.RWMutex
	tsNodeAddress string
	tsState       string // "connecting", "connected", "error", ""
	tsLastError   string
	tsLogs        []NetLogEntry
)

const maxNetLogs = 200

type NetLogEntry struct {
	Time string `json:"time"`
	Msg  string `json:"msg"`
}

func SetNodeAddress(address string) {
	tsInfoMu.Lock()
	defer tsInfoMu.Unlock()
	tsNodeAddress = address
}

func GetNodeAddress() string {
	tsInfoMu.RLock()
	defer tsInfoMu.RUnlock()
	return tsNodeAddress
}

func SetNodeConnectionState(state, lastError string) {
	tsInfoMu.Lock()
	defer tsInfoMu.Unlock()
	tsState = state
	tsLastError = lastError
}

func GetNodeConnectionState() (string, string) {
	tsInfoMu.RLock()
	defer tsInfoMu.RUnlock()
	return tsState, tsLastError
}

// AppendNetLog adds a timestamped log entry to the network log buffer.
func AppendNetLog(msg string) {
	tsInfoMu.Lock()
	defer tsInfoMu.Unlock()
	entry := NetLogEntry{
		Time: time.Now().Format("15:04:05.000"),
		Msg:  msg,
	}
	tsLogs = append(tsLogs, entry)
	if len(tsLogs) > maxNetLogs {
		tsLogs = tsLogs[len(tsLogs)-maxNetLogs:]
	}
}

// GetNetLogs returns a copy of the network log entries.
func GetNetLogs() []NetLogEntry {
	tsInfoMu.RLock()
	defer tsInfoMu.RUnlock()
	out := make([]NetLogEntry, len(tsLogs))
	copy(out, tsLogs)
	return out
}

type SetupHandler struct {
	db    *database.DB
	store *storage.Storage
	cfg   *config.Config
}

// qrPayload — simplified QR content. Only pairing info, no addresses.
type qrPayload struct {
	ID        string `json:"id"` // Instance UUID
	Token     string `json:"k"`  // HMAC token (changes every 30s)
	Timestamp int64  `json:"t"`  // Time window
}

func (h *SetupHandler) Page(c *gin.Context) {
	photoCount, _ := h.db.PhotoCount()
	_, _, free, _ := h.store.DiskUsage()

	data := map[string]interface{}{
		"PhotoCount":  photoCount,
		"DiskFree":    formatBytes(free),
		"NodeAddress": GetNodeAddress(),
	}

	c.Header("Content-Type", "text/html; charset=utf-8")
	setupTmpl.Execute(c.Writer, data)
}

func (h *SetupHandler) QRPayload(c *gin.Context) {
	c.JSON(http.StatusOK, h.buildQRPayload())
}

func (h *SetupHandler) QRCode(c *gin.Context) {
	payload := h.buildQRPayload()

	jsonData, _ := json.Marshal(payload)
	png, err := qrcode.Encode(string(jsonData), qrcode.Medium, 280)
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}

	c.Data(http.StatusOK, "image/png", png)
}

func (h *SetupHandler) buildQRPayload() qrPayload {
	window := time.Now().Unix() / 30
	return qrPayload{
		ID:        h.cfg.InstanceID,
		Token:     GenerateQRToken(h.cfg.PairingSecret, window),
		Timestamp: window,
	}
}

// GenerateQRToken produces an HMAC-SHA256 hex token for the given secret and time window.
func GenerateQRToken(secret string, window int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(window, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

func formatBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
