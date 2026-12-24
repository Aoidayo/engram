package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/pgtest"
	"git.nite07.com/nite/engram/internal/store"
	"gorm.io/gorm"
)

func editConflictServerNote(t *testing.T, f *incrementalFixture, id, front string) {
	t.Helper()
	code, raw := doJSON(t, f.server.router(), http.MethodPatch, "/api/v1/notes/"+id, f.key,
		fmt.Sprintf(`{"note_type":%q,"fields":{"front":%q,"back":"answer"}}`, f.noteType.PublicID, front))
	if code != http.StatusOK {
		t.Fatalf("edit server note: %d %s", code, raw)
	}
}

func fetchConflictViews(t *testing.T, f *incrementalFixture) []decksync.ConflictView {
	t.Helper()
	rows, err := f.client.ListConflicts(context.Background(), f.request)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestClientResolvesSyncConflicts(t *testing.T) {
	for _, tc := range []struct {
		name, action, want string
		deleteServer       bool
	}{
		{"keep local", decksync.KeepLocal, "mine again", false},
		{"keep server", decksync.KeepRemote, "theirs again", false},
		{"manual merge", decksync.MergeConflict, "combined", false},
		{"restore server deletion", decksync.KeepLocal, "mine again", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIncrementalFixture(t)
			var actor store.User
			if err := f.local.db.Take(&actor).Error; err != nil {
				t.Fatal(err)
			}
			f.request.LocalUser = actor.PublicID
			serverID := f.serverNoteByFront(t, "initial")
			localID := f.localNoteByFront(t, "initial")
			f.editLocalNote(t, localID, "mine")
			editConflictServerNote(t, f, serverID, "theirs")
			if sync := f.mustSync(t); sync.Conflicts != 1 {
				t.Fatalf("sync = %+v, want one conflict", sync)
			}
			rows := fetchConflictViews(t, f)
			if len(rows) != 1 || rows[0].EntityID != serverID {
				t.Fatalf("conflict list = %+v", rows)
			}
			seen := rows[0]
			var localNote store.Note
			if err := f.local.db.Take(&localNote, "public_id = ?", localID).Error; err != nil {
				t.Fatal(err)
			}
			var localType store.NoteType
			if err := f.local.db.Take(&localType, "id = ?", localNote.NoteTypeID).Error; err != nil {
				t.Fatal(err)
			}
			var localDeck store.Deck
			if err := f.local.db.Take(&localDeck, "id = ?", localNote.DeckID).Error; err != nil {
				t.Fatal(err)
			}
			preview := seen.PreviewTypes[f.noteType.PublicID]
			if seen.PreviewDeckID != localDeck.PublicID || preview.ID != localType.PublicID || preview.Fields["front"] == "" {
				t.Fatalf("replica preview target = %q %+v", seen.PreviewDeckID, preview)
			}
			resolve := func(view decksync.ConflictView, action string, payload json.RawMessage) error {
				return f.client.ResolveConflict(context.Background(), f.request, decksync.ConflictResolution{
					ID: view.ID, ExpectedLocalVersion: view.LocalVersion,
					ConflictChoice: decksync.ConflictChoice{Action: action, ExpectedVersion: view.RemoteVersion, Payload: payload},
				})
			}
			f.editLocalNote(t, localID, "mine again")
			if err := resolve(seen, decksync.KeepRemote, nil); !errors.Is(err, store.ErrVersionConflict) {
				t.Fatalf("obsolete local version error = %v", err)
			}
			if got := noteField(t, f.local.db, localID, "front"); got != "mine again" {
				t.Fatalf("obsolete local decision overwrote newer edit: %q", got)
			}
			seen = fetchConflictViews(t, f)[0]
			if tc.deleteServer {
				code, raw := doJSON(t, f.server.router(), http.MethodDelete, "/api/v1/notes/"+serverID, f.key, "")
				if code != http.StatusOK {
					t.Fatalf("delete server note: %d %s", code, raw)
				}
			} else {
				editConflictServerNote(t, f, serverID, "theirs again")
			}
			if err := resolve(seen, decksync.KeepLocal, nil); err == nil {
				t.Fatal("obsolete remote version was accepted")
			} else {
				var remote *decksync.RemoteError
				if !errors.As(err, &remote) || remote.Status != http.StatusConflict {
					t.Fatalf("obsolete remote version error = %v", err)
				}
			}
			if got := noteField(t, f.local.db, localID, "front"); got != "mine again" {
				t.Fatalf("obsolete remote decision changed local content: %q", got)
			}
			rows = fetchConflictViews(t, f)
			if len(rows) != 1 || rows[0].RemoteVersion == seen.RemoteVersion {
				t.Fatalf("refreshed conflict = %+v", rows)
			}
			var payload json.RawMessage
			if tc.action == decksync.MergeConflict {
				var note syncNotePayload
				if err := json.Unmarshal([]byte(rows[0].LocalPayload), &note); err != nil {
					t.Fatal(err)
				}
				cfg, err := f.noteType.Config()
				if err != nil {
					t.Fatal(err)
				}
				note.Fields[cfg.Fields[0].ID] = tc.want
				payload, err = json.Marshal(note)
				if err != nil {
					t.Fatal(err)
				}
				f.proxy.mu.Lock()
				f.proxy.dropResolution = true
				f.proxy.mu.Unlock()
				if err := resolve(rows[0], tc.action, payload); err == nil {
					t.Fatal("resolution response was not dropped")
				}
				if got := noteField(t, f.local.db, localID, "front"); got != "mine again" {
					t.Fatalf("local preview survived response loss: %q", got)
				}
				if got := noteField(t, f.server.db, serverID, "front"); got != tc.want {
					t.Fatalf("server did not commit before response loss: %q", got)
				}
			}
			if err := resolve(rows[0], tc.action, payload); err != nil {
				t.Fatal(err)
			}
			if got := fetchConflictViews(t, f); len(got) != 0 {
				t.Fatalf("resolved conflict remains: %+v", got)
			}
			if sync := f.mustSync(t); sync.Conflicts != 0 || sync.Pushed != 0 {
				t.Fatalf("sync after resolution = %+v", sync)
			}
			for _, db := range []struct {
				name string
				env  *testEnv
				id   string
			}{
				{"client", f.local, localID}, {"server", f.server, serverID},
			} {
				if got := noteField(t, db.env.db, db.id, "front"); got != tc.want {
					t.Fatalf("%s front = %q, want %q", db.name, got, tc.want)
				}
			}
		})
	}
}

