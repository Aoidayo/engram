//go:build engramclient && cgo

package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"git.nite07.com/nite/engram/internal/auth"
	"git.nite07.com/nite/engram/internal/decksync"
)

// EnableClientSync is registered only by the private loopback server before it starts serving.
// profileDir must be the client-owned, absolute application data directory.
func (s *Server) EnableClientSync(client decksync.Client, profileDir string) error {
	router, ok := s.handler.(*gin.Engine)
	if !ok || s.sessions == nil {
		return errors.New("missing local session router")
	}
	if !filepath.IsAbs(profileDir) {
		return errors.New("local profile directory must be absolute")
	}
	vault := localProfileStore(profileDir)
	var lock sync.Mutex
	var device struct{ session, address, key string }
	router.POST("/api/v1/client/sync", s.sessions.RequireUser(), s.sessions.CSRFMiddleware(), func(c *gin.Context) {
		if c.GetHeader("Origin") != "http://"+c.Request.Host || c.ContentType() != "application/json" {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		var q struct {
			decksync.Request
			Username, Password, Code string
			Device                   bool
			Action                   string
			Selected                 []string
		}
		if c.ShouldBindJSON(&q) != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		limit := 10 * time.Minute
		if q.Action == "exit" {
			limit = 2 * time.Second
			q.Action = "auto"
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), limit)
		defer cancel()
		c.Header("Cache-Control", "no-store")
		u, _ := auth.CurrentUser(c)
		session, ok := auth.CurrentSession(c)
		if !ok {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		// Reading the saved selection does not run a transfer. A new page may
		// start while the preceding page's keepalive transfer still owns the lock.
		if q.Action == "status" {
			result, err := runClientSync(ctx, client, u.PublicID, "status", q.Request, nil, vault)
			if err != nil {
				c.AbortWithStatus(http.StatusBadGateway)
				return
			}
			c.JSON(http.StatusOK, result)
			return
		}
		if !lock.TryLock() {
			c.AbortWithStatus(http.StatusConflict)
			return
		}
		defer lock.Unlock()
		if q.Action == "login" {
			var result syncReply
			key, e := decksync.DeviceKey(ctx, q.Address, q.AllowHTTP, q.Username, q.Password, q.Code, func(key string) error {
				q.Key, q.Deck = key, ""
				var err error
				result, err = runClientSync(ctx, client, u.PublicID, "", q.Request, nil, vault)
				if err == nil && result.Status == "account" {
					err = errors.New("local account unavailable")
				}
				return err
			})
			if errors.Is(e, decksync.ErrSecondFactor) {
				c.JSON(200, gin.H{"status": "totp"})
				return
			}
			if errors.Is(e, decksync.ErrDeviceCleanup) {
				c.JSON(200, gin.H{"status": "key_cleanup_failed"})
				return
			}
			if e != nil {
				c.JSON(200, gin.H{"status": "login_failed"})
				return
			}
			device.session, device.address, device.key = session.ID, q.Address, key
			c.JSON(http.StatusOK, result)
			return
		}
		if q.Device {
			if session.ID != device.session || q.Address != device.address || device.key == "" {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			q.Key = device.key
		}
		result, err := runClientSync(ctx, client, u.PublicID, q.Action, q.Request, q.Selected, vault)
		if err == nil && q.Action == "forget" {
			device.key = ""
		}
		if err != nil {
			c.AbortWithStatus(http.StatusBadGateway)
			return
		}
		c.JSON(http.StatusOK, result)
	})
	return nil
}

type savedProfile struct {
	Connection decksync.Request
	Selected   []string
}
type syncReply struct {
	decksync.Result
	Selected   []string `json:"selected,omitempty"`
	Address    string   `json:"address,omitempty"`
	RetryAfter int      `json:"retryAfter,omitempty"`
}
type vaultFunc func(string, int, []byte) ([]byte, error)

func runClientSync(ctx context.Context, client decksync.Client, user, action string, q decksync.Request, selected []string, vault vaultFunc) (syncReply, error) {
	var reply syncReply
	q.LocalUser = user
	switch action {
	case "forget":
		_, e := vault(user, 2, nil)
		reply.Status = "disabled"
		return reply, e
	case "status", "auto", "saved", "save_saved":
		data, e := vault(user, 0, nil)
		if e != nil {
			reply.Status = "vault_error"
			return reply, nil
		}
		if len(data) == 0 {
			reply.Status = "disabled"
			return reply, nil
		}
		var p savedProfile
		if e = json.Unmarshal(data, &p); e != nil || p.Connection.Address == "" || p.Connection.Key == "" {
			return reply, errors.New("invalid stored profile")
		}
		reply.Selected = p.Selected
		reply.Address = p.Connection.Address
		if action == "save_saved" {
			return runClientSync(ctx, client, user, "save", p.Connection, selected, vault)
		}
		if action == "saved" {
			conn := p.Connection
			conn.LocalUser = user
			conn.Deck = q.Deck
			result, e := client.Run(ctx, conn)
			reply.Result = result
			if e != nil && result.Status != "account" {
				return reply, e
			}
			return reply, nil
		}
		if len(p.Selected) == 0 {
			// A successfully connected account is useful across restarts even
			// before the user chooses any deck for automatic synchronization.
			reply.Status = "connected"
			return reply, nil
		}
		reply.Status = "enabled"
		if action == "status" {
			return reply, nil
		}
		q = p.Connection
		q.LocalUser = user
		q.BoundOnly = true
		for _, id := range p.Selected {
			if id == "" {
				return reply, errors.New("empty deck id")
			}
			q.Deck = id
			result, e := client.Run(ctx, q)
			if e != nil || result.Status != "synced" {
				reply.Status = "failed"
				var remote *decksync.RemoteError
				if errors.As(e, &remote) {
					switch remote.Status {
					case 401, 403:
						reply.Status = "reauthorize"
					case 429:
						reply.Status = "limited"
						reply.RetryAfter = remote.RetryAfter
					}
				}
				return reply, nil
			}
			reply.Pushed += result.Pushed
			reply.Pulled += result.Pulled
			reply.Conflicts += result.Conflicts
		}
		reply.Status = "synced"
		return reply, nil
	case "save":
		if len(selected) == 0 {
			return reply, errors.New("empty selection")
		}
		q.Deck = ""
	case "":
	default:
		return reply, errors.New("unknown sync action")
	}
	result, e := client.Run(ctx, q)
	reply.Result = result
	if e != nil && result.Status != "account" {
		return reply, e
	}
	if action != "save" {
		if e == nil && q.Key != "" {
			// Keep the connection across restarts as soon as it is verified.
			// Automatic synchronization stays off until decks are explicitly
			// selected and saved below.
			conn := q
			conn.Deck = ""
			conn.LocalUser = ""
			conn.BoundOnly = false
			data, marshalErr := json.Marshal(savedProfile{Connection: conn})
			if marshalErr != nil {
				return reply, marshalErr
			}
			if _, saveErr := vault(user, 1, data); saveErr != nil {
				return reply, saveErr
			}
		}
		return reply, nil
	}
	allowed := map[string]bool{}
	for _, d := range result.Decks {
		allowed[d.ID] = d.Native
	}
	for _, id := range selected {
		if !allowed[id] {
			return reply, errors.New("unbound deck")
		}
		delete(allowed, id)
	}
	data, e := json.Marshal(savedProfile{q, selected})
	if e != nil {
		return reply, e
	}
	if _, e = vault(user, 1, data); e != nil {
		reply.Status = "vault_error"
		return reply, nil
	}
	reply.Selected = selected
	reply.Address = q.Address
	reply.Status = "enabled"
	return reply, nil
}
