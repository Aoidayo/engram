package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/store"
)

type syncResolution struct {
	decksync.ConflictChoice
	Entity      string `json:"entity"`
	EntityID    string `json:"entity_id"`
	OperationID string `json:"operation_id,omitempty"`
}

type syncReceipt struct {
	Request       string
	State         decksync.ConflictState
	ReviewedLocal string
}

type syncConflictView struct {
	store.SyncConflict
	PreviewDeckID string            `json:"preview_deck_id"`
	FieldNames    map[string]string `json:"field_names,omitempty"`
}

func (a *API) listSyncConflicts(c *gin.Context) {
	u, _ := CurrentUser(c)
	ctx := c.Request.Context()
	rows := make([]store.SyncConflict, 0)
	q := a.db.WithContext(ctx).Where("user_id = ? AND resolved_at IS NULL AND stream = ?", u.ID, store.SyncStreamContent).Order("created_at DESC, id DESC")
	if raw := c.Query("deck_id"); raw != "" {
		id, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
			return
		}
		q = q.Where("deck_id = ?", id)
	}
	if err := q.Find(&rows).Error; err != nil {
		a.writeSyncResolutionError(c, err)
		return
	}
	visible := make([]syncConflictView, 0, len(rows))
	for _, row := range rows {
		deck, _, err := a.access.RequireRole(ctx, row.DeckID, u.ID, store.RoleReader)
		if err != nil {
			continue
		}
		state, _, nt, err := readConflictState(a.db.WithContext(ctx), row.DeckID, row.Entity, row.EntityID, false)
		if err != nil {
			a.writeSyncResolutionError(c, err)
			return
		}
		row.RemoteVersion, row.RemotePayload = state.Version, string(state.Payload)
		names, err := conflictFieldNames(a.db.WithContext(ctx), row.DeckID, row.Entity, nt, json.RawMessage(row.LocalPayload))
		if err != nil {
			a.writeSyncResolutionError(c, err)
			return
		}
		visible = append(visible, syncConflictView{SyncConflict: row, PreviewDeckID: deck.PublicID, FieldNames: names})
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"conflicts": visible})
}

func validConflictEntity(entity, id string) bool {
	return (entity == store.SyncEntityNote || entity == store.SyncEntityNoteType) && uuid.Validate(id) == nil
}

