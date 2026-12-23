//go:build engramclient || wailsclient

package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/api"
	"git.nite07.com/nite/engram/internal/auth"
	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/store"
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
			Resolution               decksync.ConflictResolution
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
		if q.Action == "conflicts" || q.Action == "resolve_conflict" {
			conn, err := clientConflictConnection(vault, u.PublicID, q.Deck)
			if err != nil {
				writeClientConflictError(c, err)
				return
			}
			if q.Action == "conflicts" {
				rows, err := client.ListConflicts(ctx, conn)
				if err != nil {
					writeClientConflictError(c, err)
					return
				}
				c.JSON(http.StatusOK, gin.H{"conflicts": rows})
				return
			}
			if err := client.ResolveConflict(ctx, conn, q.Resolution); err != nil {
				writeClientConflictError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"resolved": true})
			return
		}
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
	Reports    []decksync.DeckReport
}
type syncReply struct {
	decksync.Result
	Selected     []string        `json:"selected,omitempty"`
	Address      string          `json:"address,omitempty"`
	RetryAfter   int             `json:"retryAfter,omitempty"`
	LocalChanges map[string]bool `json:"local_changes,omitempty"`
}
type vaultFunc func(string, int, []byte) ([]byte, error)

func clientConflictConnection(vault vaultFunc, user, deck string) (decksync.Request, error) {
	raw, err := vault(user, 0, nil)
	if err != nil {
		return decksync.Request{}, err
	}
	if len(raw) == 0 {
		return decksync.Request{}, decksync.ErrReplicaUnavailable
	}
	var profile savedProfile
	if err := json.Unmarshal(raw, &profile); err != nil {
		return decksync.Request{}, err
	}
	conn := profile.Connection
	conn.LocalUser, conn.Deck = user, deck
	return conn, nil
}

func writeClientConflictError(c *gin.Context, err error) {
	status, code := http.StatusBadGateway, api.CodeInternal
	var remote *decksync.RemoteError
	switch {
	case errors.Is(err, store.ErrCardRemovalUnconfirmed), errors.As(err, &remote) && remote.Code == api.CodeCardRemovalUnconfirmed:
		status, code = http.StatusConflict, api.CodeCardRemovalUnconfirmed
	case errors.Is(err, store.ErrNoteTypeInUse), errors.As(err, &remote) && remote.Code == api.CodeNoteTypeInUse:
		status, code = http.StatusConflict, api.CodeNoteTypeInUse
	case errors.Is(err, store.ErrNoteTypePurgeUnconfirmed), errors.As(err, &remote) && remote.Code == api.CodeNoteTypePurgeUnconfirmed:
		status, code = http.StatusConflict, api.CodeNoteTypePurgeUnconfirmed
	case errors.Is(err, store.ErrVersionConflict), errors.As(err, &remote) && remote.Status == http.StatusConflict:
		status, code = http.StatusConflict, api.CodeVersionConflict
	case errors.Is(err, store.ErrSyncInputInvalid), errors.As(err, &remote) && remote.Status == http.StatusBadRequest:
		status, code = http.StatusBadRequest, api.CodeInvalidRequest
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, decksync.ErrReplicaUnavailable), errors.As(err, &remote) && remote.Status == http.StatusNotFound:
		status, code = http.StatusNotFound, api.CodeNotFound
	case errors.As(err, &remote) && remote.Status == http.StatusForbidden:
		status, code = http.StatusForbidden, api.CodeForbidden
	case errors.As(err, &remote) && remote.Status == http.StatusUnauthorized:
		status, code = http.StatusUnauthorized, api.CodeUnauthorized
	}
	apiAuthError(c, status, code, api.ErrorMessage(c.Request.Context(), code))
}

