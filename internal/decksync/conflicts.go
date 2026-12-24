package decksync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/notetype"
	"git.nite07.com/nite/engram/internal/store"
)

const (
	KeepLocal     = "keep_local"
	KeepRemote    = "keep_remote"
	MergeConflict = "merge"
)

type ConflictChoice struct {
	Action             string          `json:"action"`
	ExpectedVersion    string          `json:"expected_version"`
	Payload            json.RawMessage `json:"payload,omitempty"`
	ConfirmCardRemoval bool            `json:"confirm_card_removal,omitempty"`
}

func (c ConflictChoice) Valid() bool {
	switch c.Action {
	case KeepRemote:
		return len(c.Payload) == 0
	case KeepLocal, MergeConflict:
		var object map[string]json.RawMessage
		return json.Unmarshal(c.Payload, &object) == nil && len(object) > 0
	default:
		return false
	}
}

type ConflictState struct {
	Version            string            `json:"version"`
	Payload            json.RawMessage   `json:"payload"`
	OperationID        string            `json:"operation_id,omitempty"`
	ReviewedLocal      json.RawMessage   `json:"reviewed_local,omitempty"`
	FieldNames         map[string]string `json:"field_names,omitempty"`
	ConfirmCardRemoval bool              `json:"confirm_card_removal,omitempty"`
}

func ConflictPayloadDeleted(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	return json.Unmarshal(raw, &fields) == nil && len(fields) == 1 && string(fields["deleted"]) == "true"
}

type ConflictView struct {
	ID            string                         `json:"id"`
	Entity        string                         `json:"entity"`
	EntityID      string                         `json:"entity_id"`
	LocalVersion  string                         `json:"local_version"`
	RemoteVersion string                         `json:"remote_version"`
	LocalPayload  string                         `json:"local_payload"`
	RemotePayload string                         `json:"remote_payload"`
	FieldNames    map[string]string              `json:"field_names,omitempty"`
	PreviewDeckID string                         `json:"preview_deck_id"`
	PreviewTypes  map[string]conflictPreviewType `json:"preview_types,omitempty"`
}

type conflictPreviewType struct {
	ID     string            `json:"id"`
	Fields map[string]string `json:"fields"`
}

type ConflictResolution struct {
	ConflictChoice
	ID                   string `json:"id"`
	ExpectedLocalVersion string `json:"expected_local_version"`
}

func (c Client) conflictReplica(ctx context.Context, q Request) (remote, binding, store.Deck, uint64, error) {
	base, err := serverBase(q.Address, q.AllowHTTP)
	if err != nil || !idPattern.MatchString(q.Deck) || q.Key == "" || q.LocalUser == "" {
		return remote{}, binding{}, store.Deck{}, 0, store.ErrSyncInputInvalid
	}
	var user store.User
	db := c.DB.WithContext(ctx)
	if err := db.Take(&user, "public_id = ? AND status = ?", q.LocalUser, "active").Error; err != nil {
		return remote{}, binding{}, store.Deck{}, 0, err
	}
	r := remote{base: base, key: q.Key, ctx: ctx}
	var list struct{ Decks []Deck }
	account, protocol, media, _, _, _, err := r.getWithProtocol("/decks", &list)
	if err != nil {
		return r, binding{}, store.Deck{}, 0, err
	}
	if protocol != 2 || account == "" {
		return r, binding{}, store.Deck{}, 0, ErrReplicaUnavailable
	}
	r.mediaSync = media
	key := digest([]string{r.base, account, user.PublicID, q.Deck})
	var link binding
	if !db.Migrator().HasTable(&binding{}) {
		return r, link, store.Deck{}, 0, ErrReplicaUnavailable
	}
	if err := db.Take(&link, "key = ? AND protocol = 2", key).Error; err != nil {
		return r, link, store.Deck{}, 0, err
	}
	deck, err := localReplica(db, link.LocalID, user.ID)
	return r, link, deck, user.ID, err
}

func (row syncConflict) resolutionID() string {
	return digest([]string{row.BindingKey, row.Entity, row.EntityID})
}

