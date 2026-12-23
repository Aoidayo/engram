package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"git.nite07.com/nite/engram/internal/store"
)

type syncPullResponse struct {
	Changes   []syncChangeJSON `json:"changes"`
	Cursor    string           `json:"cursor"`
	Highwater string           `json:"highwater"`
	HasMore   bool             `json:"has_more"`
}

type syncPushResponse struct {
	Results []syncPushResult `json:"results"`
}

func pullSync(t *testing.T, h http.Handler, deckID, key, stream, cursor string) syncPullResponse {
	t.Helper()
	path := fmt.Sprintf("/api/v1/sync/decks/%s/changes?stream=%s", deckID, stream)
	if cursor != "" {
		path += "&cursor=" + cursor
	}
	status, raw := doJSON(t, h, http.MethodGet, path, key, "")
	if status != http.StatusOK {
		t.Fatalf("pull status = %d, want 200 (body %s)", status, raw)
	}
	var out syncPullResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode pull response: %v (%s)", err, raw)
	}
	return out
}

func pushSync(t *testing.T, h http.Handler, deckID, key string, operations []syncPushOperation) syncPushResponse {
	t.Helper()
	body, err := json.Marshal(map[string]any{"stream": store.SyncStreamContent, "operations": operations})
	if err != nil {
		t.Fatalf("encode push: %v", err)
	}
	status, raw := doJSON(t, h, http.MethodPost, fmt.Sprintf("/api/v1/sync/decks/%s/changes", deckID), key, string(body))
	if status != http.StatusOK {
		t.Fatalf("push status = %d, want 200 (body %s)", status, raw)
	}
	var out syncPushResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode push response: %v (%s)", err, raw)
	}
	return out
}

func notePushPayload(note *store.Note, noteTypeID string) json.RawMessage {
	fields := map[string]string{}
	for id, value := range store.NoteFieldValues(note.FieldsJSON) {
		fields[id] = value
	}
	raw, _ := json.Marshal(map[string]any{
		"note_type_id": noteTypeID,
		"fields":       fields,
		"tags":         store.TagsOrEmpty(note.TagsJSON),
	})
	return raw
}

