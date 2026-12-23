//go:build !lite

package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lee7282007/rwc/server/config"
	"github.com/lee7282007/rwc/server/database"
	"github.com/lee7282007/rwc/server/model"
	"github.com/lee7282007/rwc/server/registry"
)

// The node's users (用户管理). The registry keeps the roster; the node
// follows it, so inviting gives a name to share with and removing ends
// access here, whichever app or web page it was done from.

const nodeUsersSyncEvery = 10 * time.Minute

// nodeUsersSoon wakes KeepNodeUsersSynced before its time: someone just
// joined, and should have a name before anyone looks for them.
var nodeUsersSoon = make(chan struct{}, 1)

func syncNodeUsersSoon() {
	select {
	case nodeUsersSoon <- struct{}{}:
	default:
	}
}

// RequireNodeUser refuses accounts that are not users of this node.
//
// A verified token only says who someone is. Without this, any 任我存 account
// could back up to this node through the relay, and a removed user's phone
// would go on as before on its account token.
//
// Registering a device stays open: the registry is asked there whether the
// account belongs, which is how a newly invited user first gets in. A request
// that verified nobody is RequireAuth's business.
func RequireNodeUser(db *database.DB, cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		scope := photoScope(c, cfg.UserID)
		if cfg.UserID == "" || scope == "" ||
			c.FullPath() == "/api/devices/register" || enforcementExempt[c.Request.URL.Path] {
			c.Next()
			return
		}
		ok, err := db.IsNodeUser(scope)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "user check failed"})
			return
		}
		if !ok {
			c.AbortWithStatusJSON(http.StatusForbidden,
				gin.H{"error": "你不是这台备份电脑的用户", "code": "not_node_user"})
			return
		}
		c.Next()
	}
}

// AdminOnly refuses a verified user who is not the node's owner. What
// verified nobody is let through as before: with enforcement on it never
// gets here.
func AdminOnly(cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if photoScope(c, cfg.UserID) != "" {
			c.AbortWithStatusJSON(http.StatusForbidden,
				gin.H{"error": "只有管理员能这样做", "code": "not_owner"})
			return
		}
		c.Next()
	}
}

// userName is what to call an account, never empty for a real one.
func userName(names map[string]string, userID string) string {
	if userID == "" {
		return ""
	}
	if n := names[userID]; n != "" {
		return n
	}
	short := userID
	if len(short) > 6 {
		short = short[:6]
	}
	return "用户 " + short
}

// attachOwnerNames says whose photo each is, where it is not me's own. Most
// pages hold only the caller's photos and cost no query.
func attachOwnerNames(db *database.DB, photos []*model.Photo, me string) {
	var names map[string]string
	for _, p := range photos {
		if p.OwnerUserID == "" || p.OwnerUserID == me {
			continue
		}
		if names == nil {
			var err error
			if names, err = db.NodeUserNames(); err != nil {
				log.Printf("user names: %v", err)
				names = map[string]string{}
			}
		}
		p.OwnerName = userName(names, p.OwnerUserID)
	}
}

type UsersHandler struct {
	db  *database.DB
	cfg *config.Config
}

type nodeUserView struct {
	UserID string `json:"user_id"`
	Name   string `json:"name"`
	Admin  bool   `json:"admin"`
	Me     bool   `json:"me"`
}

// List handles GET /api/system/users: who an album can be shared with. Every
// user of the node may ask; phone numbers are masked by the registry.
func (h *UsersHandler) List(c *gin.Context) {
	users, err := h.db.ListNodeUsers()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "list users failed"})
		return
	}
	me := ownScope(c, h.cfg.UserID)
	out := make([]nodeUserView, 0, len(users))
	for _, u := range users {
		out = append(out, nodeUserView{
			UserID: u.UserID,
			Name:   userName(map[string]string{u.UserID: u.Name}, u.UserID),
			Admin:  u.UserID == h.cfg.UserID,
			Me:     u.UserID == me,
		})
	}
	c.JSON(http.StatusOK, gin.H{"users": out})
}

// Sync handles POST /api/system/users/sync: read the roster now, after the
// owner's app changed it. The caller's own token stands in when the node's
// has gone stale.
func (h *UsersHandler) Sync(c *gin.Context) {
	err := syncNodeUsers(h.db, h.cfg, h.cfg.AccessToken)
	if err != nil {
		if token := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "); token != "" && token != h.cfg.AccessToken {
			err = syncNodeUsers(h.db, h.cfg, token)
		}
	}
	if err != nil {
		log.Printf("node users: %v", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "暂时读不到用户名单"})
		return
	}
	h.List(c)
}

func syncNodeUsers(db *database.DB, cfg *config.Config, token string) error {
	if cfg.UserID == "" || cfg.NodeID == "" || cfg.RegistryURL == "" {
		return errors.New("node is not bound to an account")
	}
	if token == "" {
		return errors.New("no account token")
	}
	asOf := time.Now()
	roster, err := registry.NewClient(cfg.RegistryURL).NodeRoster(token, cfg.NodeID)
	if err != nil {
		return err
	}
	users := make([]database.NodeUser, 0, len(roster))
	for _, m := range roster {
		name := m.Nickname
		if name == "" {
			name = m.Phone
		}
		users = append(users, database.NodeUser{UserID: m.UserID, Name: name})
	}
	gone, err := db.SyncNodeUsers(cfg.UserID, users, asOf)
	if err != nil {
		return err
	}
	if len(gone) > 0 {
		log.Printf("node users: %d removed from this node", len(gone))
	}
	_, err = db.EnsureAllUsersAlbum(cfg.UserID)
	return err
}

// KeepNodeUsersSynced follows the registry's roster until ctx ends. The
// registry being out of reach changes nothing: everyone keeps their access.
func KeepNodeUsersSynced(ctx context.Context, db *database.DB, cfg *config.Config) {
	if cfg.UserID == "" {
		return
	}
	failing := false
	for {
		err := syncNodeUsers(db, cfg, cfg.AccessToken)
		if err != nil && !failing {
			log.Printf("node users: cannot read the roster, keeping the last one: %v", err)
		}
		failing = err != nil
		// Soon again after a failure: at login the network, or this node's own
		// registration, may be a moment behind.
		wait := nodeUsersSyncEvery
		if failing {
			wait = time.Minute
		}
		select {
		case <-ctx.Done():
			return
		case <-nodeUsersSoon:
		case <-time.After(wait):
		}
	}
}
