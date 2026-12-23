package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/store"
)

const maxSyncPushOperations = 200

type syncChangeJSON struct {
	Entity      string          `json:"entity"`
	EntityID    string          `json:"entity_id"`
	Version     string          `json:"version"`
	BaseVersion string          `json:"base_version,omitempty"`
	Operation   string          `json:"operation"`
	Payload     json.RawMessage `json:"payload"`
	OperationID string          `json:"operation_id,omitempty"`
	Resolution  bool            `json:"resolution,omitempty"`
}

func (a *API) syncCursorScope(deckID, userID uint64, stream string) syncCursorScope {
	return syncCursorScope{deckID: deckID, userID: userID, stream: stream}
}

func (a *API) syncToken(scope syncCursorScope, seq uint64) (string, error) {
	return encodeSyncCursor(a.syncCursorKey, syncCursorValue{scope: scope, seq: seq})
}

func (a *API) decodeSyncSeq(scope syncCursorScope, token string) (uint64, bool) {
	if token == "" {
		return 0, true
	}
	value, err := decodeSyncCursor(a.syncCursorKey, token)
	if err != nil || value.scope != scope {
		return 0, false
	}
	return value.seq, true
}

func syncStorageUserID(stream string, userID uint64) uint64 {
	if stream == store.SyncStreamContent {
		return 0
	}
	return userID
}

func (a *API) syncDeckAndStream(c *gin.Context, stream string) (*store.Deck, *store.User, bool) {
	u, ok := CurrentUser(c)
	if !ok {
		abortError(c, http.StatusUnauthorized, CodeUnauthorized, "")
		return nil, nil, false
	}
	if stream != store.SyncStreamContent && stream != store.SyncStreamProgress {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return nil, nil, false
	}
	publicID, ok := pathPublicID(c, "id")
	if !ok {
		return nil, nil, false
	}
	d, err := a.decks.ByPublicID(c.Request.Context(), publicID)
	if err != nil {
		abortNotFound(c)
		return nil, nil, false
	}
	if _, err := a.RequireDeckRole(c.Request.Context(), u.ID, d.ID, store.RoleReader); err != nil {
		writeServiceError(c, err)
		return nil, nil, false
	}
	return d, u, true
}

// syncPullChanges returns a bounded page from one deck stream. Cursors are
// encrypted and bound to the deck, requesting account and stream.
func (a *API) syncPullChanges(c *gin.Context) {
	stream := strings.TrimSpace(c.Query("stream"))
	d, u, ok := a.syncDeckAndStream(c, stream)
	if !ok {
		return
	}
	scope := a.syncCursorScope(d.ID, u.ID, stream)
	after, valid := a.decodeSyncSeq(scope, strings.TrimSpace(c.Query("cursor")))
	if !valid {
		abortError(c, http.StatusConflict, CodeSyncCursorInvalid, "")
		return
	}
	storageUser := syncStorageUserID(stream, u.ID)
	page, err := a.syncStore.ChangesAfter(c.Request.Context(), nil, d.ID, stream, storageUser, after, queryInt(c, "limit", 0))
	if err != nil {
		if errors.Is(err, store.ErrSyncCursorInvalid) {
			abortError(c, http.StatusConflict, CodeSyncCursorInvalid, "")
			return
		}
		a.logger.Error("pull sync changes failed", "deck_id", d.ID, "stream", stream, "error", err)
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	changes := make([]syncChangeJSON, 0, len(page.Changes))
	for _, row := range page.Changes {
		if row.Entity == store.SyncEntityMedia && c.GetHeader("Engram-Sync-Media") != "1" {
			continue
		}
		changes = append(changes, syncChangeJSON{
			Entity: row.Entity, EntityID: row.EntityID, Version: row.Version,
			BaseVersion: row.BaseVersion, Operation: row.Op,
			Payload: json.RawMessage(row.PayloadJSON), OperationID: row.OperationID,
			Resolution: row.DeviceID == store.SyncResolutionDeviceID,
		})
	}
	next, err := a.syncToken(scope, page.NextSeq)
	if err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	highwater, err := a.syncToken(scope, page.Highwater)
	if err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"changes": changes, "cursor": next, "highwater": highwater, "has_more": page.HasMore,
	})
}

type syncPushOperation struct {
	OperationID string          `json:"operation_id"`
	Entity      string          `json:"entity"`
	EntityID    string          `json:"entity_id"`
	Version     string          `json:"version"`
	Operation   string          `json:"operation"`
	Payload     json.RawMessage `json:"payload"`
}