// Compare against the newest acknowledged local checkpoint for each replica.
func compareLocalSyncVersions(ctx context.Context, client decksync.Client, user string, reports []decksync.DeckReport) map[string]bool {
	if !slices.ContainsFunc(reports, func(report decksync.DeckReport) bool { return report.LocalCheckpoint != nil }) {
		return nil
	}
	versions, err := client.LocalSyncVersions(ctx, user)
	if err != nil {
		return nil
	}
	changes := make(map[string]bool)
	latest := make(map[string]time.Time)
	for _, report := range reports {
		if report.LastSuccess == nil || report.LocalCheckpoint == nil || !report.LastSuccess.After(latest[report.ID]) {
			continue
		}
		if version, ok := versions[report.LocalID]; ok {
			latest[report.ID] = *report.LastSuccess
			changes[report.ID] = version != *report.LocalCheckpoint
		}
	}
	return changes
}

func runClientSync(ctx context.Context, client decksync.Client, user, action string, q decksync.Request, selected []string, vault vaultFunc) (syncReply, error) {
	var reply syncReply
	q.LocalUser = user
	switch action {
	case "forget":
		_, e := vault(user, 2, nil)
		reply.Status = "disabled"
		return reply, e
	case "status", "auto", "manual", "saved", "save_saved":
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
		reply.Reports = p.Reports
		if action == "status" {
			reply.LocalChanges = compareLocalSyncVersions(ctx, client, user, p.Reports)
		}
		for i := range p.Reports {
			if p.Reports[i].Mode == "" {
				p.Reports[i].Mode = "auto"
			}
		}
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
		targets := p.Selected
		if action == "manual" {
			targets = selected
		}
		if len(targets) == 0 {
			// A successfully connected account is useful across restarts even
			// before the user chooses any deck for automatic synchronization.
			reply.Status = "connected"
			return reply, nil
		}
		reply.Status = "enabled"
		if action == "status" {
			return reply, nil
		}
		if slices.ContainsFunc(targets, func(id string) bool { return strings.TrimSpace(id) == "" }) {
			return reply, errors.New("empty deck id")
		}
		q = p.Connection
		q.LocalUser = user
		q.BoundOnly = true
		reply.Status = "synced"
		reply.Reports = nil
		removed := make(map[string]bool)
		seen := make(map[string]bool, len(targets))
		// A write during the transfer may have missed its snapshot. Capture the
		// checkpoint before transferring so the comparison stays conservative.
		before, _ := client.LocalSyncVersions(ctx, user)
		for _, id := range targets {
			if seen[id] {
				continue
			}
			seen[id] = true
			q.Deck = id
			result, e := client.Run(ctx, q)
			if result.Decks != nil {
				reply.Decks = result.Decks
			}
			report := decksync.DeckReport{ID: id, Mode: action, Status: "complete", Pulled: result.Pulled, Pushed: result.Pushed, Conflicts: result.Conflicts, Pending: result.Pending, Skipped: result.Skipped}
			reply.Pushed += result.Pushed
			reply.Pulled += result.Pulled
			reply.Conflicts += result.Conflicts
			reply.Pending += result.Pending
			reply.Skipped += result.Skipped
			switch {
			case action == "auto" && errors.Is(e, decksync.ErrReplicaUnavailable):
				removed[id] = true
				continue
			case errors.Is(e, decksync.ErrDeckUnavailable), errors.Is(e, decksync.ErrReplicaUnavailable):
				report.Status, report.Reason = "skipped", "unavailable"
			case result.Status == "legacy":
				report.Status, report.Reason = "skipped", "legacy"
			case e != nil || result.Status != "synced":
				report.Status, report.Reason = "failed", "failed"
				if errors.Is(e, context.DeadlineExceeded) {
					report.Reason = "timeout"
				}
				var remote *decksync.RemoteError
				if errors.As(e, &remote) {
					switch remote.Status {
					case 401:
						report.Reason = "reauthorize"
						reply.Status = "reauthorize"
					case 403:
						if len(result.Decks) == 0 {
							report.Reason = "reauthorize"
							reply.Status = "reauthorize"
						} else {
							report.Status, report.Reason = "skipped", "forbidden"
						}
					case 429:
						report.Reason = "limited"
						reply.Status = "limited"
						reply.RetryAfter = remote.RetryAfter
					}
				}
				if report.Status == "failed" && reply.Status == "synced" {
					reply.Status = "failed"
				}
			case result.Conflicts > 0:
				report.Status, report.Reason = "conflicts", "conflicts"
				if result.MediaConflict {
					report.Reason = "media_conflict"
				}
			case result.Skipped > 0 || result.Pending > 0:
				report.Status, report.Reason = "pending", "pending"
			}
			if i := slices.IndexFunc(p.Reports, func(previous decksync.DeckReport) bool {
				return previous.ID == id && previous.Mode == action
			}); i >= 0 {
				report.LastSuccess = p.Reports[i].LastSuccess
				report.LocalCheckpoint = p.Reports[i].LocalCheckpoint
				report.LocalID = p.Reports[i].LocalID
				p.Reports = slices.Delete(p.Reports, i, i+1)
			}
			if i := slices.IndexFunc(result.Decks, func(deck decksync.Deck) bool { return deck.ID == id }); i >= 0 {
				localID := result.Decks[i].LocalID
				if localID != report.LocalID {
					report.LastSuccess = nil
					report.LocalCheckpoint = nil
				}
				report.LocalID = localID
			}
			now := time.Now().UTC()
			report.FinishedAt = &now
			if report.Status == "complete" {
				report.LastSuccess = &now
				report.LocalCheckpoint = nil
				if version, ok := before[report.LocalID]; ok {
					report.LocalCheckpoint = &version
				}
			}
			p.Reports = append(p.Reports, report)
			reply.Reports = append(reply.Reports, report)
			if reply.Status == "reauthorize" || reply.Status == "limited" || ctx.Err() != nil {
				break
			}
		}
		if len(removed) > 0 {
			p.Selected = slices.DeleteFunc(p.Selected, func(id string) bool { return removed[id] })
			reply.Selected = p.Selected
			if len(p.Selected) == 0 {
				reply.Status = "connected"
			}
		}
		p.Reports = slices.DeleteFunc(p.Reports, func(report decksync.DeckReport) bool { return removed[report.ID] })
		reply.LocalChanges = compareLocalSyncVersions(ctx, client, user, p.Reports)
		if reply.Status == "connected" {
			reply.Reports = p.Reports
		}
		data, e = json.Marshal(p)
		if e != nil {
			return reply, e
		}
		if _, e = vault(user, 1, data); e != nil {
			reply.Status = "vault_error"
		}
		return reply, nil
	case "save":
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
		allowed[d.ID] = d.Downloaded
	}
	for _, id := range selected {
		if !allowed[id] {
			return reply, errors.New("unbound deck")
		}
		delete(allowed, id)
	}
	profile := savedProfile{Connection: q, Selected: selected}
	if previousData, readErr := vault(user, 0, nil); readErr != nil {
		reply.Status = "vault_error"
		return reply, nil
	} else if len(previousData) > 0 {
		var previous savedProfile
		if json.Unmarshal(previousData, &previous) == nil && previous.Connection.Address == q.Address && previous.Connection.Key == q.Key {
			profile.Reports = previous.Reports
		}
	}
	data, e := json.Marshal(profile)
	if e != nil {
		return reply, e
	}
	if _, e = vault(user, 1, data); e != nil {
		reply.Status = "vault_error"
		return reply, nil
	}
	reply.Selected = selected
	reply.Reports = profile.Reports
	reply.LocalChanges = compareLocalSyncVersions(ctx, client, user, profile.Reports)
	reply.Address = q.Address
	reply.Status = "enabled"
	if len(selected) == 0 {
		reply.Status = "connected"
	}
	return reply, nil
}
