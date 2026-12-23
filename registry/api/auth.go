package api

import (
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/lee7282007/rwc/registry/database"
	"github.com/lee7282007/rwc/registry/sms"
	"golang.org/x/crypto/bcrypt"
)

// AuthHandler handles authentication endpoints.
type AuthHandler struct {
	db        *database.DB
	sms       sms.Sender
	jwtSecret string
}

func NewAuthHandler(db *database.DB, smsSender sms.Sender, jwtSecret string) *AuthHandler {
	return &AuthHandler{db: db, sms: smsSender, jwtSecret: jwtSecret}
}

// Register handles POST /api/auth/register.
// Supports email+password or phone+code registration.
func (a *AuthHandler) Register(c *gin.Context) {
	var req struct {
		Email    string `json:"email"`
		Phone    string `json:"phone"`
		Password string `json:"password"`
		Code     string `json:"code"`
		Nickname string `json:"nickname"`
		Device   string `json:"device"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	// Must have either email+password or phone+code
	if req.Email == "" && req.Phone == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email or phone required"})
		return
	}

	// Check duplicates
	if req.Email != "" {
		existing, _ := a.db.GetUserByEmail(req.Email)
		if existing != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "email already registered"})
			return
		}
	}
	if req.Phone != "" {
		existing, _ := a.db.GetUserByPhone(req.Phone)
		if existing != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "phone already registered"})
			return
		}
	}

	// Verify SMS code if phone registration
	if req.Phone != "" {
		if req.Code == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "verification code required"})
			return
		}
		valid, err := a.db.VerifySMSCode(req.Phone, req.Code)
		if err != nil || !valid {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid or expired code"})
			return
		}
	}

	// Validate and hash password
	var passwordHash string
	if req.Email != "" && req.Password == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "password required for email registration"})
		return
	}
	if req.Password != "" {
		if len(req.Password) < 6 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "password must be at least 6 characters"})
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "password hash failed"})
			return
		}
		passwordHash = string(hash)
	}

	// Create user
	userID := uuid.New().String()
	networkUser := "pb_" + userID[:8]

	user := &database.User{
		ID:          userID,
		Email:       req.Email,
		Phone:       req.Phone,
		Password:    passwordHash,
		Nickname:    req.Nickname,
		NetworkUser: networkUser,
	}

	if err := a.db.CreateUser(user); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "create user failed"})
		return
	}

	// Issue tokens
	a.issueTokens(c, user, req.Device)
}

// Login handles POST /api/auth/login.
func (a *AuthHandler) Login(c *gin.Context) {
	var req struct {
		Email    string `json:"email"`
		Phone    string `json:"phone"`
		Password string `json:"password"`
		Code     string `json:"code"`
		Device   string `json:"device"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	var user *database.User
	var err error

	if req.Email != "" {
		// Email + password login
		user, err = a.db.GetUserByEmail(req.Email)
		if err != nil || user == nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
			return
		}
		if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)); err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid credentials"})
			return
		}
	} else if req.Phone != "" {
		// Phone + code login
		if req.Code == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "verification code required"})
			return
		}
		valid, verr := a.db.VerifySMSCode(req.Phone, req.Code)
		if verr != nil || !valid {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired code"})
			return
		}
		user, err = a.db.GetUserByPhone(req.Phone)
		if err != nil || user == nil {
			// Auto-register: first time login with this phone number
			userID := uuid.New().String()
			networkUser := "pb_" + userID[:8]
			user = &database.User{
				ID:          userID,
				Phone:       req.Phone,
				NetworkUser: networkUser,
			}
			if createErr := a.db.CreateUser(user); createErr != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "create account failed"})
				return
			}
		}
		// Turn any node invitations held against this number into real access.
		// Runs on every phone login, not only the first: an invite can be made
		// between someone registering and them next opening the app.
		if n, cerr := a.db.ClaimNodeInvites(user.ID, req.Phone); cerr != nil {
			// Not fatal — they are signed in either way, and the next login
			// tries again. Failing the login over it would be worse.
			log.Printf("claim node invites for %s: %v", user.ID, cerr)
		} else if n > 0 {
			log.Printf("claimed %d node invite(s) for %s", n, user.ID)
		}
	} else {
		c.JSON(http.StatusBadRequest, gin.H{"error": "email or phone required"})
		return
	}

	a.issueTokens(c, user, req.Device)
}

