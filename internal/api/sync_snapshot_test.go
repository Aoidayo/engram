package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/store"
)

func TestSyncSnapshotAuthorizationAndCursor(t *testing.T) {
	env := newTestEnv(t, 100, 100)
	owner := seedUser(t, env.db, "snapshot_owner", store.RoleUser)
	other := seedUser(t, env.db, "snapshot_other", store.RoleUser)
	deck := seedDeck(t, env.db, owner.ID)
	nt := createStockNoteType(t, env.db, deck.ID, "basic")
	key := seedKey(t, env.keys, owner.ID, []string{store.ScopeRead, store.ScopeWrite}, nil).Plaintext
	otherKey := seedKey(t, env.keys, other.ID, []string{store.ScopeRead}, nil).Plaintext
	writeKey := seedKey(t, env.keys, owner.ID, []string{store.ScopeWrite}, nil).Plaintext
	router := env.router()
	createNotesREST(t, router, deck.PublicID, nt.PublicID, key, []map[string]string{{"front": "a", "back": "answer"}, {"front": "b", "back": "answer"}})
	path := "/api/v1/sync/decks/" + deck.PublicID + "/snapshot"
	status, raw := doJSON(t, router, http.MethodGet, path, key, "")
	var page struct {
		Notes []struct{ ID, Revision string }
		Next  string
	}
	if err := json.Unmarshal(raw, &page); err != nil || status != http.StatusOK || len(page.Notes) != 2 || page.Next != "" || page.Notes[0].ID >= page.Notes[1].ID || len(page.Notes[0].Revision) != 64 {
		t.Fatalf("snapshot HTTP %d: %s %v", status, raw, err)
	}
	status, raw = doJSON(t, router, http.MethodGet, path+"?after="+page.Notes[0].ID, key, "")
	if err := json.Unmarshal(raw, &page); err != nil || status != http.StatusOK || len(page.Notes) != 1 || page.Next != "" {
		t.Fatalf("continued snapshot HTTP %d: %s %v", status, raw, err)
	}
	for _, tc := range []struct {
		name, key, suffix string
		status            int
	}{
		{"invalid cursor", key, "?after=invalid", http.StatusBadRequest},
		{"other account", otherKey, "", http.StatusForbidden},
		{"missing read scope", writeKey, "", http.StatusForbidden},
		{"unauthenticated", "", "", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := doJSON(t, router, http.MethodGet, path+tc.suffix, tc.key, "")
			if status != tc.status {
				t.Fatalf("status=%d want=%d body=%s", status, tc.status, raw)
			}
		})
	}
}

func TestSnapshotCapabilityFallback(t *testing.T) {
	server := newTestEnv(t, 100, 100)
	local := newTestEnv(t, 100, 100)
	owner := seedUser(t, server.db, "snapshot_remote", store.RoleUser)
	seedUser(t, local.db, "snapshot_local", store.RoleUser)
	deck := seedDeck(t, server.db, owner.ID)
	nt := createStockNoteType(t, server.db, deck.ID, "basic")
	key := seedKey(t, server.keys, owner.ID, []string{store.ScopeRead, store.ScopeWrite}, nil).Plaintext
	server.api.mediaRoot = t.TempDir()
	router := server.router()
	createNotesREST(t, router, deck.PublicID, nt.PublicID, key, []map[string]string{{"front": "a", "back": "answer"}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/snapshot") {
			t.Error("unsupported snapshot endpoint called")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/decks") {
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, r)
			rec.Header().Del("Engram-Sync-Snapshot")
			for name, values := range rec.Header() {
				w.Header()[name] = values
			}
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
			return
		}
		router.ServeHTTP(w, r)
	}))
	defer srv.Close()
	client := decksync.Client{DB: local.db, Media: t.TempDir()}
	request := decksync.Request{Address: srv.URL, Key: key, Deck: deck.PublicID, AllowHTTP: true}
	result, err := client.Run(context.Background(), request)
	if err != nil || result.Pulled != 1 || result.Legacy {
		t.Fatalf("fallback download: %+v %v", result, err)
	}
	result, err = client.Run(context.Background(), request)
	if err != nil || result.Pulled != 0 || result.Pushed != 0 || result.Conflicts != 0 {
		t.Fatalf("fallback sync: %+v %v", result, err)
	}
}