func conflictPath(deck string) string {
	return "/sync/decks/" + deck + "/conflicts"
}

func (c Client) ListConflicts(ctx context.Context, q Request) ([]ConflictView, error) {
	r, link, deck, _, err := c.conflictReplica(ctx, q)
	if err != nil {
		return nil, err
	}
	db := c.DB.WithContext(ctx)
	var rows []syncConflict
	if err := pendingConflictRows(db, link.Key).
		Order("entity DESC, created_at, entity_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	result := make([]ConflictView, 0, len(rows))
	var mappings map[string]syncTypeMap
	cache := make(map[string]conflictPreviewType)
	if len(rows) > 0 {
		mappings, _, err = loadSyncTypeMaps(db, link.Key)
		if err != nil {
			return nil, err
		}
	}
	for _, row := range rows {
		local, err := readLocalConflictState(ctx, db, deck.ID, row)
		if err != nil {
			return nil, err
		}
		var remote ConflictState
		if _, err := r.get(conflictPath(q.Deck)+"/"+row.Entity+"/"+row.EntityID, &remote); err != nil {
			return nil, err
		}
		if matchesReviewedPayload(local.Payload, remote.Payload) {
			if err := db.Where("binding_key = ? AND entity = ? AND entity_id = ?", link.Key, row.Entity, row.EntityID).Delete(&syncConflict{}).Error; err != nil {
				return nil, err
			}
			continue
		}
		view := ConflictView{
			ID: row.resolutionID(), Entity: row.Entity, EntityID: row.EntityID,
			LocalVersion: local.Version, LocalPayload: string(local.Payload),
			RemoteVersion: remote.Version, RemotePayload: string(remote.Payload), FieldNames: remote.FieldNames,
			PreviewDeckID: deck.PublicID,
		}
		if row.Entity == store.SyncEntityNote {
			view.PreviewTypes = make(map[string]conflictPreviewType)
			for _, snapshot := range []ConflictState{local, remote} {
				var payload syncNotePayload
				if json.Unmarshal(snapshot.Payload, &payload) != nil || payload.NoteTypeID == "" {
					continue
				}
				id := payload.NoteTypeID
				if _, ok := cache[id]; !ok {
					target, err := previewTypeForReplica(db, deck.ID, id, mappings[id])
					if err != nil {
						return nil, err
					}
					cache[id] = target
				}
				if target := cache[id]; target.ID != "" {
					view.PreviewTypes[id] = target
				}
			}
		}
		result = append(result, view)
	}
	return result, nil
}

// Preview requests run against the private replica. Translate sync field IDs to
// local field IDs without changing either the conflict snapshots or the draft.
func previewTypeForReplica(db *gorm.DB, deckID uint64, id string, mapping syncTypeMap) (conflictPreviewType, error) {
	var nt store.NoteType
	q := db.Where("deck_id = ?", deckID)
	if mapping.LocalID != 0 {
		q = q.Where("id = ?", mapping.LocalID)
	} else {
		q = q.Where("public_id = ?", id)
	}
	if err := q.Take(&nt).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return conflictPreviewType{}, nil
		}
		return conflictPreviewType{}, err
	}
	local, err := nt.Config()
	if err != nil {
		return conflictPreviewType{}, err
	}
	result := conflictPreviewType{ID: nt.PublicID, Fields: make(map[string]string)}
	if mapping.LocalID == 0 {
		for _, field := range local.Fields {
			result.Fields[field.ID] = field.ID
		}
		return result, nil
	}
	remote, err := decodeTypeMapConfig(mapping)
	if err != nil {
		return conflictPreviewType{}, err
	}
	byName := make(map[string]string, len(local.Fields))
	for _, field := range local.Fields {
		byName[field.Name] = field.ID
	}
	for _, field := range remote.Fields {
		if localID := byName[field.Name]; localID != "" {
			result.Fields[field.ID] = localID
		}
	}
	return result, nil
}

