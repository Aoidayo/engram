package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/notetype"
	"git.nite07.com/nite/engram/internal/store"
)

func readConflictState(tx *gorm.DB, deckID uint64, entity, id string, lock bool) (decksync.ConflictState, *store.Note, *store.NoteType, error) {
	deleted := decksync.ConflictState{Version: "deleted", Payload: json.RawMessage(`{"deleted":true}`)}
	if entity == store.SyncEntityNoteType {
		var nt store.NoteType
		err := conflictLock(tx, lock).Where("deck_id = ? AND public_id = ?", deckID, id).Take(&nt).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return deleted, nil, nil, nil
		}
		if err != nil {
			return deleted, nil, nil, err
		}
		raw, err := json.Marshal(struct {
			Name   string          `json:"name"`
			Config json.RawMessage `json:"config"`
		}{nt.Name, json.RawMessage(nt.ConfigJSON)})
		return decksync.ConflictState{Version: strconv.Itoa(nt.Version), Payload: raw}, nil, &nt, err
	}
	var note store.Note
	q := func() *gorm.DB { return tx.Unscoped().Where("deck_id = ? AND public_id = ?", deckID, id) }
	err := q().Take(&note).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return deleted, nil, nil, nil
	}
	if err != nil {
		return deleted, nil, nil, err
	}
	var nt store.NoteType
	if !note.DeletedAt.Valid {
		if note.NoteTypeID == nil {
			return deleted, nil, nil, errors.New("sync conflict note has no note type")
		}
		types := tx
		if lock && tx.Dialector.Name() == "postgres" {
			// Note-type writers take the type lock before changing dependent notes.
			types = types.Clauses(clause.Locking{Strength: "SHARE"})
		}
		if err := types.Take(&nt, *note.NoteTypeID).Error; err != nil {
			return deleted, nil, nil, err
		}
	}
	if lock && tx.Dialector.Name() == "postgres" {
		var locked store.Note
		if err := conflictLock(q(), true).Take(&locked).Error; err != nil {
			return deleted, nil, nil, err
		}
		if !locked.DeletedAt.Valid && (locked.NoteTypeID == nil || *locked.NoteTypeID != nt.ID) {
			return deleted, nil, nil, store.ErrVersionConflict
		}
		note = locked
	}
	if note.DeletedAt.Valid {
		return deleted, &note, nil, nil
	}
	raw, version, err := store.NoteSyncSnapshot(&note, &nt)
	return decksync.ConflictState{Version: version, Payload: json.RawMessage(raw)}, &note, &nt, err
}

func applyConflictChoice(ctx context.Context, tx *gorm.DB, userID, deckID uint64, req syncResolution, note *store.Note, nt *store.NoteType) error {
	if req.Entity == store.SyncEntityNoteType {
		return applyConflictType(ctx, tx, deckID, req, nt)
	}
	ns := store.NewNoteStore(tx)
	if decksync.ConflictPayloadDeleted(req.Payload) {
		if note == nil || note.DeletedAt.Valid {
			return nil
		}
		return ns.Delete(ctx, note.ID)
	}
	p, _, err := decodeSyncNotePayload(req.Payload)
	if err != nil {
		return store.ErrSyncInputInvalid
	}
	var target store.NoteType
	if err := tx.Where("deck_id = ? AND public_id = ?", deckID, p.NoteTypeID).Take(&target).Error; err != nil {
		return err
	}
	source, extra := noteWriteColumns(p)
	write := store.Note{PublicID: req.EntityID, DeckID: deckID, NoteTypeID: &target.ID, TagsJSON: store.TagsJSON(p.Tags), SourceURL: source, ExtraJSON: extra}
	fields := noteWriteFields(p)
	if note == nil {
		write.Source, write.CreatedBy = store.Ptr("sync"), store.Ptr(userID)
		_, err = ns.CreateInTx(ctx, tx, &write, fields)
		return err
	}
	write.ID = note.ID
	if note.DeletedAt.Valid {
		if err := ns.RestoreInTx(ctx, tx, note.ID); err != nil {
			return err
		}
	}
	_, err = ns.UpdateInTx(ctx, tx, &write, fields)
	return err
}

func applyConflictType(ctx context.Context, tx *gorm.DB, deckID uint64, req syncResolution, nt *store.NoteType) error {
	nts := store.NewNoteTypeStore(tx)
	if decksync.ConflictPayloadDeleted(req.Payload) {
		if nt == nil {
			return nil
		}
		_, err := nts.Delete(ctx, nt.ID, store.NoteTypeDeleteOptions{ExpectedVersion: &nt.Version})
		return err
	}
	var p struct {
		Name   string          `json:"name"`
		Config notetype.Config `json:"config"`
	}
	if json.Unmarshal(req.Payload, &p) != nil {
		return store.ErrSyncInputInvalid
	}
	candidate := store.NoteType{PublicID: req.EntityID, DeckID: deckID}
	if candidate.SetConfig(p.Name, p.Config) != nil {
		return store.ErrSyncInputInvalid
	}
	if nt == nil {
		if validateReservedFields(ctx, p.Config, notetype.Config{}) != nil {
			return store.ErrSyncInputInvalid
		}
		return nts.Create(ctx, &candidate, p.Config)
	}
	old, err := nt.Config()
	if err != nil {
		return err
	}
	if old.Kind != p.Config.Kind || validateReservedFields(ctx, p.Config, old) != nil {
		return store.ErrSyncInputInvalid
	}
	nt.Name = candidate.Name
	_, err = nts.Update(ctx, nt, p.Config, store.NoteTypeUpdateOptions{ExpectedVersion: nt.Version, ConfirmCardRemoval: req.ConfirmCardRemoval})
	return err
}

func conflictFieldNames(db *gorm.DB, deckID uint64, entity string, nt *store.NoteType, fallback json.RawMessage) (map[string]string, error) {
	if entity != store.SyncEntityNote {
		return nil, nil
	}
	if nt == nil && len(fallback) != 0 {
		p, _, err := decodeSyncNotePayload(fallback)
		if err != nil {
			return nil, nil
		}
		var localType store.NoteType
		err = db.Take(&localType, "deck_id = ? AND public_id = ?", deckID, p.NoteTypeID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if err == nil {
			nt = &localType
		}
	}
	if nt == nil {
		return nil, nil
	}
	cfg, err := nt.Config()
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(cfg.Fields))
	for _, field := range cfg.Fields {
		names[field.ID] = field.Name
	}
	return names, nil
}