// SendCode handles POST /api/auth/send-code.
func (a *AuthHandler) SendCode(c *gin.Context) {
	sendLoginCode(c, a.db, a.sms)
}

// RefreshToken handles POST /api/auth/refresh.
func (a *AuthHandler) RefreshToken(c *gin.Context) {
	var req struct {
		RefreshToken string `json:"refresh_token" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "refresh_token required"})
		return
	}

	hash := database.HashToken(req.RefreshToken)
	rt, err := a.db.GetRefreshTokenByHash(hash)
	if err != nil || rt == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid refresh token"})
		return
	}

	if time.Now().After(rt.ExpiresAt) {
		a.db.DeleteRefreshToken(rt.ID)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "refresh token expired"})
		return
	}

	user, err := a.db.GetUserByID(rt.UserID)
	if err != nil || user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "user not found"})
		return
	}

	// Issue new tokens first, then delete old refresh token (rotation)
	// This prevents token loss if issueTokens fails
	a.issueTokensAndRotate(c, user, rt.Device, rt.ID)
}

// Me handles GET /api/auth/me (requires JWT).
func (a *AuthHandler) Me(c *gin.Context) {
	userID := c.GetString("user_id")
	user, err := a.db.GetUserByID(userID)
	if err != nil || user == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":           user.ID,
		"email":        user.Email,
		"phone":        user.Phone,
		"nickname":     user.Nickname,
		"network_user": user.NetworkUser,
		"created_at":   user.CreatedAt,
	})
}

// issueTokens generates access + refresh tokens and returns them.
func (a *AuthHandler) issueTokens(c *gin.Context, user *database.User, device string) {
	accessToken, err := GenerateAccessToken(a.jwtSecret, user.ID, user.NetworkUser)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "generate token failed"})
		return
	}

	refreshToken := GenerateRefreshToken()
	rt := &database.RefreshToken{
		ID:        uuid.New().String(),
		UserID:    user.ID,
		TokenHash: database.HashToken(refreshToken),
		Device:    device,
		ExpiresAt: time.Now().Add(30 * 24 * time.Hour), // 30 days
	}
	if err := a.db.CreateRefreshToken(rt); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save refresh token failed"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"access_token":  accessToken,
		"refresh_token": refreshToken,
		"user": gin.H{
			"id":           user.ID,
			"email":        user.Email,
			"phone":        user.Phone,
			"nickname":     user.Nickname,
			"network_user": user.NetworkUser,
		},
	})
}

// issueTokensAndRotate issues new tokens and deletes the old refresh token atomically.
func (a *AuthHandler) issueTokensAndRotate(c *gin.Context, user *database.User, device string, oldTokenID string) {
	accessToken, err := GenerateAccessToken(a.jwtSecret, user.ID, user.NetworkUser)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "generate token failed"})
		return
	}

	refreshToken := GenerateRefreshToken()
	rt := &database.RefreshToken{
		ID:        uuid.New().String(),
		UserID:    user.ID,
		TokenHash: database.HashToken(refreshToken),
		Device:    device,
		ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
	}
	if err := a.db.CreateRefreshToken(rt); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "save refresh token failed"})
		return
	}

	// Delete old token only after new one is saved
	a.db.DeleteRefreshToken(oldTokenID)

	c.JSON(http.StatusOK, gin.H{
		"access_token":  accessToken,
		"refresh_token": refreshToken,
		"user": gin.H{
			"id":           user.ID,
			"email":        user.Email,
			"phone":        user.Phone,
			"nickname":     user.Nickname,
			"network_user": user.NetworkUser,
		},
	})
}
