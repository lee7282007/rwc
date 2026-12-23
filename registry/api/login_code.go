package api

import (
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/registry/database"
	"github.com/lee7282007/rwc/registry/sms"
)

// Codes go to mainland numbers only (the SMS sender adds +86). One spelling
// per number, so that each number has one allowance.
var phonePattern = regexp.MustCompile(`^1[0-9]{10}$`)

// sendLoginCode serves both send-code routes, for the apps and the console.
// The clients show "error" to the user as it is.
func sendLoginCode(c *gin.Context, db *database.DB, sender sms.Sender) {
	var req struct {
		Phone string `json:"phone" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "phone required"})
		return
	}
	if !phonePattern.MatchString(req.Phone) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请输入 11 位手机号"})
		return
	}
	code := sms.GenerateCode()
	wait, err := db.IssueSMSCode(req.Phone, code, limitAddress(c.ClientIP()), 5*time.Minute)
	if err != nil {
		log.Printf("save login code: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save code failed"})
		return
	}
	if wait > 0 {
		c.Header("Retry-After", strconv.Itoa(int(wait.Seconds())))
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "获取验证码太频繁，请" + waitText(wait) + "后再试"})
		return
	}
	if err := sender.Send(req.Phone, code); err != nil {
		log.Printf("send login code: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "send code failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// limitAddress is the address the limits count by, or "" when it says nothing
// about the caller: a private address is a proxy that did not pass on whom it
// speaks for, and counting it would hold everyone back together. An IPv6
// customer gets a whole /64, so that is what counts.
func limitAddress(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() {
		return ""
	}
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}

func waitText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf(" %d 秒", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf(" %d 分钟", int((d+time.Minute-1)/time.Minute))
	default:
		return fmt.Sprintf(" %d 小时", int((d+time.Hour-1)/time.Hour))
	}
}
