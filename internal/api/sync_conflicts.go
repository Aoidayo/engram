package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"git.nite07.com/nite/engram/internal/store"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type syncConflictResolutionRequest struct {
	ExpectedVersion string          `json:"expected_version"`
	Action          string          `json:"action"`
	Payload         json.RawMessage `json:"payload,omitempty"`
}

func (a *API) listSyncConflicts(c *gin.Context) {
	u, ok := CurrentUser(c)
	if !ok {
		abortError(c, http.StatusUnauthorized, CodeUnauthorized, "")
		return
	}
	var rows []store.SyncConflict
	q := a.db.WithContext(c.Request.Context()).Where("user_id = ? AND resolved_at IS NULL", u.ID).Order("created_at DESC")
	if raw := c.Query("deck_id"); raw != "" {
		id, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
			return
		}
		q = q.Where("deck_id = ?", id)
	}
	if err := q.Find(&rows).Error; err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	c.JSON(http.StatusOK, gin.H{"conflicts": rows})
}

func (a *API) resolveSyncConflict(c *gin.Context) {
	u, ok := CurrentUser(c)
	if !ok {
		abortError(c, http.StatusUnauthorized, CodeUnauthorized, "")
		return
	}
	id, err := strconv.ParseUint(c.Param("conflict_id"), 10, 64)
	if err != nil {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	var row store.SyncConflict
	if err := a.db.WithContext(c.Request.Context()).Where("id = ? AND user_id = ? AND resolved_at IS NULL", id, u.ID).First(&row).Error; err != nil {
		abortNotFound(c)
		return
	}
	var req syncConflictResolutionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid conflict resolution body")
		return
	}
	if strings.TrimSpace(req.ExpectedVersion) == "" || req.ExpectedVersion != row.RemoteVersion {
		abortError(c, http.StatusConflict, CodeVersionConflict, "conflict version changed")
		return
	}
	if req.Action != "keep_remote" {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "only keep_remote resolution is available")
		return
	}
	currentVersion, err := a.syncConflictCurrentVersion(c, row)
	if err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	if currentVersion != row.RemoteVersion {
		abortError(c, http.StatusConflict, CodeVersionConflict, "conflict version changed")
		return
	}
	now := time.Now().UTC()
	if err := a.db.WithContext(c.Request.Context()).Model(&row).Updates(map[string]any{"resolved_at": now, "updated_at": now}).Error; err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	c.JSON(http.StatusOK, gin.H{"resolved": true, "id": row.ID})
}

func (a *API) syncConflictCurrentVersion(c *gin.Context, row store.SyncConflict) (string, error) {
	switch row.Entity {
	case store.SyncEntityNote:
		var note store.Note
		err := a.db.WithContext(c.Request.Context()).Unscoped().Where("public_id = ? AND deck_id = ?", row.EntityID, row.DeckID).First(&note).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "deleted", nil
		}
		if err != nil {
			return "", err
		}
		if note.NoteTypeID == nil {
			return "", errors.New("sync conflict note has no note type")
		}
		var noteType store.NoteType
		if err := a.db.WithContext(c.Request.Context()).First(&noteType, "id = ?", *note.NoteTypeID).Error; err != nil {
			return "", err
		}
		return store.NoteRevision(&note, &noteType), nil
	case store.SyncEntityNoteType:
		var noteType store.NoteType
		err := a.db.WithContext(c.Request.Context()).Where("public_id = ? AND deck_id = ?", row.EntityID, row.DeckID).First(&noteType).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "deleted", nil
		}
		if err != nil {
			return "", err
		}
		return strconv.Itoa(noteType.Version), nil
	default:
		return row.RemoteVersion, nil
	}
}
