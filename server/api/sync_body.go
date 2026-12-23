//go:build !lite

package api

import (
	"compress/gzip"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// Caps on a calendar or contacts sync body. A manifest of every event since
// 2000 is a few MB of JSON, and the phone keeps an items batch near 4 MiB, so
// these only stop a runaway or hostile body.
const (
	syncMaxWireBytes  = 32 << 20 // compressed request body
	syncMaxPlainBytes = 64 << 20 // decompressed JSON
)

// decodeSyncBody caps the body and unwraps Content-Encoding: gzip, so the
// handler binds plain JSON. Unknown encodings get 415.
func decodeSyncBody(maxWire, maxPlain int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		switch strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Encoding"))) {
		case "", "identity":
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxPlain)
		case "gzip":
			zr, err := gzip.NewReader(http.MaxBytesReader(c.Writer, c.Request.Body, maxWire))
			if err != nil {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid gzip body"})
				return
			}
			// A second cap on the decompressed side, so a small gzip bomb
			// is refused as too large instead of filling memory.
			c.Request.Body = http.MaxBytesReader(c.Writer, zr, maxPlain)
			c.Request.Header.Del("Content-Encoding")
			c.Request.ContentLength = -1
		default:
			c.AbortWithStatusJSON(http.StatusUnsupportedMediaType, gin.H{"error": "unsupported content encoding"})
			return
		}
		c.Next()
	}
}

// bindSyncJSON decodes a sync body into v; it answers 413 "body too large"
// when a cap was hit and 400 "invalid request" otherwise, and reports
// whether the handler may go on.
func bindSyncJSON(c *gin.Context, v any) bool {
	err := c.ShouldBindJSON(v)
	if err == nil {
		return true
	}
	if errors.As(err, new(*http.MaxBytesError)) {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "body too large"})
		return false
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
	return false
}