func TestIncrementalSyncPullPushRetryConflictDeleteAndAck(t *testing.T) {
	env := newTestEnv(t, 200, 200)
	user := seedUser(t, env.db, "sync_protocol", store.RoleUser)
	deck := seedDeck(t, env.db, user.ID)
	otherDeck := seedDeck(t, env.db, user.ID)
	key := seedKey(t, env.keys, user.ID, []string{store.ScopeRead, store.ScopeWrite, store.ScopeReview}, nil)
	nt := createStockNoteType(t, env.db, deck.ID, "basic")
	router := env.router()

	initial := pullSync(t, router, deck.PublicID, key.Plaintext, store.SyncStreamContent, "")
	if len(initial.Changes) != 0 || initial.Cursor == "" || initial.Highwater == "" || initial.HasMore {
		t.Fatalf("initial pull = %+v", initial)
	}
	entityID := uuid.NewString()
	opID := uuid.NewString()
	fields := map[string]string{}
	cfg, err := nt.Config()
	if err != nil {
		t.Fatalf("decode note type: %v", err)
	}
	fields[cfg.Fields[0].ID] = "client value"
	fields[cfg.Fields[1].ID] = "client value"
	createPayload, _ := json.Marshal(map[string]any{
		"note_type_id": nt.PublicID, "fields": fields, "tags": []string{"client"},
	})
	createOp := syncPushOperation{
		OperationID: opID, Entity: store.SyncEntityNote, EntityID: entityID,
		Operation: store.SyncOpUpsert, Payload: createPayload,
	}
	created := pushSync(t, router, deck.PublicID, key.Plaintext, []syncPushOperation{createOp})
	if len(created.Results) != 1 || created.Results[0].Status != "applied" || created.Results[0].Version == "" {
		t.Fatalf("create results = %+v", created.Results)
	}
	createVersion := created.Results[0].Version
	var stored store.Note
	if err := env.db.Where("public_id = ?", entityID).Take(&stored).Error; err != nil {
		t.Fatalf("load pushed note: %v", err)
	}
	if stored.DeckID != deck.ID || stored.FieldsJSON == "" {
		t.Fatalf("pushed note = %+v", stored)
	}

	afterCreate := pullSync(t, router, deck.PublicID, key.Plaintext, store.SyncStreamContent, "")
	if len(afterCreate.Changes) != 1 || afterCreate.Changes[0].EntityID != entityID ||
		afterCreate.Changes[0].OperationID != opID || afterCreate.Changes[0].Operation != store.SyncOpUpsert {
		t.Fatalf("create changes = %+v", afterCreate.Changes)
	}

	// Response-loss retry returns duplicate without creating or updating another row.
	if got := pushSync(t, router, deck.PublicID, key.Plaintext, []syncPushOperation{createOp}); got.Results[0].Status != "duplicate" {
		t.Fatalf("create retry = %+v", got.Results)
	}
	var noteCount int64
	env.db.Model(&store.Note{}).Where("public_id = ?", entityID).Count(&noteCount)
	if noteCount != 1 {
		t.Fatalf("duplicate create made %d rows", noteCount)
	}
	changedOp := createOp
	changedOp.Payload = json.RawMessage(strings.ReplaceAll(string(createPayload), "client value", "different"))
	if got := pushSync(t, router, deck.PublicID, key.Plaintext, []syncPushOperation{changedOp}); got.Results[0].Code != "sync_operation_conflict" {
		t.Fatalf("reused operation = %+v", got.Results)
	}

	// A normal server write is visible through the same content stream.
	patch := fmt.Sprintf(`{"note_type":%q,"fields":{"front":"server edit","back":"client value"}}`, nt.PublicID)
	status, raw := doJSON(t, router, http.MethodPatch, "/api/v1/notes/"+entityID, key.Plaintext, patch)
	if status != http.StatusOK {
		t.Fatalf("patch note status = %d (body %s)", status, raw)
	}
	var current store.Note
	if err := env.db.Where("public_id = ?", entityID).Take(&current).Error; err != nil {
		t.Fatalf("reload note: %v", err)
	}
	currentVersion := store.NoteRevision(&current, nt)
	serverPage := pullSync(t, router, deck.PublicID, key.Plaintext, store.SyncStreamContent, afterCreate.Cursor)
	if len(serverPage.Changes) != 1 || serverPage.Changes[0].Version != currentVersion {
		t.Fatalf("server write page = %+v, want version %s", serverPage.Changes, currentVersion)
	}

	// A push based on the old version preserves both sides and does not append a
	// content change. Retrying the exact request returns the same conflict.
	stalePayload := json.RawMessage(strings.ReplaceAll(string(createPayload), "client value", "offline edit"))
	staleOp := syncPushOperation{
		OperationID: uuid.NewString(), Entity: store.SyncEntityNote, EntityID: entityID,
		Version: createVersion, Operation: store.SyncOpUpsert, Payload: stalePayload,
	}
	conflicted := pushSync(t, router, deck.PublicID, key.Plaintext, []syncPushOperation{staleOp})
	if conflicted.Results[0].Status != "conflict" || conflicted.Results[0].Version != currentVersion {
		t.Fatalf("stale update = %+v", conflicted.Results)
	}
	var conflicts []store.SyncConflict
	if err := env.db.Where("entity_id = ?", entityID).Find(&conflicts).Error; err != nil {
		t.Fatalf("load conflicts: %v", err)
	}
	if len(conflicts) != 1 || conflicts[0].BaseVersion != createVersion ||
		conflicts[0].RemoteVersion != currentVersion ||
		!strings.Contains(conflicts[0].BasePayload, "client value") ||
		!strings.Contains(conflicts[0].LocalPayload, "offline edit") ||
		!strings.Contains(conflicts[0].RemotePayload, "server edit") ||
		conflicts[0].OperationID != staleOp.OperationID {
		t.Fatalf("stored conflict = %+v", conflicts)
	}
	if got := pushSync(t, router, deck.PublicID, key.Plaintext, []syncPushOperation{staleOp}); got.Results[0].Status != "conflict" {
		t.Fatalf("conflict retry = %+v", got.Results)
	}
	env.db.Model(&store.SyncConflict{}).Where("entity_id = ?", entityID).Count(&noteCount)
	if noteCount != 1 {
		t.Fatalf("conflict retry made %d conflict rows", noteCount)
	}
	changedConflict := staleOp
	changedConflict.Payload = json.RawMessage(strings.ReplaceAll(string(stalePayload), "offline edit", "other edit"))
	if got := pushSync(t, router, deck.PublicID, key.Plaintext, []syncPushOperation{changedConflict}); got.Results[0].Code != "sync_operation_conflict" {
		t.Fatalf("reused conflict operation = %+v", got.Results)
	}
	pulledAfterConflict := pullSync(t, router, deck.PublicID, key.Plaintext, store.SyncStreamContent, serverPage.Cursor)
	if len(pulledAfterConflict.Changes) != 0 {
		t.Fatalf("conflict polluted content stream: %+v", pulledAfterConflict.Changes)
	}
	var unchanged store.Note
	env.db.Where("public_id = ?", entityID).Take(&unchanged)
	if unchanged.FieldsJSON != current.FieldsJSON {
		t.Fatal("conflict overwrote server content")
	}

	deleteOp := syncPushOperation{
		OperationID: uuid.NewString(), Entity: store.SyncEntityNote, EntityID: entityID,
		Version: currentVersion, Operation: store.SyncOpDelete, Payload: json.RawMessage(`{"deleted":true}`),
	}
	deleted := pushSync(t, router, deck.PublicID, key.Plaintext, []syncPushOperation{deleteOp})
	if deleted.Results[0].Status != "applied" || deleted.Results[0].Version == currentVersion {
		t.Fatalf("delete result = %+v", deleted.Results)
	}
	if err := env.db.Where("public_id = ?", entityID).Take(&store.Note{}).Error; err == nil {
		t.Fatal("pushed delete left a live note")
	}
	afterDelete := pullSync(t, router, deck.PublicID, key.Plaintext, store.SyncStreamContent, pulledAfterConflict.Cursor)
	if len(afterDelete.Changes) != 1 || afterDelete.Changes[0].Operation != store.SyncOpDelete ||
		afterDelete.Changes[0].EntityID != entityID || afterDelete.Changes[0].OperationID != deleteOp.OperationID {
		t.Fatalf("delete propagation = %+v", afterDelete.Changes)
	}
	if got := pushSync(t, router, deck.PublicID, key.Plaintext, []syncPushOperation{deleteOp}); got.Results[0].Status != "duplicate" {
		t.Fatalf("delete retry = %+v", got.Results)
	}

	// A cursor is bound to its deck and cannot be replayed against another one.
	status, raw = doJSON(t, router, http.MethodGet,
		fmt.Sprintf("/api/v1/sync/decks/%s/changes?stream=content&cursor=%s", otherDeck.PublicID, afterDelete.Cursor),
		key.Plaintext, "")
	if status != http.StatusConflict || !strings.Contains(string(raw), CodeSyncCursorInvalid) {
		t.Fatalf("cross-deck cursor status=%d body=%s", status, raw)
	}
	status, raw = doJSON(t, router, http.MethodGet,
		fmt.Sprintf("/api/v1/sync/decks/%s/changes?stream=content&cursor=not-a-cursor", deck.PublicID), key.Plaintext, "")
	if status != http.StatusConflict || !strings.Contains(string(raw), CodeSyncCursorInvalid) {
		t.Fatalf("invalid cursor status=%d body=%s", status, raw)
	}

	ackBody, _ := json.Marshal(map[string]any{"stream": store.SyncStreamContent, "cursor": afterDelete.Highwater})
	status, raw = doJSON(t, router, http.MethodPut, fmt.Sprintf("/api/v1/sync/decks/%s/ack", deck.PublicID), key.Plaintext, string(ackBody))
	if status != http.StatusOK {
		t.Fatalf("ack status = %d (body %s)", status, raw)
	}
	var state store.SyncState
	deviceID := store.SyncDeviceForKey(key.Key.PublicID)
	if err := env.db.Where("user_id = ? AND device_id = ? AND deck_id = ? AND stream = ?",
		user.ID, deviceID, deck.ID, store.SyncStreamContent).Take(&state).Error; err != nil {
		t.Fatalf("load sync state: %v", err)
	}
	if state.AckSeq != 3 {
		t.Fatalf("ack sequence = %d, want 3", state.AckSeq)
	}
}