func (a *API) getDeckConflictState(c *gin.Context) {
	deck, _, ok := a.syncDeckAndStream(c, store.SyncStreamContent)
	if !ok {
		return
	}
	entity, id := c.Param("entity"), c.Param("entity_id")
	if !validConflictEntity(entity, id) {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	db := a.db.WithContext(c.Request.Context())
	state, _, nt, err := readConflictState(db, deck.ID, entity, id, false)
	if err != nil {
		a.writeSyncResolutionError(c, err)
		return
	}
	state.FieldNames, err = conflictFieldNames(db, deck.ID, entity, nt, nil)
	if err != nil {
		a.writeSyncResolutionError(c, err)
		return
	}
	if key, ok := CurrentAPIKey(c); ok {
		var decision store.SyncConflict
		err := a.db.WithContext(c.Request.Context()).Where("user_id = ? AND deck_id = ? AND stream = ? AND entity = ? AND entity_id = ? AND device_id = ? AND resolved_at IS NOT NULL AND resolution_json <> ''",
			key.UserID, deck.ID, store.SyncStreamContent, entity, id, store.SyncDeviceForKey(key.PublicID)).Order("resolved_at DESC, id DESC").Take(&decision).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			a.writeSyncResolutionError(c, err)
			return
		}
		var receipt syncReceipt
		if err == nil && json.Unmarshal([]byte(decision.ResolutionJSON), &receipt) == nil && receipt.ReviewedLocal != "" && receipt.State.Version == state.Version {
			state.OperationID = receipt.State.OperationID
			state.ReviewedLocal = json.RawMessage(receipt.ReviewedLocal)
			state.ConfirmCardRemoval = receipt.State.ConfirmCardRemoval
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, state)
}

func (a *API) resolveSyncConflict(c *gin.Context) {
	u, _ := CurrentUser(c)
	ctx := c.Request.Context()
	id, err := strconv.ParseUint(c.Param("conflict_id"), 10, 64)
	if err != nil {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	var row store.SyncConflict
	if err := a.db.WithContext(ctx).Where("id = ? AND user_id = ? AND stream = ?", id, u.ID, store.SyncStreamContent).Take(&row).Error; err != nil {
		a.writeSyncResolutionError(c, err)
		return
	}
	deck, err := a.RequireDeckRole(ctx, u.ID, row.DeckID, store.RoleEditor)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	var req syncResolution
	if c.ShouldBindJSON(&req) != nil {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	req.Entity, req.EntityID, req.OperationID = row.Entity, row.EntityID, ""
	if req.Action == decksync.KeepLocal {
		req.Payload = json.RawMessage(row.LocalPayload)
	}
	a.finishSyncConflict(c, u.ID, deck.ID, id, row.DeviceID, req)
}

func (a *API) resolveDeckConflict(c *gin.Context) {
	deck, u, ok := a.syncDeckAndStream(c, store.SyncStreamContent)
	if !ok {
		return
	}
	if _, err := a.RequireDeckRole(c.Request.Context(), u.ID, deck.ID, store.RoleEditor); err != nil {
		writeServiceError(c, err)
		return
	}
	key, ok := CurrentAPIKey(c)
	if !ok {
		abortError(c, http.StatusForbidden, CodeForbidden, "")
		return
	}
	var req syncResolution
	if c.ShouldBindJSON(&req) != nil || uuid.Validate(req.OperationID) != nil {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	a.finishSyncConflict(c, u.ID, deck.ID, 0, store.SyncDeviceForKey(key.PublicID), req)
}

func (a *API) finishSyncConflict(c *gin.Context, userID, deckID, conflictID uint64, device string, req syncResolution) {
	if !validConflictEntity(req.Entity, req.EntityID) || !req.ConflictChoice.Valid() {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	ctx := c.Request.Context()
	var state decksync.ConflictState
	err := a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize resolutions for the same deck, including retries without a prior conflict row.
		var deck store.Deck
		decks := tx
		if tx.Dialector.Name() == "postgres" {
			decks = decks.Clauses(clause.Locking{Strength: "NO KEY UPDATE"})
		}
		if err := decks.Select("id").Take(&deck, deckID).Error; err != nil {
			return err
		}
		var row store.SyncConflict
		q := tx.Where("user_id = ? AND deck_id = ? AND stream = ?", userID, deckID, store.SyncStreamContent)
		if conflictID != 0 {
			q = q.Where("id = ?", conflictID)
		} else {
			q = q.Where("device_id = ? AND operation_id = ?", device, req.OperationID)
		}
		err := q.Take(&row).Error
		if err != nil && (conflictID != 0 || !errors.Is(err, gorm.ErrRecordNotFound)) {
			return err
		}
		current, note, nt, err := readConflictState(tx, deckID, req.Entity, req.EntityID, true)
		if err != nil {
			return err
		}
		request, err := json.Marshal(req)
		if err != nil {
			return err
		}
		if row.ResolvedAt != nil {
			var receipt syncReceipt
			if json.Unmarshal([]byte(row.ResolutionJSON), &receipt) != nil || receipt.Request != string(request) ||
				current.Version != receipt.State.Version {
				return store.ErrVersionConflict
			}
			state = receipt.State
			return nil
		}
		if current.Version != req.ExpectedVersion || (row.ID != 0 && conflictID == 0) {
			return store.ErrVersionConflict
		}
		state = current
		if req.Action != decksync.KeepRemote {
			writeCtx := store.WithSyncChanges(store.WithActor(ctx, userID), store.SyncServerDeviceID)
			if err := applyConflictChoice(writeCtx, tx, userID, deckID, req, note, nt); err != nil {
				return err
			}
			state, _, _, err = readConflictState(tx, deckID, req.Entity, req.EntityID, false)
			if err != nil {
				return err
			}
		}
		// The replica can skip older events for this entity until it observes this decision.
		state.OperationID = uuid.NewString()
		state.ConfirmCardRemoval = req.ConfirmCardRemoval
		op := store.SyncOpUpsert
		if state.Version == "deleted" {
			op = store.SyncOpDelete
		}
		if _, _, err := a.syncStore.RecordChange(ctx, tx, store.SyncChangeInput{
			DeckID: deckID, Stream: store.SyncStreamContent, Entity: req.Entity, EntityID: req.EntityID,
			Version: state.Version, Op: op, PayloadJSON: string(state.Payload), DeviceID: store.SyncResolutionDeviceID, OperationID: state.OperationID,
		}); err != nil {
			return err
		}
		receipt, err := json.Marshal(syncReceipt{Request: string(request), State: state, ReviewedLocal: row.LocalPayload})
		if err != nil {
			return err
		}
		now := a.now()
		if conflictID == 0 {
			// Pull can discover a conflict before the server records a rejected push.
			row = store.SyncConflict{UserID: userID, DeckID: deckID, Stream: store.SyncStreamContent, Entity: req.Entity,
				EntityID: req.EntityID, DeviceID: device, OperationID: req.OperationID, RemoteVersion: current.Version,
				RemotePayload: string(current.Payload), LocalPayload: string(req.Payload), ResolvedAt: &now, ResolutionJSON: string(receipt)}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		} else if err := tx.Model(&row).Updates(map[string]any{"resolved_at": now, "resolution_json": string(receipt)}).Error; err != nil {
			return err
		}
		if conflictID == 0 {
			return tx.Model(&store.SyncConflict{}).Where("user_id = ? AND deck_id = ? AND stream = ? AND entity = ? AND entity_id = ? AND device_id = ? AND resolved_at IS NULL",
				userID, deckID, store.SyncStreamContent, req.Entity, req.EntityID, device).Update("resolved_at", now).Error
		}
		return nil
	})
	if err != nil {
		a.writeSyncResolutionError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"resolved": true, "id": conflictID, "version": state.Version, "payload": state.Payload,
		"operation_id": state.OperationID, "confirm_card_removal": state.ConfirmCardRemoval})
}

func (a *API) writeSyncResolutionError(c *gin.Context, err error) {
	var dbErr interface{ SQLState() string }
	switch {
	case errors.Is(err, store.ErrVersionConflict), errors.As(err, &dbErr) && (dbErr.SQLState() == "40001" || dbErr.SQLState() == "40P01"):
		abortError(c, http.StatusConflict, CodeVersionConflict, "")
	case errors.Is(err, gorm.ErrRecordNotFound):
		abortNotFound(c)
	case errors.Is(err, store.ErrCardRemovalUnconfirmed):
		abortError(c, http.StatusConflict, CodeCardRemovalUnconfirmed, "")
	case errors.Is(err, store.ErrNoteTypeInUse):
		abortError(c, http.StatusConflict, CodeNoteTypeInUse, "")
	case errors.Is(err, store.ErrNoteTypePurgeUnconfirmed):
		abortError(c, http.StatusConflict, CodeNoteTypePurgeUnconfirmed, "")
	default:
		code := syncErrorCode(err)
		if code != CodeInternal {
			abortError(c, http.StatusBadRequest, code, "")
			return
		}
		a.logger.Error("resolve sync conflict failed", "error", err)
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
	}
}

func conflictLock(tx *gorm.DB, lock bool) *gorm.DB {
	if lock && tx.Dialector.Name() == "postgres" {
		return tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return tx
}