func TestServerResolvesSyncConflicts(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			var env *testEnv
			if driver == "postgres" {
				db, ok := pgtest.Open(t)
				if !ok {
					t.Skip("TEST_PG_DSN not set")
				}
				env = newTestEnvWithDB(t, db, 5000, 5000)
			} else {
				env = newTestEnv(t, 5000, 5000)
			}
			exerciseServerConflictChoices(t, env)
		})
	}
}

func exerciseServerConflictChoices(t *testing.T, env *testEnv) {
	t.Helper()
	owner := seedUser(t, env.db, "conflict_owner", store.RoleUser)
	outsider := seedUser(t, env.db, "conflict_outsider", store.RoleUser)
	deck := seedDeck(t, env.db, owner.ID)
	nt := createStockNoteType(t, env.db, deck.ID, "basic")
	write := seedKey(t, env.keys, owner.ID, []string{store.ScopeRead, store.ScopeWrite}, nil).Plaintext
	read := seedKey(t, env.keys, owner.ID, []string{store.ScopeRead}, nil).Plaintext
	other := seedKey(t, env.keys, outsider.ID, []string{store.ScopeRead, store.ScopeWrite}, nil).Plaintext
	router := env.router()
	createNotesREST(t, router, deck.PublicID, nt.PublicID, write, []map[string]string{
		{"front": "remote one", "back": "back"}, {"front": "remote two", "back": "back"}, {"front": "remote three", "back": "back"},
	})
	var notes []store.Note
	if err := env.db.Where("deck_id = ?", deck.ID).Order("id").Find(&notes).Error; err != nil || len(notes) != 3 {
		t.Fatalf("load test notes: %v, %d rows", err, len(notes))
	}
	cfg, err := nt.Config()
	if err != nil {
		t.Fatal(err)
	}
	for i, action := range []string{decksync.KeepLocal, decksync.KeepRemote, decksync.MergeConflict} {
		note := notes[i]
		state, _, _, err := readConflictState(env.db, deck.ID, store.SyncEntityNote, note.PublicID, false)
		if err != nil {
			t.Fatal(err)
		}
		var p syncNotePayload
		if err := json.Unmarshal(state.Payload, &p); err != nil {
			t.Fatal(err)
		}
		p.Fields[cfg.Fields[0].ID] = "stored local value"
		raw, _ := json.Marshal(p)
		var row *store.SyncConflict
		err = env.db.Transaction(func(tx *gorm.DB) error {
			var err error
			row, err = env.api.syncStore.SaveConflict(context.Background(), tx, store.SyncConflictInput{
				UserID: owner.ID, DeckID: deck.ID, Stream: store.SyncStreamContent, Entity: store.SyncEntityNote,
				EntityID: note.PublicID, LocalVersion: "local", LocalPayload: string(raw),
				RemoteVersion: state.Version, RemotePayload: string(state.Payload), DeviceID: store.SyncServerDeviceID,
			})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		status, body := doJSON(t, router, http.MethodGet, "/api/v1/sync/conflicts", read, "")
		var listing struct{ Conflicts []syncConflictView }
		if status != http.StatusOK || json.Unmarshal(body, &listing) != nil || len(listing.Conflicts) != 1 ||
			listing.Conflicts[0].ID != row.ID || listing.Conflicts[0].RemoteVersion != state.Version ||
			listing.Conflicts[0].PreviewDeckID != deck.PublicID {
			t.Fatalf("server conflict list: %d %s", status, body)
		}
		path := fmt.Sprintf("/api/v1/sync/conflicts/%d/resolve", row.ID)
		want := "stored local value"
		choice := decksync.ConflictChoice{Action: action, ExpectedVersion: "stale"}
		switch action {
		case decksync.KeepRemote:
			want = pFieldFromSnapshot(t, state, cfg.Fields[0].ID)
		case decksync.MergeConflict:
			want = "combined"
			p.Fields[cfg.Fields[0].ID] = want
			choice.Payload, _ = json.Marshal(p)
		}
		send := func(key string, expected int) {
			t.Helper()
			data, _ := json.Marshal(choice)
			status, body := doJSON(t, router, http.MethodPost, path, key, string(data))
			if status != expected {
				t.Fatalf("%s: status %d, want %d: %s", action, status, expected, body)
			}
			if expected == http.StatusConflict && !json.Valid(body) {
				t.Fatalf("stale response is not JSON: %s", body)
			}
		}
		send(read, http.StatusForbidden)
		send(other, http.StatusNotFound)
		cursor := pullSync(t, router, deck.PublicID, write, store.SyncStreamContent, "")
		send(write, http.StatusConflict)
		after := pullSync(t, router, deck.PublicID, write, store.SyncStreamContent, cursor.Cursor)
		if len(after.Changes) != 0 {
			t.Fatalf("stale decision wrote changes: %+v", after.Changes)
		}
		choice.ExpectedVersion = state.Version
		send(write, http.StatusOK)
		after = pullSync(t, router, deck.PublicID, write, store.SyncStreamContent, cursor.Cursor)
		wantChanges := 2
		if action == decksync.KeepRemote {
			wantChanges = 1
		}
		if len(after.Changes) != wantChanges {
			t.Fatalf("%s wrote %d changes, want %d", action, len(after.Changes), wantChanges)
		}
		send(write, http.StatusOK)
		if replay := pullSync(t, router, deck.PublicID, write, store.SyncStreamContent, after.Cursor); len(replay.Changes) != 0 {
			t.Fatalf("repeated request wrote changes: %+v", replay.Changes)
		}
		if got := noteField(t, env.db, note.PublicID, "front"); got != want {
			t.Fatalf("%s: front = %q, want %q", action, got, want)
		}
	}
}

func pFieldFromSnapshot(t *testing.T, state decksync.ConflictState, id string) string {
	t.Helper()
	var note syncNotePayload
	if err := json.Unmarshal(state.Payload, &note); err != nil {
		t.Fatal(err)
	}
	return note.Fields[id]
}

func TestServerConflictDecisionReachesReplica(t *testing.T) {
	for _, editedAgain := range []bool{false, true} {
		t.Run(fmt.Sprintf("new_local_edit_%t", editedAgain), func(t *testing.T) {
			f := newIncrementalFixture(t)
			serverID := f.serverNoteByFront(t, "initial")
			localID := f.localNoteByFront(t, "initial")
			f.editLocalNote(t, localID, "mine")
			editConflictServerNote(t, f, serverID, "theirs")
			if result := f.mustSync(t); result.Conflicts != 1 {
				t.Fatalf("expected a pending conflict: %+v", result)
			}
			var row store.SyncConflict
			if err := f.server.db.Where("entity_id = ? AND resolved_at IS NULL", serverID).Take(&row).Error; err != nil {
				t.Fatal(err)
			}
			path := fmt.Sprintf("/api/v1/sync/conflicts/%d/resolve", row.ID)
			input := fmt.Sprintf("{\"action\":\"keep_remote\",\"expected_version\":%q}", row.RemoteVersion)
			if status, raw := doJSON(t, f.server.router(), http.MethodPost, path, f.key, input); status != http.StatusOK {
				t.Fatalf("server decision: %d %s", status, raw)
			}
			want, pending := "theirs", 0
			if editedAgain {
				f.editLocalNote(t, localID, "newer local edit")
				want, pending = "newer local edit", 1
			}
			if result := f.mustSync(t); result.Conflicts != pending {
				t.Fatalf("sync after server decision: %+v, want %d conflicts", result, pending)
			}
			if got := noteField(t, f.local.db, localID, "front"); got != want {
				t.Fatalf("replica front = %q, want %q", got, want)
			}
		})
	}
}

func TestClientMergesNoteTypeConflict(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()
	var account store.User
	if err := f.local.db.Take(&account).Error; err != nil {
		t.Fatal(err)
	}
	f.request.LocalUser = account.PublicID
	cfg, err := f.noteType.Config()
	if err != nil {
		t.Fatal(err)
	}
	alternate := cfg.Templates[0]
	alternate.ID, alternate.Name = uuid.NewString(), "Alternate"
	cfg.Templates = append(cfg.Templates, alternate)
	serverCtx := store.WithSyncChanges(ctx, store.SyncServerDeviceID)
	if _, err := store.NewNoteTypeStore(f.server.db).Update(serverCtx, f.noteType, cfg,
		store.NoteTypeUpdateOptions{ExpectedVersion: f.noteType.Version}); err != nil {
		t.Fatal(err)
	}
	if result := f.mustSync(t); result.Conflicts != 0 {
		t.Fatalf("replicate the second template: %+v", result)
	}
	var localType store.NoteType
	if err := f.local.db.Take(&localType).Error; err != nil {
		t.Fatal(err)
	}
	rename := func(ctx context.Context, db *gorm.DB, item *store.NoteType, name string) {
		t.Helper()
		cfg, err := item.Config()
		if err != nil {
			t.Fatal(err)
		}
		item.Name = name
		if _, err := store.NewNoteTypeStore(db).Update(ctx, item, cfg, store.NoteTypeUpdateOptions{ExpectedVersion: item.Version}); err != nil {
			t.Fatal(err)
		}
	}
	rename(ctx, f.local.db, &localType, "Local type")
	rename(serverCtx, f.server.db, f.noteType, "Server type")
	if sync := f.mustSync(t); sync.Conflicts != 1 {
		t.Fatalf("sync after type edits: %+v", sync)
	}
	rows := fetchConflictViews(t, f)
	if len(rows) != 1 || rows[0].Entity != store.SyncEntityNoteType {
		t.Fatalf("expected one note type conflict: %+v", rows)
	}
	var merged map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rows[0].RemotePayload), &merged); err != nil {
		t.Fatal(err)
	}
	merged["name"] = json.RawMessage(`"Merged type"`)
	cfg.Templates = cfg.Templates[:1]
	merged["config"], err = json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(merged)
	if err != nil {
		t.Fatal(err)
	}
	decision := decksync.ConflictResolution{
		ID: rows[0].ID, ExpectedLocalVersion: rows[0].LocalVersion,
		ConflictChoice: decksync.ConflictChoice{Action: decksync.MergeConflict, ExpectedVersion: rows[0].RemoteVersion, Payload: payload},
	}
	if err := f.client.ResolveConflict(ctx, f.request, decision); !errors.Is(err, store.ErrCardRemovalUnconfirmed) {
		t.Fatalf("removing a template without confirmation = %v", err)
	}
	decision.ConfirmCardRemoval = true
	if err := f.client.ResolveConflict(ctx, f.request, decision); err != nil {
		t.Fatal(err)
	}
	if result := f.mustSync(t); result.Conflicts != 0 || result.Pushed != 0 {
		t.Fatalf("sync after type resolution: %+v", result)
	}
	for _, side := range []struct {
		db *gorm.DB
		id uint64
	}{{f.local.db, localType.ID}, {f.server.db, f.noteType.ID}} {
		var actual store.NoteType
		if err := side.db.Take(&actual, side.id).Error; err != nil || actual.Name != "Merged type" {
			t.Fatalf("type name = %q, error = %v", actual.Name, err)
		}
		var live, all int64
		if err := side.db.Model(&store.Card{}).Count(&live).Error; err != nil {
			t.Fatal(err)
		}
		if err := side.db.Unscoped().Model(&store.Card{}).Count(&all).Error; err != nil || live != 1 || all != 2 {
			t.Fatalf("after template removal: live=%d total=%d err=%v", live, all, err)
		}
	}
}