type syncPushRequest struct {
	Stream     string              `json:"stream"`
	Operations []syncPushOperation `json:"operations"`
}

type syncPushResult struct {
	OperationID string `json:"operation_id"`
	Status      string `json:"status"`
	Code        string `json:"code,omitempty"`
	Version     string `json:"version,omitempty"`
}

type syncNotePayload struct {
	NoteTypeID     string            `json:"note_type_id"`
	Fields         map[string]string `json:"fields"`
	MarkdownFields map[string]string `json:"markdown_fields,omitempty"`
	Tags           []string          `json:"tags"`
	SourceURL      *string           `json:"source_url,omitempty"`
	Extra          json.RawMessage   `json:"extra,omitempty"`
}

func decodeSyncNotePayload(raw json.RawMessage) (syncNotePayload, string, error) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	var p syncNotePayload
	if err := dec.Decode(&p); err != nil {
		return syncNotePayload{}, "", fmt.Errorf("invalid note payload: %w", err)
	}
	if strings.TrimSpace(p.NoteTypeID) == "" || p.Fields == nil {
		return syncNotePayload{}, "", errors.New("note_type_id and fields are required")
	}
	if len(p.MarkdownFields) == 0 {
		p.MarkdownFields = nil
	}
	for id := range p.MarkdownFields {
		if _, ok := p.Fields[id]; !ok {
			return syncNotePayload{}, "", errors.New("markdown field is absent from fields")
		}
	}
	p.Tags = store.NormalizeTags(p.Tags)
	if p.Tags == nil {
		p.Tags = []string{}
	}
	if len(p.Extra) > 0 {
		trimmed := strings.TrimSpace(string(p.Extra))
		if trimmed == "null" {
			p.Extra = nil
		} else if !json.Valid([]byte(trimmed)) {
			return syncNotePayload{}, "", errors.New("invalid extra JSON")
		}
	}
	canonical, err := json.Marshal(p)
	if err != nil {
		return syncNotePayload{}, "", err
	}
	return p, string(canonical), nil
}

func noteWriteFields(p syncNotePayload) map[string]any {
	fields := make(map[string]any, len(p.Fields))
	for id, value := range p.Fields {
		fields[id] = value
	}
	for id, source := range p.MarkdownFields {
		fields[id] = map[string]any{"markdown": source}
	}
	return fields
}

func noteWriteColumns(p syncNotePayload) (*string, *string) {
	if p.SourceURL == nil {
		if p.Extra == nil {
			return nil, nil
		}
		raw := string(p.Extra)
		return nil, &raw
	}
	source := *p.SourceURL
	if p.Extra == nil {
		return &source, nil
	}
	raw := string(p.Extra)
	return &source, &raw
}

func syncErrorCode(err error) string {
	var mediaErr *store.MediaWriteError
	var payloadErr *store.NotePayloadError
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return CodeNotFound
	case errors.As(err, &mediaErr):
		return CodeMediaNotReadable
	case errors.As(err, &payloadErr):
		return CodeInvalidRequest
	case errors.Is(err, store.ErrSyncInputInvalid):
		return CodeInvalidRequest
	default:
		return CodeInternal
	}
}

func (a *API) saveNoteSyncConflict(ctx context.Context, tx *gorm.DB, userID uint64, deck *store.Deck,
	entityID, baseVersion, localPayload, deviceID, operationID string, current *store.Note, currentType *store.NoteType) error {
	remotePayload := `{"deleted":true}`
	remoteVersion := "deleted"
	if current != nil && currentType != nil {
		payload, version, err := store.NoteSyncSnapshot(current, currentType)
		if err != nil {
			return err
		}
		remotePayload, remoteVersion = payload, version
	}
	basePayload := ""
	if strings.TrimSpace(baseVersion) != "" {
		if raw, err := a.syncStore.PayloadAtVersion(ctx, tx, deck.ID, store.SyncStreamContent, 0, store.SyncEntityNote, entityID, baseVersion); err == nil {
			basePayload = raw
		}
	}
	_, err := a.syncStore.SaveConflict(ctx, tx, store.SyncConflictInput{
		UserID: userID, DeckID: deck.ID, Stream: store.SyncStreamContent,
		Entity: store.SyncEntityNote, EntityID: entityID, BaseVersion: baseVersion,
		LocalVersion: baseVersion, LocalPayload: localPayload, BasePayload: basePayload,
		RemoteVersion: remoteVersion, RemotePayload: remotePayload,
		DeviceID: deviceID, OperationID: operationID,
	})
	return err
}

