package web

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"git.nite07.com/nite/engram/internal/store"
)

func TestRoamTodayCountsOnlyVisibleCardsAndRequiresSession(t *testing.T) {
	srv, db, ownerID, cookies, _ := newNotesServer(t)
	owned := seedDeck(t, db, ownerID, "Owned")
	empty := seedDeck(t, db, ownerID, "Empty")
	other := newGrantee(t, srv, "reader", "reader@example.com")
	hidden := seedDeck(t, db, other.ID, "Private")
	seedBasic(t, db, hidden.ID, "Unrelated", "Answer")
	shared := seedDeck(t, db, other.ID, "Shared")
	seedBasic(t, db, shared.ID, "Shared card", "Answer")
	if err := store.NewGrantStore(db).Grant(context.Background(), shared.ID, ownerID, store.RoleReader, &other.ID); err != nil {
		t.Fatal(err)
	}
	seedBasic(t, db, owned.ID, "Visible", "Answer")
	deleted := seedBasic(t, db, owned.ID, "Deleted note", "Answer")
	if err := db.Delete(deleted).Error; err != nil {
		t.Fatal(err)
	}
	deletedCard := seedBasic(t, db, owned.ID, "Deleted card", "Answer")
	if err := db.Where("note_id = ?", deletedCard.ID).Delete(&store.Card{}).Error; err != nil {
		t.Fatal(err)
	}

	const path = "/api/v1/roam/decks"
	if got := getWithCookies(t, srv, path, nil).Code; got != http.StatusUnauthorized {
		t.Errorf("anonymous request returned %d, want 401", got)
	}
	res := getWithCookies(t, srv, path, cookies)
	if res.Code != http.StatusOK {
		t.Fatalf("session request returned %d, want 200", res.Code)
	}
	var data struct {
		Decks []struct {
			ID        string `json:"id"`
			CardCount int64  `json:"card_count"`
		} `json:"decks"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int64)
	for _, deck := range data.Decks {
		counts[deck.ID] = deck.CardCount
	}
	want := map[string]int64{owned.PublicID: 1, empty.PublicID: 0, shared.PublicID: 1}
	if !reflect.DeepEqual(counts, want) {
		t.Errorf("deck counts = %v, want %v", counts, want)
	}
}
