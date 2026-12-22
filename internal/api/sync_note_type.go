package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"git.nite07.com/nite/engram/internal/notetype"
	"git.nite07.com/nite/engram/internal/store"
	"gorm.io/gorm"
)

// applySyncNoteTypeOperation uses the caller's stable type ID and operation ID so
// an interrupted response cannot create a second type or strand its notes.
func (a *API) applySyncNoteTypeOperation(ctx context.Context, tx *gorm.DB, u *store.User, d *store.Deck, operation syncPushOperation, deviceID string) (syncPushResult, error) {
	result := syncPushResult{OperationID: operation.OperationID, Status: "rejected", Code: CodeInvalidRequest}
	isDelete := operation.Operation == store.SyncOpDelete
	if operation.Operation != store.SyncOpUpsert && !isDelete {
		return result, nil
	}
	if isDelete && operation.Version == "" {
		return result, nil
	}
	var payload struct {
		Name   string          `json:"name"`
		Config notetype.Config `json:"config"`
	}
	nt := store.NoteType{PublicID: operation.EntityID, DeckID: d.ID}
	canonical := []byte(`{"deleted":true}`)
	if !isDelete {
		dec := json.NewDecoder(strings.NewReader(string(operation.Payload)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&payload); err != nil {
			return result, nil
		}
		if err := nt.SetConfig(payload.Name, payload.Config); err != nil {
			return result, nil
		}
		var err error
		canonical, err = json.Marshal(struct {
			Name   string          `json:"name"`
			Config json.RawMessage `json:"config"`
		}{nt.Name, json.RawMessage(nt.ConfigJSON)})
		if err != nil {
			return result, err
		}
	}
	match := store.SyncChangeInput{DeckID: d.ID, Stream: store.SyncStreamContent, Entity: store.SyncEntityNoteType, EntityID: operation.EntityID, Version: firstNonEmpty(operation.Version, "create"), BaseVersion: operation.Version, Op: operation.Operation, PayloadJSON: string(canonical), DeviceID: deviceID, OperationID: operation.OperationID}
	existing, err := a.syncStore.FindOperation(ctx, tx, deviceID, operation.OperationID)
	if err == nil {
		same, err := store.SyncOperationMatches(*existing, match)
		if err != nil || !same {
			result.Code = "sync_operation_conflict"
			return result, nil
		}
		result.Status, result.Code, result.Version = "duplicate", "", existing.Version
		return result, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return result, err
	}
	prior, err := a.syncStore.FindOperationConflict(ctx, tx, deviceID, operation.OperationID)
	if err == nil {
		same, matchErr := store.SyncConflictMatches(*prior, match)
		if matchErr != nil || !same || prior.UserID != u.ID {
			result.Code = "sync_operation_conflict"
			return result, nil
		}
		result.Status, result.Code, result.Version = "conflict", CodeVersionConflict, prior.RemoteVersion
		return result, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return result, err
	}
	var current store.NoteType
	err = tx.Where("public_id = ? AND deck_id = ?", operation.EntityID, d.ID).Take(&current).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return result, err
	}
	exists := err == nil
	conflict := func() (syncPushResult, error) {
		remoteVersion, remotePayload := "deleted", `{"deleted":true}`
		if exists {
			remoteVersion = strconv.Itoa(current.Version)
			raw, err := json.Marshal(struct {
				Name   string          `json:"name"`
				Config json.RawMessage `json:"config"`
			}{current.Name, json.RawMessage(current.ConfigJSON)})
			if err != nil {
				return result, err
			}
			remotePayload = string(raw)
		}
		_, err := a.syncStore.SaveConflict(ctx, tx, store.SyncConflictInput{UserID: u.ID, DeckID: d.ID, Stream: store.SyncStreamContent, Entity: store.SyncEntityNoteType, EntityID: operation.EntityID, BaseVersion: operation.Version, LocalVersion: operation.Version, LocalPayload: string(canonical), RemoteVersion: remoteVersion, RemotePayload: remotePayload, DeviceID: deviceID, OperationID: operation.OperationID})
		result.Status, result.Code, result.Version = "conflict", CodeVersionConflict, remoteVersion
		return result, err
	}
	syncCtx := store.WithSyncOperation(store.WithActor(ctx, u.ID), deviceID, operation.OperationID, operation.Version)
	if operation.Version == "" {
		if exists {
			return conflict()
		}
		if err := validateReservedFields(ctx, payload.Config, notetype.Config{}); err != nil {
			return result, nil
		}
		if err := store.NewNoteTypeStore(tx).Create(syncCtx, &nt, payload.Config); err != nil {
			return result, err
		}
	} else {
		version, err := strconv.Atoi(operation.Version)
		if err != nil || version < 0 {
			return result, nil
		}
		if isDelete && !exists {
			result.Status, result.Code, result.Version = "duplicate", "", "deleted"
			return result, nil
		}
		if !exists || current.Version != version {
			return conflict()
		}
		if isDelete {
			_, err := store.NewNoteTypeStore(tx).Delete(syncCtx, current.ID, store.NoteTypeDeleteOptions{ExpectedVersion: &version})
			if errors.Is(err, store.ErrVersionConflict) {
				if err = tx.Where("id = ?", current.ID).Take(&current).Error; err != nil {
					return result, err
				}
				return conflict()
			}
			if errors.Is(err, store.ErrNoteTypeInUse) || errors.Is(err, store.ErrNoteTypePurgeUnconfirmed) {
				result.Code = CodeVersionConflict
				return result, nil
			}
			if err != nil {
				return result, err
			}
			change, err := a.syncStore.FindOperation(ctx, tx, deviceID, operation.OperationID)
			if err != nil {
				return result, err
			}
			result.Status, result.Code, result.Version = "applied", "", change.Version
			return result, nil
		}
		oldCfg, err := current.Config()
		if err != nil {
			return result, err
		}
		if oldCfg.Kind != payload.Config.Kind || validateReservedFields(ctx, payload.Config, oldCfg) != nil {
			return result, nil
		}
		nt = current
		nt.Name = payload.Name
		_, err = store.NewNoteTypeStore(tx).Update(syncCtx, &nt, payload.Config, store.NoteTypeUpdateOptions{ExpectedVersion: version})
		if errors.Is(err, store.ErrVersionConflict) {
			if err = tx.Where("id = ?", current.ID).Take(&current).Error; err != nil {
				return result, err
			}
			return conflict()
		}
		if errors.Is(err, store.ErrCardRemovalUnconfirmed) {
			result.Code = CodeCardRemovalUnconfirmed
			return result, nil
		}
		if err != nil {
			return result, err
		}
	}
	result.Status, result.Code, result.Version = "applied", "", strconv.Itoa(nt.Version)
	return result, nil
}