func (a *API) applySyncNoteOperation(ctx context.Context, tx *gorm.DB, user *store.User, deck *store.Deck,
	operation syncPushOperation, deviceID, canonicalRequestPayload string) (syncPushResult, error) {
	results := syncPushResult{OperationID: operation.OperationID}
	isDelete := operation.Operation == store.SyncOpDelete
	var payload syncNotePayload
	if isDelete {
		canonicalRequestPayload = `{"deleted":true}`
	} else {
		var err error
		payload, canonicalRequestPayload, err = decodeSyncNotePayload(operation.Payload)
		if err != nil {
			results.Status, results.Code = "rejected", CodeInvalidRequest
			return results, nil
		}
	}
	matchInput := store.SyncChangeInput{
		DeckID: deck.ID, Stream: store.SyncStreamContent, UserID: 0,
		Entity: operation.Entity, EntityID: operation.EntityID,
		Version: operation.Version, BaseVersion: operation.Version,
		Op: operation.Operation, PayloadJSON: canonicalRequestPayload,
		DeviceID: deviceID, OperationID: operation.OperationID,
	}
	// Version is ignored by operation matching; a placeholder lets the same
	// normalizer validate creates whose base/result version is empty in the request.
	if matchInput.Version == "" {
		matchInput.Version = "create"
	}
	existing, err := a.syncStore.FindOperation(ctx, tx, deviceID, operation.OperationID)
	if err == nil {
		matches, matchErr := store.SyncOperationMatches(*existing, matchInput)
		if matchErr != nil || !matches {
			results.Status, results.Code = "rejected", "sync_operation_conflict"
			return results, nil
		}
		results.Status, results.Version = "duplicate", existing.Version
		return results, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return results, err
	}
	priorConflict, err := a.syncStore.FindOperationConflict(ctx, tx, deviceID, operation.OperationID)
	if err == nil {
		matches, matchErr := store.SyncConflictMatches(*priorConflict, matchInput)
		if matchErr != nil || !matches || priorConflict.UserID != user.ID {
			results.Status, results.Code = "rejected", "sync_operation_conflict"
			return results, nil
		}
		results.Status, results.Code, results.Version = "conflict", CodeVersionConflict, priorConflict.RemoteVersion
		return results, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return results, err
	}

	syncCtx := store.WithSyncOperation(store.WithActor(ctx, user.ID), deviceID, operation.OperationID, operation.Version)
	ns := store.NewNoteStore(tx)

	if !isDelete {
		canonical := canonicalRequestPayload
		var nt store.NoteType
		if err := tx.WithContext(ctx).Where("public_id = ? AND deck_id = ?", payload.NoteTypeID, deck.ID).
			Take(&nt).Error; err != nil {
			results.Status, results.Code = "rejected", CodeInvalidRequest
			return results, nil
		}
		sourceURL, extraJSON := noteWriteColumns(payload)
		fields := noteWriteFields(payload)
		if operation.Version == "" {
			var collision store.Note
			err := tx.WithContext(ctx).Unscoped().Where("public_id = ?", operation.EntityID).Take(&collision).Error
			if err == nil {
				var ntCollision store.NoteType
				if collision.NoteTypeID != nil {
					_ = tx.WithContext(ctx).First(&ntCollision, "id = ?", *collision.NoteTypeID).Error
				}
				if collision.DeletedAt.Valid {
					if err := a.saveNoteSyncConflict(ctx, tx, user.ID, deck, operation.EntityID, operation.Version, canonical,
						deviceID, operation.OperationID, nil, nil); err != nil {
						return results, err
					}
				} else if err := a.saveNoteSyncConflict(ctx, tx, user.ID, deck, operation.EntityID, operation.Version, canonical,
					deviceID, operation.OperationID, &collision, &ntCollision); err != nil {
					return results, err
				}
				results.Status, results.Code, results.Version = "conflict", CodeVersionConflict, firstNonEmpty(store.NoteRevision(&collision, &ntCollision), "deleted")
				return results, nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return results, err
			}
			note := store.Note{
				PublicID: operation.EntityID, DeckID: deck.ID, NoteTypeID: &nt.ID,
				TagsJSON: store.TagsJSON(payload.Tags), SourceURL: sourceURL, ExtraJSON: extraJSON,
				Source: store.Ptr("sync"), CreatedBy: store.Ptr(user.ID),
			}
			if _, err := ns.CreateInTx(syncCtx, tx, &note, fields); err != nil {
				results.Status, results.Code = "rejected", syncErrorCode(err)
				return results, nil
			}
		} else {
			var current store.Note
			if err := tx.WithContext(ctx).Where("public_id = ? AND deck_id = ?", operation.EntityID, deck.ID).
				Take(&current).Error; err != nil {
				results.Status, results.Code = "rejected", CodeNotFound
				return results, nil
			}
			note := store.Note{
				ID: current.ID, PublicID: current.PublicID, DeckID: deck.ID, NoteTypeID: &nt.ID,
				TagsJSON: store.TagsJSON(payload.Tags), SourceURL: sourceURL, ExtraJSON: extraJSON,
			}
			guard := store.WithNoteRevision(syncCtx, operation.Version)
			if _, err := ns.UpdateInTx(guard, tx, &note, fields); err != nil {
				if errors.Is(err, store.ErrVersionConflict) {
					var latest store.Note
					var latestType store.NoteType
					if loadErr := tx.WithContext(ctx).Where("id = ?", current.ID).Take(&latest).Error; loadErr != nil {
						return results, loadErr
					}
					if latest.NoteTypeID != nil {
						if loadErr := tx.WithContext(ctx).First(&latestType, "id = ?", *latest.NoteTypeID).Error; loadErr != nil {
							return results, loadErr
						}
					}
					if baseRaw, baseErr := a.syncStore.PayloadAtVersion(ctx, tx, deck.ID, store.SyncStreamContent, 0, store.SyncEntityNote, operation.EntityID, operation.Version); baseErr == nil {
						if base, e1 := decodeMergePayload(baseRaw); e1 == nil {
							if remoteRaw, _, e2 := store.NoteSyncSnapshot(&latest, &latestType); e2 == nil {
								if remote, e3 := decodeMergePayload(remoteRaw); e3 == nil {
									if merged, conflicts := mergeNotePayload(base, payload, remote); len(conflicts) == 0 {
										mergedFields := noteWriteFields(merged)
										mergedSource, mergedExtra := noteWriteColumns(merged)
										mergedNote := store.Note{ID: latest.ID, PublicID: latest.PublicID, DeckID: deck.ID, NoteTypeID: latest.NoteTypeID, TagsJSON: store.TagsJSON(merged.Tags), SourceURL: mergedSource, ExtraJSON: mergedExtra}
										if _, mergeErr := ns.UpdateInTx(syncCtx, tx, &mergedNote, mergedFields); mergeErr == nil {
											change, changeErr := a.syncStore.FindOperation(ctx, tx, deviceID, operation.OperationID)
											if changeErr == nil {
												results.Status, results.Version = "merged", change.Version
												return results, nil
											}
										}
									}
								}
							}
						}
					}
					if saveErr := a.saveNoteSyncConflict(ctx, tx, user.ID, deck, operation.EntityID, operation.Version, canonical,
						deviceID, operation.OperationID, &latest, &latestType); saveErr != nil {
						return results, saveErr
					}
					results.Status, results.Code, results.Version = "conflict", CodeVersionConflict, store.NoteRevision(&latest, &latestType)
					return results, nil
				}
				results.Status, results.Code = "rejected", syncErrorCode(err)
				return results, nil
			}
		}
	} else {
		var current store.Note
		err := tx.WithContext(ctx).Where("public_id = ? AND deck_id = ?", operation.EntityID, deck.ID).Take(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			results.Status, results.Code = "rejected", CodeNotFound
			return results, nil
		}
		if err != nil {
			return results, err
		}
		var currentType store.NoteType
		if current.NoteTypeID == nil || tx.WithContext(ctx).First(&currentType, "id = ?", *current.NoteTypeID).Error != nil {
			return results, errors.New("load current note type for delete")
		}
		if store.NoteRevision(&current, &currentType) != operation.Version {
			if err := a.saveNoteSyncConflict(ctx, tx, user.ID, deck, operation.EntityID, operation.Version, canonicalRequestPayload,
				deviceID, operation.OperationID, &current, &currentType); err != nil {
				return results, err
			}
			results.Status, results.Code, results.Version = "conflict", CodeVersionConflict, store.NoteRevision(&current, &currentType)
			return results, nil
		}
		if err := ns.Delete(syncCtx, current.ID); err != nil {
			results.Status, results.Code = "rejected", syncErrorCode(err)
			return results, nil
		}
	}

	change, err := a.syncStore.FindOperation(ctx, tx, deviceID, operation.OperationID)
	if err != nil || change == nil {
		return results, fmt.Errorf("sync write did not append its change: %w", err)
	}
	results.Status, results.Version = "applied", change.Version
	return results, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func (a *API) syncPushChanges(c *gin.Context) {
	key, ok := CurrentAPIKey(c)
	if !ok {
		abortError(c, http.StatusForbidden, CodeForbidden, "")
		return
	}
	var request syncPushRequest
	if err := c.ShouldBindJSON(&request); err != nil || request.Stream != store.SyncStreamContent ||
		len(request.Operations) == 0 || len(request.Operations) > maxSyncPushOperations {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	d, u, ok := a.syncDeckAndStream(c, request.Stream)
	if !ok {
		return
	}
	if _, err := a.RequireDeckRole(c.Request.Context(), u.ID, d.ID, store.RoleEditor); err != nil {
		writeServiceError(c, err)
		return
	}
	deviceID := store.SyncDeviceForKey(key.PublicID)
	results := make([]syncPushResult, 0, len(request.Operations))
	for _, operation := range request.Operations {
		result := syncPushResult{OperationID: operation.OperationID, Status: "rejected", Code: CodeInvalidRequest}
		if (operation.Entity != store.SyncEntityNote && operation.Entity != store.SyncEntityNoteType) ||
			(operation.Operation != store.SyncOpUpsert && operation.Operation != store.SyncOpDelete) ||
			uuid.Validate(operation.EntityID) != nil || uuid.Validate(operation.OperationID) != nil {
			results = append(results, result)
			continue
		}
		// A rejected operation must roll back even when its error was translated
		// into a response code after a business row was written.
		rejected := errors.New("sync operation rejected")
		err := a.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
			var applyErr error
			if operation.Entity == store.SyncEntityNoteType {
				result, applyErr = a.applySyncNoteTypeOperation(c.Request.Context(), tx, u, d, operation, deviceID)
			} else {
				result, applyErr = a.applySyncNoteOperation(
					c.Request.Context(), tx, u, d, operation, deviceID, string(operation.Payload),
				)
			}
			if applyErr != nil {
				return applyErr
			}
			if result.Status == "rejected" {
				return rejected
			}
			return nil
		})
		if err != nil && !errors.Is(err, rejected) {
			a.logger.Error("apply sync operation failed", "deck_id", d.ID, "operation_id", operation.OperationID, "error", err)
			result = syncPushResult{OperationID: operation.OperationID, Status: "rejected", Code: CodeInternal}
		}
		results = append(results, result)
	}
	c.JSON(http.StatusOK, gin.H{"results": results})
}

