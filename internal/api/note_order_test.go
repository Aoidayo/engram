package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"git.nite07.com/nite/engram/internal/store"
)

func TestMoveNoteInDeckCustomOrder(t *testing.T) {
	env := newTestEnv(t, 60, 60)
	owner := seedUser(t, env.db, "order-owner", store.RoleUser)
	reader := seedUser(t, env.db, "order-reader", store.RoleUser)
	deck := seedDeck(t, env.db, owner.ID)
	other := seedDeck(t, env.db, owner.ID)
	if err := env.db.Create(&store.DeckGrant{DeckID: deck.ID, UserID: reader.ID, Role: store.RoleReader, CreatedAt: env.now}).Error; err != nil {
		t.Fatal(err)
	}
	first := seedNote(t, env, deck.ID, owner.ID, "First")
	middle := seedNote(t, env, deck.ID, owner.ID, "Middle")
	last := seedNote(t, env, deck.ID, owner.ID, "Last")
	foreign := seedNote(t, env, other.ID, owner.ID, "Elsewhere")
	ownerKey := seedKey(t, env.keys, owner.ID, []string{store.ScopeRead, store.ScopeWrite}, nil).Plaintext
	readOnlyKey := seedKey(t, env.keys, owner.ID, []string{store.ScopeRead}, nil).Plaintext
	readerKey := seedKey(t, env.keys, reader.ID, []string{store.ScopeRead, store.ScopeWrite}, nil).Plaintext
	router := env.router()
	path := fmt.Sprintf("/api/v1/decks/%s/notes", deck.PublicID)
	move := func(note, target, placement, key string, want int) {
		t.Helper()
		body := fmt.Sprintf(`{"note_id":%q,"target_id":%q,"placement":%q}`, note, target, placement)
		status, raw := doJSON(t, router, http.MethodPost, path+"/reorder", key, body)
		if status != want {
			t.Fatalf("move status = %d, want %d: %s", status, want, raw)
		}
	}
	check := func(query string, want ...string) {
		t.Helper()
		status, raw := doJSON(t, router, http.MethodGet, path+query, readerKey, "")
		var result struct {
			Notes []struct {
				ID string `json:"id"`
			} `json:"notes"`
		}
		if status != http.StatusOK || json.Unmarshal(raw, &result) != nil {
			t.Fatalf("list status = %d: %s", status, raw)
		}
		got := make([]string, 0, len(result.Notes))
		for _, note := range result.Notes {
			got = append(got, note.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("list %s = %v, want %v", query, got, want)
		}
	}

	check("?sort=custom", first.PublicID, middle.PublicID, last.PublicID)
	move(first.PublicID, last.PublicID, "after", ownerKey, http.StatusNoContent)
	check("?sort=custom", middle.PublicID, last.PublicID, first.PublicID)
	check("?sort=custom&page=2&per_page=1", last.PublicID)
	check("", last.PublicID, middle.PublicID, first.PublicID)
	for _, tc := range []struct {
		name, note, target, placement, key string
		want                               int
	}{
		{"read-only scope", first.PublicID, last.PublicID, "after", readOnlyKey, http.StatusForbidden},
		{"reader role", first.PublicID, last.PublicID, "after", readerKey, http.StatusForbidden},
		{"outside deck", first.PublicID, foreign.PublicID, "after", ownerKey, http.StatusNotFound},
		{"same note", first.PublicID, first.PublicID, "after", ownerKey, http.StatusBadRequest},
		{"bad placement", first.PublicID, last.PublicID, "somewhere", ownerKey, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) { move(tc.note, tc.target, tc.placement, tc.key, tc.want) })
	}
	move(middle.PublicID, first.PublicID, "after", ownerKey, http.StatusNoContent)
	check("?sort=custom", last.PublicID, first.PublicID, middle.PublicID)
	added := seedNote(t, env, deck.ID, owner.ID, "Added later")
	check("?sort=custom", last.PublicID, first.PublicID, middle.PublicID, added.PublicID)
	moveGroup := func(ids []string, target, placement, key string, want int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"note_ids": ids, "target_id": target, "placement": placement})
		if err != nil {
			t.Fatal(err)
		}
		status, raw := doJSON(t, router, http.MethodPost, path+"/reorder", key, string(body))
		if status != want {
			t.Fatalf("group move status = %d, want %d: %s", status, want, raw)
		}
	}
	moveGroup([]string{added.PublicID, last.PublicID}, middle.PublicID, "before", ownerKey, http.StatusNoContent)
	check("?sort=custom", first.PublicID, last.PublicID, added.PublicID, middle.PublicID)
	moveGroup([]string{last.PublicID, foreign.PublicID}, first.PublicID, "before", ownerKey, http.StatusNotFound)
	moveGroup([]string{last.PublicID, last.PublicID}, first.PublicID, "before", ownerKey, http.StatusBadRequest)
	moveGroup([]string{last.PublicID, first.PublicID}, first.PublicID, "before", ownerKey, http.StatusBadRequest)
	moveGroup([]string{last.PublicID, added.PublicID}, first.PublicID, "before", readerKey, http.StatusForbidden)
	check("?sort=custom", first.PublicID, last.PublicID, added.PublicID, middle.PublicID)

}