func readLocalConflictState(ctx context.Context, tx *gorm.DB, deckID uint64, row syncConflict) (ConflictState, error) {
	deleted := ConflictState{Version: "deleted", Payload: json.RawMessage(`{"deleted":true}`)}
	if row.Entity == store.SyncEntityNoteType {
		var nt store.NoteType
		err := tx.Take(&nt, "deck_id = ? AND public_id = ?", deckID, row.LocalID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return deleted, nil
		}
		if err != nil {
			return ConflictState{}, err
		}
		cfg, err := nt.Config()
		if err != nil {
			return ConflictState{}, err
		}
		var mapping syncTypeMap
		err = tx.Take(&mapping, "binding_key = ? AND remote_id = ?", row.BindingKey, row.EntityID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return ConflictState{}, err
		}
		if mapping.LocalConfigJSON != "" && mapping.ConfigJSON != "" {
			var previous notetype.Config
			if err := json.Unmarshal([]byte(mapping.LocalConfigJSON), &previous); err != nil {
				return ConflictState{}, err
			}
			remoteCfg, err := decodeTypeMapConfig(mapping)
			if err != nil {
				return ConflictState{}, err
			}
			cfg = remapTypeConfig(cfg, previous, remoteCfg)
		}
		raw, err := json.Marshal(syncTypePayload{Name: nt.Name, Config: cfg})
		return ConflictState{Version: digest([]any{nt.Version, raw}), Payload: raw}, err
	}
	var note store.Note
	err := tx.Take(&note, "deck_id = ? AND public_id = ?", deckID, row.LocalID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return deleted, nil
	}
	if err != nil {
		return ConflictState{}, err
	}
	if note.NoteTypeID == nil {
		return ConflictState{}, errors.New("conflict note has no local type")
	}
	nt, err := store.NewNoteTypeStore(tx).ByID(ctx, *note.NoteTypeID)
	if err != nil {
		return ConflictState{}, err
	}
	var mapping syncTypeMap
	err = tx.Take(&mapping, "binding_key = ? AND local_id = ?", row.BindingKey, nt.ID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return ConflictState{}, err
	}
	if err == nil && !mapping.LocalOnly {
		payload, err := incrementalPayloadForType(&note, mapping, nt)
		if err == nil {
			raw, err := json.Marshal(payload)
			return ConflictState{Version: store.NoteRevision(&note, nt), Payload: raw}, err
		}
		if !errors.Is(err, errSyncSchemaMismatch) {
			return ConflictState{}, err
		}
	}
	raw, rev, err := store.NoteSyncSnapshot(&note, nt)
	return ConflictState{Version: rev, Payload: json.RawMessage(raw)}, err
}

func (c Client) ResolveConflict(ctx context.Context, q Request, choice ConflictResolution) error {
	r, link, deck, userID, err := c.conflictReplica(ctx, q)
	if err != nil {
		return err
	}
	db := c.DB.WithContext(ctx)
	return db.Transaction(func(tx *gorm.DB) error {
		// Hold the private SQLite writer until the local version check and replica update commit.
		// The remote write can be retried with the same operation ID if local commit fails.
		res := tx.Model(&binding{}).Where("key = ?", link.Key).UpdateColumn("key", link.Key)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrReplicaUnavailable
		}
		if err := tx.Take(&link, "key = ?", link.Key).Error; err != nil {
			return err
		}
		var rows []syncConflict
		if err := pendingConflictRows(tx, link.Key).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			if row.resolutionID() == choice.ID {
				return c.resolveLocalConflict(ctx, r, tx, q.Deck, &link, &deck, userID, row, choice)
			}
		}
		return gorm.ErrRecordNotFound
	})
}