func TestIncrementalSyncAutoMergesDisjointNoteFields(t *testing.T) {
	env := newTestEnv(t, 200, 200)
	user := seedUser(t, env.db, "sync_auto_merge", store.RoleUser)
	deck := seedDeck(t, env.db, user.ID)
	key := seedKey(t, env.keys, user.ID, []string{store.ScopeRead, store.ScopeWrite}, nil)
	nt := createStockNoteType(t, env.db, deck.ID, "basic")
	cfg, err := nt.Config()
	if err != nil {
		t.Fatalf("decode note type: %v", err)
	}
	entityID := uuid.NewString()
	fields := map[string]string{cfg.Fields[0].ID: "client front", cfg.Fields[1].ID: "client back"}
	createPayload, _ := json.Marshal(map[string]any{"note_type_id": nt.PublicID, "fields": fields, "tags": []string{"base"}})
	createOp := syncPushOperation{OperationID: uuid.NewString(), Entity: store.SyncEntityNote, EntityID: entityID, Operation: store.SyncOpUpsert, Payload: createPayload}
	created := pushSync(t, env.router(), deck.PublicID, key.Plaintext, []syncPushOperation{createOp})
	if created.Results[0].Status != "applied" {
		t.Fatalf("create result = %+v", created.Results)
	}
	patch := fmt.Sprintf(`{"note_type":%q,"fields":{"%s":"server front","%s":"client back"},"tags":["server"]}`, nt.PublicID, cfg.Fields[0].ID, cfg.Fields[1].ID)
	status, raw := doJSON(t, env.router(), http.MethodPatch, "/api/v1/notes/"+entityID, key.Plaintext, patch)
	if status != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", status, raw)
	}
	staleFields := map[string]string{cfg.Fields[0].ID: "client front", cfg.Fields[1].ID: "offline back"}
	stalePayload, _ := json.Marshal(map[string]any{"note_type_id": nt.PublicID, "fields": staleFields, "tags": []string{"offline"}})
	stale := syncPushOperation{OperationID: uuid.NewString(), Entity: store.SyncEntityNote, EntityID: entityID, Version: created.Results[0].Version, Operation: store.SyncOpUpsert, Payload: stalePayload}
	merged := pushSync(t, env.router(), deck.PublicID, key.Plaintext, []syncPushOperation{stale})
	if merged.Results[0].Status != "merged" || merged.Results[0].Version == "" {
		t.Fatalf("merge result = %+v", merged.Results)
	}
	var note store.Note
	if err := env.db.Where("public_id = ?", entityID).Take(&note).Error; err != nil {
		t.Fatalf("load merged note: %v", err)
	}
	values := store.NoteFieldValues(note.FieldsJSON)
	if values[cfg.Fields[0].ID] != "server front" || values[cfg.Fields[1].ID] != "offline back" {
		t.Fatalf("merged fields=%v", values)
	}
	if got := store.TagsOrEmpty(note.TagsJSON); len(got) != 3 || got[0] != "base" || got[1] != "offline" || got[2] != "server" {
		t.Fatalf("merged tags=%v", got)
	}
	var conflicts int64
	if err := env.db.Model(&store.SyncConflict{}).Where("entity_id = ?", entityID).Count(&conflicts).Error; err != nil {
		t.Fatalf("count conflicts: %v", err)
	}
	if conflicts != 0 {
		t.Fatalf("auto merge stored %d conflicts", conflicts)
	}
}

