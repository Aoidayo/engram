package api

import (
	"fmt"
	"net/http"
	"testing"

	"git.nite07.com/nite/engram/internal/store"
)

func TestRESTWriteRecordsIncrementalChangesWithKeyAttribution(t *testing.T) {
	env := newTestEnv(t, 60, 60)
	user := seedUser(t, env.db, "sync_writer", store.RoleUser)
	deck := seedDeck(t, env.db, user.ID)
	key := seedKey(t, env.keys, user.ID, []string{store.ScopeRead, store.ScopeWrite, store.ScopeReview}, nil)
	router := env.router()
	nt := createStockNoteType(t, env.db, deck.ID, "basic")

	path := fmt.Sprintf("/api/v1/decks/%s/notes", deck.PublicID)
	body := fmt.Sprintf(`{"notes":[{"note_type":%q,"fields":{"front":"question","back":"answer"}}]}`, nt.PublicID)
	status, raw := doJSON(t, router, http.MethodPost, path, key.Plaintext, body)
	if status != http.StatusOK {
		t.Fatalf("import status = %d, want 200 (body %s)", status, raw)
	}
	var inserted store.Note
	if err := env.db.Where("deck_id = ?", deck.ID).Take(&inserted).Error; err != nil {
		t.Fatalf("load inserted note: %v", err)
	}

	status, raw = doJSON(t, router, http.MethodPatch, "/api/v1/notes/"+inserted.PublicID, key.Plaintext,
		fmt.Sprintf(`{"note_type":%q,"fields":{"front":"changed","back":"answer"}}`, nt.PublicID))
	if status != http.StatusOK {
		t.Fatalf("update status = %d, want 200 (body %s)", status, raw)
	}

	var changes []store.SyncChange
	if err := env.db.Where("deck_id = ? AND stream = ? AND user_id = 0", deck.ID, store.SyncStreamContent).
		Order("seq ASC").Find(&changes).Error; err != nil {
		t.Fatalf("load changes: %v", err)
	}
	if len(changes) != 2 || changes[0].Seq != 1 || changes[1].Seq != 2 {
		t.Fatalf("changes = %+v", changes)
	}
	wantDevice := store.SyncDeviceForKey(key.Key.PublicID)
	for _, change := range changes {
		if change.Entity != store.SyncEntityNote || change.EntityID != inserted.PublicID ||
			change.Op != store.SyncOpUpsert || change.DeviceID != wantDevice {
			t.Fatalf("change attribution = %+v, want device %s", change, wantDevice)
		}
	}
	if changes[0].OperationID == changes[1].OperationID {
		t.Fatal("two REST writes reused one operation id")
	}
}