func (c Client) resolveLocalConflict(ctx context.Context, r remote, tx *gorm.DB, remoteDeckID string, link *binding,
	deck *store.Deck, userID uint64, row syncConflict, choice ConflictResolution) error {
	local, err := readLocalConflictState(ctx, tx, deck.ID, row)
	if err != nil {
		return err
	}
	if choice.ExpectedLocalVersion != local.Version || choice.ExpectedVersion == "" {
		return store.ErrVersionConflict
	}
	if choice.Action == KeepLocal {
		choice.Payload = local.Payload
	}
	if !choice.ConflictChoice.Valid() {
		return store.ErrSyncInputInvalid
	}
	path := conflictPath(remoteDeckID)
	desired := ConflictState{Version: choice.ExpectedVersion, Payload: choice.Payload}
	if choice.Action == KeepRemote {
		if _, err := r.get(path+"/"+row.Entity+"/"+row.EntityID, &desired); err != nil {
			return err
		}
		if desired.Version != choice.ExpectedVersion {
			return store.ErrVersionConflict
		}
	}
	desired.ConfirmCardRemoval = choice.ConfirmCardRemoval
	// Check that the chosen content can be applied locally before committing it remotely.
	// Roll back the trial, since the server returns the canonical fields and revision.
	if err := tx.SavePoint("conflict_preview").Error; err != nil {
		return err
	}
	if err := c.applyLocalResolution(ctx, tx, link, deck, userID, row, desired); err != nil {
		return err
	}
	if err := tx.RollbackTo("conflict_preview").Error; err != nil {
		return err
	}
	req := struct {
		ConflictChoice
		Entity      string `json:"entity"`
		EntityID    string `json:"entity_id"`
		OperationID string `json:"operation_id"`
	}{choice.ConflictChoice, row.Entity, row.EntityID, deterministicOperationID(link.Key, row.EntityID, choice.ExpectedVersion, digest(choice))}
	res, err := r.callMethod(http.MethodPost, path+"/resolve", req, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var result ConflictState
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&result); err != nil {
		return err
	}
	if result.Version == "" || result.OperationID == "" || !json.Valid(result.Payload) {
		return errors.New("invalid conflict resolution response")
	}
	if err := c.applyLocalResolution(ctx, tx, link, deck, userID, row, result); err != nil {
		return err
	}
	return tx.Model(&row).Update("resolved_operation", result.OperationID).Error
}

func pendingConflictRows(db *gorm.DB, bindingKey string) *gorm.DB {
	return db.Where("binding_key = ? AND COALESCE(resolved_operation, '') = '' AND entity IN ?",
		bindingKey, []string{store.SyncEntityNote, store.SyncEntityNoteType})
}

func (c Client) applyLocalResolution(ctx context.Context, tx *gorm.DB, link *binding, deck *store.Deck,
	userID uint64, row syncConflict, state ConflictState) error {
	var bases map[string]base
	if err := json.Unmarshal([]byte(link.Baseline), &bases); err != nil {
		return err
	}
	if bases == nil {
		bases = make(map[string]base)
	}
	if err := c.applyConflictSnapshot(store.WithActor(ctx, userID), tx, deck, row, state, bases); err != nil {
		return err
	}
	// Save a copy so the preview cannot change the baseline held in memory.
	snapshot := *link
	return saveBaseline(tx, &snapshot, bases)
}

func (c Client) applyConflictSnapshot(ctx context.Context, tx *gorm.DB, deck *store.Deck, row syncConflict,
	state ConflictState, bases map[string]base) error {
	byRemote, _, err := loadSyncTypeMaps(tx, row.BindingKey)
	if err != nil {
		return err
	}
	if row.Entity == store.SyncEntityNoteType {
		return resolveLocalType(ctx, tx, deck.ID, row, state, byRemote[row.EntityID])
	}
	change := syncChange{Entity: row.Entity, EntityID: row.EntityID, Version: state.Version, Operation: store.SyncOpUpsert, Payload: state.Payload}
	if ConflictPayloadDeleted(state.Payload) {
		return c.applyRemoteNoteDelete(ctx, tx, deck, change, row.LocalID, bases)
	}
	return c.applyRemoteNoteUpsert(ctx, tx, deck, change, row.LocalID, bases, byRemote)
}

func matchesReviewedPayload(left, right json.RawMessage) bool {
	decode := func(raw json.RawMessage) (any, error) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var value any
		err := dec.Decode(&value)
		return value, err
	}
	a, e1 := decode(left)
	b, e2 := decode(right)
	return e1 == nil && e2 == nil && digest(a) == digest(b)
}

