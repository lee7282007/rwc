package api

import "github.com/gin-gonic/gin"

const deviceIDKey = "device_id"

// DeviceIdentity extracts X-Device-ID from request header and stores it in context.
func DeviceIdentity() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader("X-Device-ID")
		c.Set(deviceIDKey, id)
		c.Next()
	}
}

func getDeviceID(c *gin.Context) string {
	v, _ := c.Get(deviceIDKey)
	s, _ := v.(string)
	return s
}

// isDesktop returns true when the request comes from the desktop app (no device ID).
func isDesktop(c *gin.Context) bool {
	return getDeviceID(c) == ""
}
