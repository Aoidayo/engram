package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"git.nite07.com/nite/engram/internal/store"
)

func TestDeckTagOrderSharedAndSynced(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()
	server := f.server.router()
	local := f.local.router()
	serverPath := "/api/v1/decks/" + f.deck.PublicID + "/tag-order"
	localPath := "/api/v1/decks/" + f.localDeck + "/tag-order"

	var localUser store.User
	if err := f.local.db.Take(&localUser).Error; err != nil {
		t.Fatal(err)
	}
	localKey := seedKey(t, f.local.keys, localUser.ID, []string{store.ScopeRead, store.ScopeWrite}, nil).Plaintext
	reader := seedUser(t, f.server.db, "tag_reader", store.RoleUser)
	if err := store.NewGrantStore(f.server.db).Grant(ctx, f.deck.ID, reader.ID, store.RoleReader, nil); err != nil {
		t.Fatal(err)
	}
	readerKey := seedKey(t, f.server.keys, reader.ID, []string{store.ScopeRead, store.ScopeWrite}, nil).Plaintext

	write := func(h http.Handler, path, key, body string, want int) {
		t.Helper()
		status, raw := doJSON(t, h, http.MethodPut, path, key, body)
		if status != want {
			t.Fatalf("PUT tag order = %d, want %d: %s", status, want, raw)
		}
	}
	read := func(h http.Handler, path, key string, tags ...string) deckTagOrderReply {
		t.Helper()
		status, raw := doJSON(t, h, http.MethodGet, path, key, "")
		var reply deckTagOrderReply
		if status != http.StatusOK || json.Unmarshal(raw, &reply) != nil || !slices.Equal(reply.Tags, tags) {
			t.Fatalf("GET tag order = %d %s, want tags %v", status, raw, tags)
		}
		return reply
	}
	write(server, serverPath, f.key, `{"tags":["B","A"],"expected_version":0}`, http.StatusOK)
	if read(server, serverPath, readerKey, "B", "A").CanEdit {
		t.Fatal("reader can edit shared order")
	}
	write(server, serverPath, readerKey, `{"tags":["A","B"],"expected_version":1}`, http.StatusForbidden)
	write(server, serverPath, f.key, `{"tags":["A","B"],"expected_version":0}`, http.StatusConflict)
	write(server, serverPath, f.key, `{"tags":["A","A"],"expected_version":1}`, http.StatusBadRequest)

	f.mustSync(t)
	localVersion := read(local, localPath, localKey, "B", "A").Version
	write(local, localPath, localKey, fmt.Sprintf(`{"tags":["A","B"],"expected_version":%d}`, localVersion), http.StatusOK)
	f.mustSync(t)
	serverVersion := read(server, serverPath, f.key, "A", "B").Version

	write(local, localPath, localKey, fmt.Sprintf(`{"tags":["Local","B"],"expected_version":%d}`, localVersion+1), http.StatusOK)
	write(server, serverPath, f.key, fmt.Sprintf(`{"tags":["Remote","A"],"expected_version":%d}`, serverVersion), http.StatusOK)
	if result := f.mustSync(t); result.Conflicts != 1 {
		t.Fatalf("expected one tag order conflict: %+v", result)
	}
	conflicted := read(local, localPath, localKey, "Local", "B")
	if conflicted.Conflict == nil || !slices.Equal(conflicted.Conflict.Tags, []string{"Remote", "A"}) {
		t.Fatalf("server version missing from conflict: %+v", conflicted.Conflict)
	}
	write(local, localPath, localKey, fmt.Sprintf(`{"expected_version":%d,"expected_remote_version":%d,"resolve":"local"}`,
		conflicted.Version, conflicted.Conflict.Version-1), http.StatusConflict)
	write(local, localPath, localKey, fmt.Sprintf(`{"expected_version":%d,"expected_remote_version":%d,"resolve":"local"}`,
		conflicted.Version, conflicted.Conflict.Version), http.StatusOK)
	f.mustSync(t)
	read(server, serverPath, readerKey, "Local", "B")

	localCurrent := read(local, localPath, localKey, "Local", "B")
	serverCurrent := read(server, serverPath, f.key, "Local", "B")
	write(local, localPath, localKey, fmt.Sprintf(`{"tags":["C"],"expected_version":%d}`, localCurrent.Version), http.StatusOK)
	write(server, serverPath, f.key, fmt.Sprintf(`{"tags":["D"],"expected_version":%d}`, serverCurrent.Version), http.StatusOK)
	if result := f.mustSync(t); result.Conflicts != 1 {
		t.Fatalf("expected another tag order conflict: %+v", result)
	}
	conflicted = read(local, localPath, localKey, "C")
	if conflicted.Conflict == nil {
		t.Fatal("missing remote order for resolution")
	}
	write(local, localPath, localKey, fmt.Sprintf(`{"expected_version":%d,"expected_remote_version":%d,"resolve":"remote"}`,
		conflicted.Version, conflicted.Conflict.Version), http.StatusOK)
	if result := f.mustSync(t); result.Pushed != 0 || result.Conflicts != 0 {
		t.Fatalf("using the server order should leave the replica clean: %+v", result)
	}
	read(local, localPath, localKey, "D")
}
