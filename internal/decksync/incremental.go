package decksync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"git.nite07.com/nite/engram/internal/notetype"
	"git.nite07.com/nite/engram/internal/store"
)

type syncCursor struct {
	BindingKey string `gorm:"primaryKey"`
	Stream     string `gorm:"primaryKey"`
	Cursor     string
}

func (syncCursor) TableName() string { return "client_sync_cursors" }

type syncTypeMap struct {
	BindingKey string `gorm:"primaryKey"`
	RemoteID   string `gorm:"primaryKey"`
	LocalID    uint64
	ConfigJSON string
}

func (syncTypeMap) TableName() string { return "client_sync_type_maps" }

// syncConflict records one entity whose local and remote versions diverged.
// The local entity is kept untouched while the conflict remains unresolved.
type syncConflict struct {
	BindingKey    string `gorm:"primaryKey"`
	Entity        string `gorm:"primaryKey;size:32"`
	EntityID      string `gorm:"primaryKey;size:128"`
	LocalID       string
	BaseVersion   string
	LocalVersion  string
	LocalPayload  string `gorm:"type:text"`
	RemoteVersion string
	RemotePayload string `gorm:"type:text"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (syncConflict) TableName() string { return "client_sync_conflicts" }

type syncChange struct {
	Entity      string          `json:"entity"`
	EntityID    string          `json:"entity_id"`
	Version     string          `json:"version"`
	BaseVersion string          `json:"base_version"`
	Operation   string          `json:"operation"`
	Payload     json.RawMessage `json:"payload"`
}

type syncChangePage struct {
	Changes   []syncChange `json:"changes"`
	Cursor    string       `json:"cursor"`
	Highwater string       `json:"highwater"`
	HasMore   bool         `json:"has_more"`
}

type syncNotePayload struct {
	NoteTypeID     string            `json:"note_type_id"`
	Fields         map[string]string `json:"fields"`
	MarkdownFields map[string]string `json:"markdown_fields,omitempty"`
	Tags           []string          `json:"tags"`
	SourceURL      *string           `json:"source_url,omitempty"`
	Extra          json.RawMessage   `json:"extra,omitempty"`
}

type syncTypePayload struct {
	Name   string          `json:"name"`
	Config notetype.Config `json:"config"`
}

type syncPushOperation struct {
	OperationID string          `json:"operation_id"`
	Entity      string          `json:"entity"`
	EntityID    string          `json:"entity_id"`
	Version     string          `json:"version,omitempty"`
	Operation   string          `json:"operation"`
	Payload     json.RawMessage `json:"payload"`
}

type syncPushResult struct {
	OperationID string `json:"operation_id"`
	Status      string `json:"status"`
	Code        string `json:"code"`
	Version     string `json:"version"`
}

type syncPushResponse struct {
	Results []syncPushResult `json:"results"`
}

type pendingSyncOperation struct {
	operation syncPushOperation
	entityID  string
	payload   syncNotePayload
	hash      string
}

var errSyncSchemaMismatch = errors.New("note type schema does not map to the remote type")

func (r remote) pullChanges(deckPath, cursor string, limit int) (syncChangePage, error) {
	query := url.Values{}
	query.Set("stream", store.SyncStreamContent)
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	if limit > 0 {
		query.Set("limit", strconv.Itoa(limit))
	}
	res, err := r.callMethod(http.MethodGet, "/sync"+deckPath+"/changes?"+query.Encode(), nil, "")
	if err != nil {
		return syncChangePage{}, err
	}
	defer res.Body.Close()
	var page syncChangePage
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(&page); err != nil {
		return syncChangePage{}, err
	}
	return page, nil
}

func (r remote) pushChanges(deckPath string, operations []syncPushOperation) ([]syncPushResult, error) {
	body := map[string]any{"stream": store.SyncStreamContent, "operations": operations}
	res, err := r.callMethod(http.MethodPost, "/sync"+deckPath+"/changes", body, "")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out syncPushResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

func (r remote) ackChanges(deckPath, cursor string) error {
	body := map[string]any{"stream": store.SyncStreamContent, "cursor": cursor}
	res, err := r.callMethod(http.MethodPut, "/sync"+deckPath+"/ack", body, "")
	if err != nil {
		return err
	}
	res.Body.Close()
	return nil
}

func normalizeIncrementalPayload(p syncNotePayload) syncNotePayload {
	p.Tags = store.NormalizeTags(p.Tags)
	if p.Tags == nil {
		p.Tags = []string{}
	}
	if len(p.MarkdownFields) == 0 {
		p.MarkdownFields = nil
	}
	if len(p.Extra) > 0 {
		trimmed := strings.TrimSpace(string(p.Extra))
		if trimmed == "" || trimmed == "null" {
			p.Extra = nil
		}
	}
	return p
}

func incrementalPayloadHash(payload syncNotePayload) string {
	payload = normalizeIncrementalPayload(payload)
	raw, _ := json.Marshal(payload)
	return digest(json.RawMessage(raw))
}

func payloadFromSnapshot(n note) syncNotePayload {
	return normalizeIncrementalPayload(syncNotePayload{
		NoteTypeID: n.Type, Fields: n.Fields, MarkdownFields: n.Markdown,
		Tags: n.Tags, SourceURL: n.SourceURL, Extra: n.Extra,
	})
}

func compatibleNoteTypes(local, remote notetype.Config) bool {
	if local.Kind != remote.Kind || len(local.Fields) != len(remote.Fields) || len(local.Templates) != len(remote.Templates) {
		return false
	}
	for i := range local.Fields {
		if local.Fields[i].Name != remote.Fields[i].Name {
			return false
		}
	}
	for i := range local.Templates {
		if local.Templates[i].Name != remote.Templates[i].Name {
			return false
		}
	}
	return true
}

// bindIncrementalBaseline records the local-to-remote type mappings and the
// canonical payload hashes for a freshly imported protocol-2 replica. APKG
// import assigns fresh field and template ids, so note identity is matched
// through the imported notes and then through field/template names.
func bindIncrementalBaseline(ctx context.Context, tx *gorm.DB, link *binding, deckID uint64, notes []note, types map[string]remoteNoteType) error {
	var bases map[string]base
	if err := json.Unmarshal([]byte(link.Baseline), &bases); err != nil {
		return err
	}
	if err := bindIncrementalNoteTypeMaps(ctx, tx, link.Key, deckID, bases, types); err != nil {
		return err
	}
	for i := range notes {
		n := notes[i]
		b, ok := bases[n.ID]
		if !ok {
			continue
		}
		b.Revision = n.Revision
		b.Hash = incrementalPayloadHash(payloadFromSnapshot(n))
		bases[n.ID] = b
	}
	raw, err := json.Marshal(bases)
	if err != nil {
		return err
	}
	link.Baseline = string(raw)
	return nil
}

// bindIncrementalNoteTypeMaps recreates the remote-to-local note type mapping.
// Callers rewrite the note baseline themselves (fresh download) or reconcile
// it against the legacy baselines (in-place upgrade).
func bindIncrementalNoteTypeMaps(ctx context.Context, tx *gorm.DB, bindingKey string, deckID uint64,
	bases map[string]base, types map[string]remoteNoteType) error {
	localTypes, err := store.NewNoteTypeStore(tx).ListByDeck(ctx, deckID)
	if err != nil {
		return err
	}
	localCfg := make(map[uint64]notetype.Config, len(localTypes))
	for i := range localTypes {
		cfg, err := localTypes[i].Config()
		if err != nil {
			return err
		}
		localCfg[localTypes[i].ID] = cfg
	}
	remoteToLocal := map[string]uint64{}
	for noteID, b := range bases {
		if b.Type == "" {
			// Remote notes added since the legacy download are imported after
			// the type mappings exist.
			continue
		}
		var live store.Note
		if err := tx.Where("public_id = ? AND deck_id = ?", b.Local, deckID).Take(&live).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				// A locally deleted note still keeps its baseline entry so the
				// upgrade can push the pending delete after the mapping exists.
				continue
			}
			return fmt.Errorf("baseline note %s has no local row: %w", noteID, err)
		}
		if live.NoteTypeID == nil {
			return fmt.Errorf("local note %s has no note type", live.PublicID)
		}
		if prev, ok := remoteToLocal[b.Type]; ok && prev != *live.NoteTypeID {
			return fmt.Errorf("remote note type %s maps to multiple local types", b.Type)
		}
		remoteToLocal[b.Type] = *live.NoteTypeID
	}
	used := map[uint64]bool{}
	for _, localID := range remoteToLocal {
		used[localID] = true
	}
	for remoteID, info := range types {
		localID, matched := remoteToLocal[remoteID]
		if !matched {
			for i := range localTypes {
				if !used[localTypes[i].ID] && digest(localCfg[localTypes[i].ID]) == digest(info.Config) {
					localID, matched = localTypes[i].ID, true
					break
				}
			}
		}
		if !matched {
			for i := range localTypes {
				if !used[localTypes[i].ID] && compatibleNoteTypes(localCfg[localTypes[i].ID], info.Config) {
					localID, matched = localTypes[i].ID, true
					break
				}
			}
		}
		if !matched {
			name := strings.TrimSpace(info.Name)
			if name == "" {
				name = "Note type"
			}
			nt := store.NoteType{DeckID: deckID, Name: name}
			if err := store.NewNoteTypeStore(tx).Create(ctx, &nt, info.Config); err != nil {
				return fmt.Errorf("create local note type for %s: %w", remoteID, err)
			}
			localID, matched = nt.ID, true
		}
		used[localID] = true
		configRaw, err := json.Marshal(info.Config)
		if err != nil {
			return err
		}
		if err := tx.Create(&syncTypeMap{
			BindingKey: bindingKey, RemoteID: remoteID, LocalID: localID, ConfigJSON: string(configRaw),
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

func loadSyncTypeMaps(tx *gorm.DB, key string) (map[string]syncTypeMap, map[uint64]syncTypeMap, error) {
	var rows []syncTypeMap
	if err := tx.Where("binding_key = ?", key).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	byRemote := make(map[string]syncTypeMap, len(rows))
	byLocal := make(map[uint64]syncTypeMap, len(rows))
	for _, row := range rows {
		byRemote[row.RemoteID] = row
		byLocal[row.LocalID] = row
	}
	return byRemote, byLocal, nil
}

func decodeTypeMapConfig(row syncTypeMap) (notetype.Config, error) {
	var cfg notetype.Config
	if err := json.Unmarshal([]byte(row.ConfigJSON), &cfg); err != nil {
		return notetype.Config{}, fmt.Errorf("decode remote note type %s: %w", row.RemoteID, err)
	}
	return cfg, nil
}

func localIncrementalPayload(ctx context.Context, tx *gorm.DB, note *store.Note, row syncTypeMap) (syncNotePayload, error) {
	if note.NoteTypeID == nil {
		return syncNotePayload{}, errors.New("local note has no note type")
	}
	localType, err := store.NewNoteTypeStore(tx).ByID(ctx, *note.NoteTypeID)
	if err != nil {
		return syncNotePayload{}, err
	}
	localCfg, err := localType.Config()
	if err != nil {
		return syncNotePayload{}, err
	}
	remoteCfg, err := decodeTypeMapConfig(row)
	if err != nil {
		return syncNotePayload{}, err
	}
	remoteByName := make(map[string]string, len(remoteCfg.Fields))
	for _, field := range remoteCfg.Fields {
		remoteByName[field.Name] = field.ID
	}
	localByName := make(map[string]string, len(localCfg.Fields))
	for _, field := range localCfg.Fields {
		localByName[field.Name] = field.ID
	}
	for _, field := range remoteCfg.Fields {
		if _, ok := localByName[field.Name]; !ok {
			return syncNotePayload{}, fmt.Errorf("%w: remote field %q is missing locally", errSyncSchemaMismatch, field.Name)
		}
	}
	localValues := store.NoteFieldValues(note.FieldsJSON)
	localMarkdown := store.MarkdownFieldSources(note.MarkdownFieldsJSON)
	payload := syncNotePayload{
		NoteTypeID: row.RemoteID, Fields: map[string]string{}, MarkdownFields: map[string]string{},
		Tags: store.TagsOrEmpty(note.TagsJSON), SourceURL: note.SourceURL,
	}
	for _, localField := range localCfg.Fields {
		remoteID := remoteByName[localField.Name]
		if remoteID == "" {
			if strings.TrimSpace(localValues[localField.ID]) != "" {
				return syncNotePayload{}, fmt.Errorf("%w: local field %q has no remote counterpart", errSyncSchemaMismatch, localField.Name)
			}
			continue
		}
		value, ok := localValues[localField.ID]
		if !ok {
			value = ""
		}
		payload.Fields[remoteID] = value
		if source, has := localMarkdown[localField.ID]; has {
			payload.MarkdownFields[remoteID] = source
		}
	}
	if len(payload.MarkdownFields) == 0 {
		payload.MarkdownFields = nil
	}
	if note.ExtraJSON != nil {
		extra := strings.TrimSpace(*note.ExtraJSON)
		if extra != "" && extra != "null" && json.Valid([]byte(extra)) {
			payload.Extra = json.RawMessage(extra)
		}
	}
	return normalizeIncrementalPayload(payload), nil
}

func deterministicOperationID(bindingKey, entityID, baseVersion, payloadHash string) string {
	namespace := uuid.MustParse("7c49c7ae-47d1-4d32-950a-6e40fdd00f62")
	return uuid.NewSHA1(namespace, []byte(bindingKey+"\x00"+entityID+"\x00"+baseVersion+"\x00"+payloadHash)).String()
}

func (c Client) loadLocalNotes(ctx context.Context, db *gorm.DB, localDeckID uint64) ([]store.Note, error) {
	var notes []store.Note
	err := db.WithContext(ctx).Where("deck_id = ?", localDeckID).Order("id ASC").Find(&notes).Error
	return notes, err
}

func saveBaseline(tx *gorm.DB, link *binding, bases map[string]base) error {
	raw, err := json.Marshal(bases)
	if err != nil {
		return err
	}
	link.Baseline = string(raw)
	return tx.Model(&binding{}).Where("key = ?", link.Key).Update("baseline", link.Baseline).Error
}

func conflictKey(entity, entityID string) string { return entity + "\x00" + entityID }

func loadSyncConflicts(db *gorm.DB, key string) (map[string]syncConflict, error) {
	var rows []syncConflict
	if err := db.Where("binding_key = ?", key).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]syncConflict, len(rows))
	for _, row := range rows {
		out[conflictKey(row.Entity, row.EntityID)] = row
	}
	return out, nil
}

func saveLocalConflict(tx *gorm.DB, conflict syncConflict) error {
	if conflict.CreatedAt.IsZero() {
		conflict.CreatedAt = time.Now().UTC()
	}
	conflict.UpdatedAt = time.Now().UTC()
	return tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "binding_key"}, {Name: "entity"}, {Name: "entity_id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"local_id", "base_version", "local_version", "local_payload",
			"remote_version", "remote_payload", "updated_at",
		}),
	}).Create(&conflict).Error
}

func countSyncConflicts(db *gorm.DB, key string) (int64, error) {
	var count int64
	err := db.Model(&syncConflict{}).Where("binding_key = ?", key).Count(&count).Error
	return count, err
}

func syncChangePayloadText(change syncChange) string {
	if change.Operation == store.SyncOpDelete {
		return `{"deleted":true}`
	}
	return string(change.Payload)
}

func (c Client) pushIncremental(ctx context.Context, r remote, db *gorm.DB, userID uint64, remoteDeckID string, link *binding, out *Result) error {
	var deck store.Deck
	if err := db.Take(&deck, "public_id = ? AND owner_user_id = ?", link.LocalID, userID).Error; err != nil {
		return err
	}
	_, byLocal, err := loadSyncTypeMaps(db, link.Key)
	if err != nil {
		return err
	}
	conflicts, err := loadSyncConflicts(db, link.Key)
	if err != nil {
		return err
	}
	var bases map[string]base
	if err := json.Unmarshal([]byte(link.Baseline), &bases); err != nil {
		return err
	}
	localNotes, err := c.loadLocalNotes(ctx, db, deck.ID)
	if err != nil {
		return err
	}
	liveLocal := make(map[string]store.Note, len(localNotes))
	baselineLocal := make(map[string]bool)
	for _, b := range bases {
		baselineLocal[b.Local] = true
	}
	for i := range localNotes {
		liveLocal[localNotes[i].PublicID] = localNotes[i]
	}
	var pending []pendingSyncOperation
	for i := range localNotes {
		n := &localNotes[i]
		if baselineLocal[n.PublicID] {
			continue
		}
		if _, blocked := conflicts[conflictKey(store.SyncEntityNote, n.PublicID)]; blocked {
			continue
		}
		if n.NoteTypeID == nil {
			out.Conflicts++
			continue
		}
		row, ok := byLocal[*n.NoteTypeID]
		if !ok {
			out.Conflicts++
			continue
		}
		payload, err := localIncrementalPayload(ctx, db, n, row)
		if err != nil {
			if errors.Is(err, errSyncSchemaMismatch) {
				out.Conflicts++
				continue
			}
			return err
		}
		raw, _ := json.Marshal(payload)
		hash := incrementalPayloadHash(payload)
		opID := deterministicOperationID(link.Key, n.PublicID, "", hash)
		pending = append(pending, pendingSyncOperation{
			operation: syncPushOperation{
				OperationID: opID, Entity: store.SyncEntityNote, EntityID: n.PublicID,
				Operation: store.SyncOpUpsert, Payload: raw,
			},
			entityID: n.PublicID, payload: payload, hash: hash,
		})
	}
	for entityID, b := range bases {
		if _, blocked := conflicts[conflictKey(store.SyncEntityNote, entityID)]; blocked {
			continue
		}
		n, ok := liveLocal[b.Local]
		if !ok {
			hash := incrementalPayloadHash(syncNotePayload{Tags: []string{}})
			opID := deterministicOperationID(link.Key, entityID, b.Revision, hash+"\x00delete")
			pending = append(pending, pendingSyncOperation{
				operation: syncPushOperation{
					OperationID: opID, Entity: store.SyncEntityNote, EntityID: entityID,
					Version: b.Revision, Operation: store.SyncOpDelete, Payload: json.RawMessage(`{"deleted":true}`),
				},
				entityID: entityID, hash: hash,
			})
			continue
		}
		if n.NoteTypeID == nil {
			out.Conflicts++
			continue
		}
		row, ok := byLocal[*n.NoteTypeID]
		if !ok {
			out.Conflicts++
			continue
		}
		payload, err := localIncrementalPayload(ctx, db, &n, row)
		if err != nil {
			if errors.Is(err, errSyncSchemaMismatch) {
				out.Conflicts++
				continue
			}
			return err
		}
		hash := incrementalPayloadHash(payload)
		if hash == b.Hash {
			continue
		}
		raw, _ := json.Marshal(payload)
		opID := deterministicOperationID(link.Key, entityID, b.Revision, hash)
		pending = append(pending, pendingSyncOperation{
			operation: syncPushOperation{
				OperationID: opID, Entity: store.SyncEntityNote, EntityID: entityID,
				Version: b.Revision, Operation: store.SyncOpUpsert, Payload: raw,
			},
			entityID: entityID, payload: payload, hash: hash,
		})
	}
	sort.Slice(pending, func(i, j int) bool {
		if pending[i].entityID == pending[j].entityID {
			return pending[i].operation.Operation < pending[j].operation.Operation
		}
		return pending[i].entityID < pending[j].entityID
	})
	const batchSize = 200
	for start := 0; start < len(pending); start += batchSize {
		end := min(start+batchSize, len(pending))
		batch := pending[start:end]
		operations := make([]syncPushOperation, len(batch))
		for i := range batch {
			operations[i] = batch[i].operation
		}
		results, err := r.pushChanges("/decks/"+remoteDeckID, operations)
		if err != nil {
			return err
		}
		if len(results) != len(batch) {
			return errors.New("sync push result count mismatch")
		}
		byOperation := make(map[string]syncPushResult, len(results))
		for _, result := range results {
			byOperation[result.OperationID] = result
		}
		changed := false
		var newConflicts []syncConflict
		for _, item := range batch {
			result, ok := byOperation[item.operation.OperationID]
			if !ok {
				return errors.New("sync push result is missing an operation")
			}
			switch result.Status {
			case "applied", "duplicate":
				if item.operation.Operation == store.SyncOpDelete {
					delete(bases, item.entityID)
				} else {
					b := bases[item.entityID]
					if b.Local == "" {
						b.Local = item.entityID
					}
					b.Type = item.payload.NoteTypeID
					b.Hash = item.hash
					b.Revision = result.Version
					bases[item.entityID] = b
				}
				out.Pushed++
				changed = true
			case "conflict":
				if result.Code == "sync_operation_conflict" || result.Code == "invalid_request" {
					out.Conflicts++
					continue
				}
				b := bases[item.entityID]
				localID := item.entityID
				if b.Local != "" {
					localID = b.Local
				}
				now := time.Now().UTC()
				conflict := syncConflict{
					BindingKey: link.Key, Entity: store.SyncEntityNote, EntityID: item.entityID,
					LocalID: localID, BaseVersion: item.operation.Version, LocalVersion: item.operation.Version,
					LocalPayload: string(item.operation.Payload), RemoteVersion: result.Version,
					CreatedAt: now, UpdatedAt: now,
				}
				newConflicts = append(newConflicts, conflict)
				conflicts[conflictKey(store.SyncEntityNote, item.entityID)] = conflict
			default:
				if result.Code == "not_found" && item.operation.Version != "" {
					if item.operation.Operation == store.SyncOpDelete {
						// Both sides already agree that the entity is gone.
						delete(bases, item.entityID)
						out.Pushed++
						changed = true
						continue
					}
					// The update targets an entity the server no longer has,
					// typically because another device deleted it. Preserve
					// the local edit as a conflict instead of dropping it.
					b := bases[item.entityID]
					localID := item.entityID
					if b.Local != "" {
						localID = b.Local
					}
					now := time.Now().UTC()
					conflict := syncConflict{
						BindingKey: link.Key, Entity: store.SyncEntityNote, EntityID: item.entityID,
						LocalID: localID, BaseVersion: item.operation.Version, LocalVersion: item.operation.Version,
						LocalPayload: string(item.operation.Payload), RemoteVersion: "deleted",
						RemotePayload: `{"deleted":true}`, CreatedAt: now, UpdatedAt: now,
					}
					newConflicts = append(newConflicts, conflict)
					conflicts[conflictKey(store.SyncEntityNote, item.entityID)] = conflict
					continue
				}
				out.Conflicts++
			}
		}
		if changed || len(newConflicts) > 0 {
			if err := db.Transaction(func(tx *gorm.DB) error {
				if changed {
					if err := saveBaseline(tx, link, bases); err != nil {
						return err
					}
				}
				for _, conflict := range newConflicts {
					if err := saveLocalConflict(tx, conflict); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c Client) applyRemoteNoteTypeChange(ctx context.Context, tx *gorm.DB, deck *store.Deck, bindingKey string,
	change syncChange, byRemote *map[string]syncTypeMap, byLocal *map[uint64]syncTypeMap) error {
	if change.Operation == store.SyncOpDelete {
		if row, ok := (*byRemote)[change.EntityID]; ok {
			delete(*byRemote, change.EntityID)
			delete(*byLocal, row.LocalID)
			if err := tx.Where("binding_key = ? AND remote_id = ?", bindingKey, change.EntityID).Delete(&syncTypeMap{}).Error; err != nil {
				return err
			}
		}
		return nil
	}
	if change.Operation != store.SyncOpUpsert {
		return fmt.Errorf("unsupported note type operation %s", change.Operation)
	}
	var payload syncTypePayload
	if err := json.Unmarshal(change.Payload, &payload); err != nil {
		return fmt.Errorf("decode remote note type %s: %w", change.EntityID, err)
	}
	configRaw, err := json.Marshal(payload.Config)
	if err != nil {
		return err
	}
	if row, ok := (*byRemote)[change.EntityID]; ok {
		row.ConfigJSON = string(configRaw)
		if err := tx.Model(&syncTypeMap{}).
			Where("binding_key = ? AND remote_id = ?", bindingKey, change.EntityID).
			Update("config_json", row.ConfigJSON).Error; err != nil {
			return err
		}
		(*byRemote)[row.RemoteID] = row
		(*byLocal)[row.LocalID] = row
		return nil
	}
	name := strings.TrimSpace(payload.Name)
	if name == "" {
		name = "Note type"
	}
	nt := store.NoteType{DeckID: deck.ID, Name: name}
	if err := store.NewNoteTypeStore(tx).Create(ctx, &nt, payload.Config); err != nil {
		return fmt.Errorf("create local note type for %s: %w", change.EntityID, err)
	}
	row := syncTypeMap{BindingKey: bindingKey, RemoteID: change.EntityID, LocalID: nt.ID, ConfigJSON: string(configRaw)}
	if err := tx.Create(&row).Error; err != nil {
		return err
	}
	(*byRemote)[row.RemoteID] = row
	(*byLocal)[row.LocalID] = row
	return nil
}

func (c Client) applyRemoteNoteUpsert(ctx context.Context, tx *gorm.DB, deck *store.Deck, change syncChange,
	localPublicID string, bases map[string]base, byRemoteType map[string]syncTypeMap) error {
	var payload syncNotePayload
	if err := json.Unmarshal(change.Payload, &payload); err != nil {
		return fmt.Errorf("decode remote note %s: %w", change.EntityID, err)
	}
	payload = normalizeIncrementalPayload(payload)
	typeRow, ok := byRemoteType[payload.NoteTypeID]
	if !ok {
		return fmt.Errorf("remote note type %s is not mapped locally", payload.NoteTypeID)
	}
	localType, err := store.NewNoteTypeStore(tx).ByID(ctx, typeRow.LocalID)
	if err != nil {
		return err
	}
	localCfg, err := localType.Config()
	if err != nil {
		return err
	}
	remoteCfg, err := decodeTypeMapConfig(typeRow)
	if err != nil {
		return err
	}
	localByName := make(map[string]string, len(localCfg.Fields))
	for _, field := range localCfg.Fields {
		localByName[field.Name] = field.ID
	}
	fields := make(map[string]any, len(payload.Fields))
	for _, remoteField := range remoteCfg.Fields {
		value, hasValue := payload.Fields[remoteField.ID]
		source, hasMarkdown := payload.MarkdownFields[remoteField.ID]
		localID := localByName[remoteField.Name]
		if localID == "" {
			if (hasValue && value != "") || hasMarkdown {
				return fmt.Errorf("remote note %s field %q has no local mapping", change.EntityID, remoteField.Name)
			}
			continue
		}
		if hasMarkdown {
			fields[localID] = map[string]any{"markdown": source}
		} else {
			fields[localID] = value
		}
	}
	var sourceURL, extraJSON *string
	if payload.SourceURL != nil {
		value := *payload.SourceURL
		sourceURL = &value
	}
	if len(payload.Extra) > 0 {
		value := string(payload.Extra)
		extraJSON = &value
	}
	ns := store.NewNoteStore(tx)
	var existing store.Note
	err = tx.Where("public_id = ? AND deck_id = ?", localPublicID, deck.ID).Take(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		note := store.Note{
			PublicID: localPublicID, DeckID: deck.ID, NoteTypeID: &localType.ID,
			TagsJSON: store.TagsJSON(payload.Tags), SourceURL: sourceURL, ExtraJSON: extraJSON,
			Source: store.Ptr("sync"),
		}
		if _, err := ns.Create(ctx, &note, fields); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		note := store.Note{
			ID: existing.ID, PublicID: existing.PublicID, DeckID: deck.ID, NoteTypeID: &localType.ID,
			TagsJSON: store.TagsJSON(payload.Tags), SourceURL: sourceURL, ExtraJSON: extraJSON,
		}
		if _, err := ns.Update(ctx, &note, fields); err != nil {
			return err
		}
	}
	b := bases[change.EntityID]
	b.Local = localPublicID
	b.Type = payload.NoteTypeID
	b.Hash = incrementalPayloadHash(payload)
	b.Revision = change.Version
	bases[change.EntityID] = b
	return nil
}

func (c Client) applyRemoteNoteDelete(ctx context.Context, tx *gorm.DB, deck *store.Deck, change syncChange,
	localPublicID string, bases map[string]base) error {
	var existing store.Note
	err := tx.Where("public_id = ? AND deck_id = ?", localPublicID, deck.ID).Take(&existing).Error
	if err == nil {
		if err := store.NewNoteStore(tx).Delete(ctx, existing.ID); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	delete(bases, change.EntityID)
	return nil
}

// applyRemoteNoteChange applies one remote note change unless the local copy
// also changed since the baseline. A two-sided change is stored as a conflict
// and the local copy is left untouched; the cursor still advances so unrelated
// changes are not blocked.
func (c Client) applyRemoteNoteChange(ctx context.Context, tx *gorm.DB, deck *store.Deck, bindingKey string,
	change syncChange, bases map[string]base, byRemoteType map[string]syncTypeMap, byLocalType map[uint64]syncTypeMap,
	conflicts map[string]syncConflict) (bool, error) {
	b, hasBase := bases[change.EntityID]
	localPublicID := change.EntityID
	if hasBase && b.Local != "" {
		localPublicID = b.Local
	}
	var live store.Note
	err := tx.Where("public_id = ? AND deck_id = ?", localPublicID, deck.ID).Take(&live).Error
	liveExists := err == nil
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	var computed *syncNotePayload
	if liveExists && live.NoteTypeID != nil {
		if row, ok := byLocalType[*live.NoteTypeID]; ok {
			payload, err := localIncrementalPayload(ctx, tx, &live, row)
			if err != nil {
				if !errors.Is(err, errSyncSchemaMismatch) {
					return false, err
				}
			} else {
				computed = &payload
			}
		}
	}
	localChanged := false
	if hasBase {
		if !liveExists {
			localChanged = true
		} else if b.Hash == "" || computed == nil {
			localChanged = true
		} else if incrementalPayloadHash(*computed) != b.Hash {
			localChanged = true
		}
	} else if liveExists {
		localChanged = true
	}
	if localChanged {
		localPayload := `{"deleted":true}`
		if liveExists {
			if computed != nil {
				raw, _ := json.Marshal(computed)
				localPayload = string(raw)
			} else {
				raw, _ := json.Marshal(map[string]any{
					"note_type_id": live.NoteTypeID,
					"fields":       store.NoteFieldValues(live.FieldsJSON),
					"tags":         store.TagsOrEmpty(live.TagsJSON),
				})
				localPayload = string(raw)
			}
		}
		now := time.Now().UTC()
		conflict := syncConflict{
			BindingKey: bindingKey, Entity: store.SyncEntityNote, EntityID: change.EntityID,
			LocalID: localPublicID, BaseVersion: b.Revision, LocalVersion: b.Revision,
			LocalPayload: localPayload, RemoteVersion: change.Version,
			RemotePayload: syncChangePayloadText(change), CreatedAt: now, UpdatedAt: now,
		}
		if err := saveLocalConflict(tx, conflict); err != nil {
			return false, err
		}
		conflicts[conflictKey(store.SyncEntityNote, change.EntityID)] = conflict
		return false, nil
	}
	switch change.Operation {
	case store.SyncOpDelete:
		if err := c.applyRemoteNoteDelete(ctx, tx, deck, change, localPublicID, bases); err != nil {
			return false, err
		}
	case store.SyncOpUpsert:
		if err := c.applyRemoteNoteUpsert(ctx, tx, deck, change, localPublicID, bases, byRemoteType); err != nil {
			return false, err
		}
	default:
		return false, fmt.Errorf("unsupported sync operation %s", change.Operation)
	}
	return true, nil
}

func (c Client) pullIncremental(ctx context.Context, r remote, db *gorm.DB, remoteDeckID string, link *binding, out *Result) error {
	var localDeck store.Deck
	if err := db.Take(&localDeck, "public_id = ?", link.LocalID).Error; err != nil {
		return err
	}
	var cursorRow syncCursor
	if err := db.Where("binding_key = ? AND stream = ?", link.Key, store.SyncStreamContent).Take(&cursorRow).Error; err != nil {
		return err
	}
	byRemoteType, byLocalType, err := loadSyncTypeMaps(db, link.Key)
	if err != nil {
		return err
	}
	conflicts, err := loadSyncConflicts(db, link.Key)
	if err != nil {
		return err
	}
	for {
		page, err := r.pullChanges("/decks/"+remoteDeckID, cursorRow.Cursor, 100)
		if err != nil {
			return err
		}
		err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var bases map[string]base
			if err := json.Unmarshal([]byte(link.Baseline), &bases); err != nil {
				return err
			}
			for _, change := range page.Changes {
				key := conflictKey(change.Entity, change.EntityID)
				if conflict, ok := conflicts[key]; ok {
					conflict.RemoteVersion = change.Version
					conflict.RemotePayload = syncChangePayloadText(change)
					conflict.UpdatedAt = time.Now().UTC()
					if err := saveLocalConflict(tx, conflict); err != nil {
						return err
					}
					conflicts[key] = conflict
					continue
				}
				switch change.Entity {
				case store.SyncEntityNoteType:
					if err := c.applyRemoteNoteTypeChange(ctx, tx, &localDeck, link.Key, change, &byRemoteType, &byLocalType); err != nil {
						return err
					}
				case store.SyncEntityNote:
					applied, err := c.applyRemoteNoteChange(ctx, tx, &localDeck, link.Key, change, bases, byRemoteType, byLocalType, conflicts)
					if err != nil {
						return err
					}
					if applied {
						out.Pulled++
					}
				default:
					return fmt.Errorf("incremental entity %s is not supported by this client", change.Entity)
				}
			}
			if err := saveBaseline(tx, link, bases); err != nil {
				return err
			}
			row := syncCursor{BindingKey: link.Key, Stream: store.SyncStreamContent, Cursor: page.Cursor}
			return tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "binding_key"}, {Name: "stream"}},
				DoUpdates: clause.AssignmentColumns([]string{"cursor"}),
			}).Create(&row).Error
		})
		if err != nil {
			return err
		}
		cursorRow.Cursor = page.Cursor
		if !page.HasMore {
			break
		}
	}
	if cursorRow.Cursor != "" {
		if err := r.ackChanges("/decks/"+remoteDeckID, cursorRow.Cursor); err != nil {
			return err
		}
	}
	return nil
}

func (c Client) runIncremental(ctx context.Context, r remote, userID uint64, remoteDeckID string, link *binding, out *Result) error {
	db := c.DB.WithContext(ctx)
	if err := c.pushIncremental(ctx, r, db, userID, remoteDeckID, link, out); err != nil {
		return err
	}
	if err := c.pullIncremental(ctx, r, db, remoteDeckID, link, out); err != nil {
		return err
	}
	contentConflicts, err := countSyncConflicts(db, link.Key)
	if err != nil {
		return err
	}
	if out.Conflicts > 0 || contentConflicts > 0 {
		out.Conflicts += int(contentConflicts)
		return nil
	}
	// Reviews still use the existing public-prefix reconciliation. Keep it on
	// protocol-2 replicas so offline reviews continue to sync.
	var deck store.Deck
	if err := db.Take(&deck, "public_id = ? AND owner_user_id = ?", link.LocalID, userID).Error; err != nil {
		return err
	}
	var states []Progress
	if _, err := r.get("/sync/decks/"+remoteDeckID+"/progress", &states); err != nil {
		return err
	}
	return progress(r, db, userID, deck.ID, link, states, out, false)
}