func (c Client) applyServerDecision(ctx context.Context, r remote, tx *gorm.DB, remoteDeckID string, deck *store.Deck,
	row syncConflict, change syncChange, bases map[string]base) (bool, error) {
	var state ConflictState
	if _, err := r.get(conflictPath(remoteDeckID)+"/"+row.Entity+"/"+row.EntityID, &state); err != nil {
		return false, err
	}
	if state.OperationID != change.OperationID || len(state.ReviewedLocal) == 0 {
		return false, nil
	}
	local, err := readLocalConflictState(ctx, tx, deck.ID, row)
	if err != nil || !matchesReviewedPayload(local.Payload, state.ReviewedLocal) {
		return false, err
	}
	// A server decision applies only if the version reviewed on the server still
	// matches the replica and the selected content passes local write checks.
	err = tx.Transaction(func(nested *gorm.DB) error {
		return c.applyConflictSnapshot(store.WithActor(ctx, deck.OwnerUserID), nested, deck, row, state, bases)
	})
	if err != nil {
		if errors.Is(err, store.ErrCardRemovalUnconfirmed) || errors.Is(err, store.ErrNoteTypeInUse) || errors.Is(err, store.ErrNoteTypePurgeUnconfirmed) {
			return false, nil
		}
		return false, err
	}
	err = tx.Where("binding_key = ? AND entity = ? AND entity_id = ?", row.BindingKey, row.Entity, row.EntityID).Delete(&syncConflict{}).Error
	return err == nil, err
}

func resolveLocalType(ctx context.Context, tx *gorm.DB, deckID uint64, row syncConflict, state ConflictState, mapping syncTypeMap) error {
	var nt store.NoteType
	err := tx.Take(&nt, "deck_id = ? AND public_id = ?", deckID, row.LocalID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	exists := err == nil
	nts := store.NewNoteTypeStore(tx)
	if ConflictPayloadDeleted(state.Payload) {
		if exists {
			if _, err := nts.Delete(ctx, nt.ID, store.NoteTypeDeleteOptions{ExpectedVersion: &nt.Version}); err != nil {
				return err
			}
		}
		if mapping.RemoteID == "" {
			return nil
		}
		mapping.Deleted, mapping.RemoteVersion = true, state.Version
		return tx.Save(&mapping).Error
	}
	var payload syncTypePayload
	if err := json.Unmarshal(state.Payload, &payload); err != nil {
		return fmt.Errorf("decode conflict note type: %w", err)
	}
	raw, err := json.Marshal(payload.Config)
	if err != nil {
		return err
	}
	cfg := payload.Config
	if exists {
		local, err := nt.Config()
		if err != nil {
			return err
		}
		if mapping.ConfigJSON != "" {
			previous, err := decodeTypeMapConfig(mapping)
			if err != nil {
				return err
			}
			if mapping.LocalConfigJSON != "" {
				if err := json.Unmarshal([]byte(mapping.LocalConfigJSON), &local); err != nil {
					return err
				}
			}
			cfg = remapTypeConfig(cfg, previous, local)
		}
		nt.Name = payload.Name
		if _, err := nts.Update(ctx, &nt, cfg, store.NoteTypeUpdateOptions{
			ExpectedVersion: nt.Version, ConfirmCardRemoval: state.ConfirmCardRemoval,
		}); err != nil {
			return err
		}
	} else {
		nt = store.NoteType{PublicID: row.LocalID, DeckID: deckID, Name: payload.Name}
		if err := nts.Create(ctx, &nt, cfg); err != nil {
			return err
		}
	}
	mapping = syncTypeMap{BindingKey: row.BindingKey, RemoteID: row.EntityID, LocalID: nt.ID,
		ConfigJSON: string(raw), LocalConfigJSON: nt.ConfigJSON, LocalName: nt.Name, LocalVersion: nt.Version, RemoteVersion: state.Version}
	return tx.Save(&mapping).Error
}
