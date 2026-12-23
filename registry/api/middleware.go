package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// JWTAuth returns a gin middleware that validates JWT Bearer tokens.
// On success, sets "user_id" and "network_user" in the gin context.
func JWTAuth(jwtSecret string) gin.HandlerFunc {
	return func(c *gin.Context) {
		auth := c.GetHeader("Authorization")
		if auth == "" || !strings.HasPrefix(auth, "Bearer ") {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing authorization"})
			return
		}

		tokenStr := strings.TrimPrefix(auth, "Bearer ")
		claims, err := ValidateAccessToken(jwtSecret, tokenStr)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid token: " + err.Error()})
			return
		}

		c.Set("user_id", claims.UserID)
		c.Set("network_user", claims.NetworkUser)
		c.Next()
	}
}