func TestIncrementalSyncBatchCommitsOperationsIndependently(t *testing.T) {
	env := newTestEnv(t, 200, 200)
	user := seedUser(t, env.db, "sync_batch", store.RoleUser)
	deck := seedDeck(t, env.db, user.ID)
	key := seedKey(t, env.keys, user.ID, []string{store.ScopeRead, store.ScopeWrite}, nil)
	nt := createStockNoteType(t, env.db, deck.ID, "basic")
	router := env.router()
	cfg, err := nt.Config()
	if err != nil {
		t.Fatalf("decode note type: %v", err)
	}
	fields := map[string]string{cfg.Fields[0].ID: "q", cfg.Fields[1].ID: "a"}
	payload, _ := json.Marshal(map[string]any{"note_type_id": nt.PublicID, "fields": fields, "tags": []string{}})
	validID := uuid.NewString()
	results := pushSync(t, router, deck.PublicID, key.Plaintext, []syncPushOperation{
		{OperationID: uuid.NewString(), Entity: store.SyncEntityNote, EntityID: validID, Operation: store.SyncOpUpsert, Payload: payload},
		{OperationID: uuid.NewString(), Entity: store.SyncEntityNote, EntityID: uuid.NewString(), Version: "stale", Operation: store.SyncOpUpsert, Payload: payload},
	})
	if len(results.Results) != 2 || results.Results[0].Status != "applied" || results.Results[1].Status != "rejected" {
		t.Fatalf("batch results = %+v", results.Results)
	}
	var rows int64
	env.db.Model(&store.Note{}).Where("public_id = ?", validID).Count(&rows)
	if rows != 1 {
		t.Fatalf("valid batch operation rows = %d", rows)
	}
}