type syncAckRequest struct {
	Stream string `json:"stream"`
	Cursor string `json:"cursor"`
}

func (a *API) syncAcknowledge(c *gin.Context) {
	key, ok := CurrentAPIKey(c)
	if !ok {
		abortError(c, http.StatusForbidden, CodeForbidden, "")
		return
	}
	var request syncAckRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	d, u, ok := a.syncDeckAndStream(c, request.Stream)
	if !ok {
		return
	}
	scope := a.syncCursorScope(d.ID, u.ID, request.Stream)
	seq, valid := a.decodeSyncSeq(scope, strings.TrimSpace(request.Cursor))
	if !valid || strings.TrimSpace(request.Cursor) == "" {
		abortError(c, http.StatusConflict, CodeSyncCursorInvalid, "")
		return
	}
	state, err := a.syncStore.Acknowledge(c.Request.Context(), nil, store.SyncAck{
		UserID: syncStorageUserID(request.Stream, u.ID), AccountUserID: u.ID,
		DeviceID: store.SyncDeviceForKey(key.PublicID),
		DeckID:   d.ID, Stream: request.Stream, Seq: seq, At: a.now(),
	})
	if err != nil {
		if errors.Is(err, store.ErrSyncCursorInvalid) {
			abortError(c, http.StatusConflict, CodeSyncCursorInvalid, "")
			return
		}
		a.logger.Error("acknowledge sync cursor failed", "deck_id", d.ID, "stream", request.Stream, "error", err)
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	ack, _ := a.syncToken(scope, state.AckSeq)
	c.JSON(http.StatusOK, gin.H{"cursor": ack})
}
