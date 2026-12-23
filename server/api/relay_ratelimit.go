//go:build !lite

package api

import (
	"context"
	"io"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

// relayUploadBytesPerSec caps how fast the node ingests a single relay upload.
// The relay path runs phone -> VPS -> tunnel -> node; throttling the node's
// read applies TCP backpressure back through the tunnel (and, with request
// buffering off at nginx, all the way to the phone), so the VPS relay is never
// saturated by one node. LAN-direct and P2P uploads are never marked and stay
// at full speed.
const relayUploadBytesPerSec = 1 * 1024 * 1024 // 1 MB/s

// RelayRateLimit throttles the request body of uploads the client marked as
// going over the relay (header "X-Relay: 1"). Requests without the header —
// LAN-direct and P2P — are untouched.
func RelayRateLimit(bytesPerSec int) gin.HandlerFunc {
	return func(c *gin.Context) {
		if bytesPerSec > 0 && c.GetHeader("X-Relay") == "1" && c.Request.Body != nil {
			c.Request.Body = &throttledBody{
				ReadCloser: c.Request.Body,
				lim:        rate.NewLimiter(rate.Limit(bytesPerSec), bytesPerSec),
				ctx:        c.Request.Context(),
			}
		}
		c.Next()
	}
}

// throttledBody paces reads of the underlying body to the limiter's rate, which
// backpressures the sender over TCP.
type throttledBody struct {
	io.ReadCloser
	lim *rate.Limiter
	ctx context.Context
}

func (t *throttledBody) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	if n > 0 {
		// Block until the limiter has enough tokens for the bytes just read.
		if werr := t.lim.WaitN(t.ctx, n); werr != nil && err == nil {
			return n, werr
		}
	}
	return n, err
}
