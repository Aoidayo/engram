package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/store"
)

type legacySyncProxy struct {
	handler      http.Handler
	mu           sync.Mutex
	failChanges  bool
	hideProtocol bool
	hideAccount  bool
}

func (p *legacySyncProxy) setFailChanges(v bool) {
	p.mu.Lock()
	p.failChanges = v
	p.mu.Unlock()
}

func (p *legacySyncProxy) setHideProtocol(v bool) {
	p.mu.Lock()
	p.hideProtocol = v
	p.mu.Unlock()
}

func (p *legacySyncProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	fail := p.failChanges
	hideProtocol := p.hideProtocol
	hideAccount := p.hideAccount
	p.mu.Unlock()
	if fail && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/sync/decks/") && strings.HasSuffix(r.URL.Path, "/changes") {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if (hideProtocol || hideAccount) && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/decks") {
		rec := httptest.NewRecorder()
		p.handler.ServeHTTP(rec, r)
		if hideProtocol || hideAccount {
			rec.Header().Del("Engram-Sync-Protocol")
		}
		if hideAccount {
			rec.Header().Del("Engram-Sync-User")
		}
		for key, values := range rec.Header() {
			w.Header()[key] = values
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
		return
	}
	p.handler.ServeHTTP(w, r)
}

func noteByFront(t *testing.T, db *gorm.DB, front string) store.Note {
	t.Helper()
	var notes []store.Note
	if err := db.Find(&notes).Error; err != nil {
		t.Fatal(err)
	}
	for i := range notes {
		if noteField(t, db, notes[i].PublicID, "front") == front {
			return notes[i]
		}
	}
	t.Fatalf("note with front %q not found", front)
	return store.Note{}
}

func localNoteType(t *testing.T, local *testEnv, deckPublicID string) store.NoteType {
	t.Helper()
	var deck store.Deck
	if err := local.db.Where("public_id = ?", deckPublicID).Take(&deck).Error; err != nil {
		t.Fatal(err)
	}
	var nt store.NoteType
	if err := local.db.Where("deck_id = ?", deck.ID).Order("id ASC").Take(&nt).Error; err != nil {
		t.Fatal(err)
	}
	return nt
}

func createLocalNoteForUpgrade(t *testing.T, local *testEnv, deckPublicID, ntPublicID, front string) string {
	t.Helper()
	var deck store.Deck
	if err := local.db.Where("public_id = ?", deckPublicID).Take(&deck).Error; err != nil {
		t.Fatal(err)
	}
	nt := localNoteType(t, local, deckPublicID)
	id := uuid.NewString()
	note := store.Note{
		PublicID: id, DeckID: deck.ID, NoteTypeID: &nt.ID,
		TagsJSON: store.TagsJSON([]string{"local"}), Source: store.Ptr("sync"),
	}
	if _, err := store.NewNoteStore(local.db).Create(context.Background(), &note,
		map[string]any{"front": front, "back": "answer"}); err != nil {
		t.Fatalf("create local note: %v", err)
	}
	return id
}

func TestLegacyReplicaUpgradePreservesLocalChangesAndPushesThem(t *testing.T) {
	ctx := context.Background()
	server := newTestEnv(t, 5000, 5000)
	local := newTestEnv(t, 5000, 5000)
	user := seedUser(t, server.db, "upgrade_remote", store.RoleUser)
	seedUser(t, local.db, "upgrade_local", store.RoleUser)
	deck := seedDeck(t, server.db, user.ID)
	nt := createStockNoteType(t, server.db, deck.ID, "basic")
	key := seedKey(t, server.keys, user.ID, []string{store.ScopeRead, store.ScopeWrite, store.ScopeReview}, nil)
	server.api.mediaRoot = t.TempDir()
	createNotesREST(t, server.router(), deck.PublicID, nt.PublicID, key.Plaintext,
		[]map[string]string{{"front": "initial", "back": "answer"}, {"front": "second", "back": "answer"}})

	proxy := &legacySyncProxy{handler: server.router()}
	srv := httptest.NewServer(proxy)
	defer srv.Close()
	client := decksync.Client{DB: local.db, Media: t.TempDir()}
	request := decksync.Request{Address: srv.URL, AllowHTTP: true, Key: key.Plaintext, Deck: deck.PublicID}
	proxy.setHideProtocol(true)
	if v, err := client.Run(ctx, request); err != nil || v.Pulled != 2 || v.Legacy {
		t.Fatalf("legacy download: result=%+v err=%v", v, err)
	}
	proxy.setHideProtocol(false)
	var localDeck store.Deck
	if err := local.db.Take(&localDeck).Error; err != nil {
		t.Fatal(err)
	}
	// Simulate the older binding format: protocol 1 and a baseline without revisions.
	var binding struct {
		Key, Baseline string
		Protocol      int
	}
	if err := local.db.Table("client_deck_bindings").First(&binding).Error; err != nil {
		t.Fatal(err)
	}
	var baseline map[string]map[string]any
	if err := json.Unmarshal([]byte(binding.Baseline), &baseline); err != nil {
		t.Fatal(err)
	}
	for _, item := range baseline {
		delete(item, "Revision")
	}
	rawBaseline, _ := json.Marshal(baseline)
	if err := local.db.Table("client_deck_bindings").
		Where("key = ?", binding.Key).
		Updates(map[string]any{"protocol": 1, "baseline": string(rawBaseline)}).Error; err != nil {
		t.Fatal(err)
	}

	// Local edits made while the replica was legacy.
	firstLocal := noteByFront(t, local.db, "initial")
	fields := map[string]any{"front": "local edited", "back": "answer"}
	if _, err := store.NewNoteStore(local.db).Update(ctx, &firstLocal, fields); err != nil {
		t.Fatal(err)
	}
	secondLocal := noteByFront(t, local.db, "second")
	if err := store.NewNoteStore(local.db).Delete(ctx, secondLocal.ID); err != nil {
		t.Fatal(err)
	}
	createdLocal := createLocalNoteForUpgrade(t, local, localDeck.PublicID, nt.PublicID, "local add")

	// A note added on the server after the legacy download.
	createNotesREST(t, server.router(), deck.PublicID, nt.PublicID, key.Plaintext,
		[]map[string]string{{"front": "remote new", "back": "answer"}})

	// An interrupted upgrade must leave the legacy binding and local data intact.
	proxy.setFailChanges(true)
	if got, err := client.Run(ctx, request); err == nil {
		t.Fatalf("expected interrupted upgrade to fail: result=%+v", got)
	}
	proxy.setFailChanges(false)
	var protocol int
	if err := local.db.Table("client_deck_bindings").Select("protocol").Scan(&protocol).Error; err != nil || protocol != 1 {
		t.Fatalf("protocol after interrupted upgrade = %d err=%v", protocol, err)
	}
	var typeMaps, cursors int64
	local.db.Table("client_sync_type_maps").Count(&typeMaps)
	local.db.Table("client_sync_cursors").Count(&cursors)
	if typeMaps != 0 || cursors != 0 {
		t.Fatalf("partial upgrade wrote maps=%d cursors=%d", typeMaps, cursors)
	}

	// Retry completes the upgrade and replays the pending local operations once.
	v, err := client.Run(ctx, request)
	if err != nil {
		t.Fatalf("upgrade retry: %v", err)
	}
	if v.Conflicts != 0 {
		t.Fatalf("upgrade result = %+v", v)
	}
	if err := local.db.Table("client_deck_bindings").Select("protocol").Scan(&protocol).Error; err != nil || protocol != 2 {
		t.Fatalf("protocol after upgrade = %d err=%v", protocol, err)
	}
	local.db.Table("client_sync_type_maps").Count(&typeMaps)
	local.db.Table("client_sync_cursors").Count(&cursors)
	if typeMaps == 0 || cursors != 2 {
		t.Fatalf("upgrade did not create mapping/cursor: maps=%d cursors=%d", typeMaps, cursors)
	}
	if got := noteField(t, server.db, noteByFront(t, server.db, "local edited").PublicID, "front"); got != "local edited" {
		t.Fatalf("local edit was not pushed: %q", got)
	}
	if err := server.db.Where("public_id = ?", secondLocal.PublicID).Take(&store.Note{}).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("local delete was not propagated: %v", err)
	}
	if err := server.db.Where("public_id = ?", createdLocal).Take(&store.Note{}).Error; err != nil {
		t.Fatalf("local new note was not pushed: %v", err)
	}
	if got := noteField(t, local.db, noteByFront(t, local.db, "remote new").PublicID, "front"); got != "remote new" {
		t.Fatalf("remote new note was not imported: %q", got)
	}
	if v, err = client.Run(ctx, request); err != nil || v.Pushed != 0 || v.Pulled != 0 || v.Conflicts != 0 {
		t.Fatalf("sync after upgrade = %+v err=%v", v, err)
	}
	_ = fmt.Sprintf("%s", nt.PublicID)
}

func legacyUpgradeFixture(t *testing.T) (*testEnv, *testEnv, *store.Deck, *store.NoteType, *store.CreatedAPIKey, *legacySyncProxy,
	*httptest.Server, decksync.Client, decksync.Request, string) {
	t.Helper()
	server := newTestEnv(t, 5000, 5000)
	local := newTestEnv(t, 5000, 5000)
	user := seedUser(t, server.db, "upgrade_remote", store.RoleUser)
	seedUser(t, local.db, "upgrade_local", store.RoleUser)
	deck := seedDeck(t, server.db, user.ID)
	nt := createStockNoteType(t, server.db, deck.ID, "basic")
	key := seedKey(t, server.keys, user.ID, []string{store.ScopeRead, store.ScopeWrite, store.ScopeReview}, nil)
	server.api.mediaRoot = t.TempDir()
	createNotesREST(t, server.router(), deck.PublicID, nt.PublicID, key.Plaintext,
		[]map[string]string{{"front": "initial", "back": "answer"}})

	proxy := &legacySyncProxy{handler: server.router(), hideProtocol: true}
	srv := httptest.NewServer(proxy)
	t.Cleanup(srv.Close)
	client := decksync.Client{DB: local.db, Media: t.TempDir()}
	request := decksync.Request{Address: srv.URL, AllowHTTP: true, Key: key.Plaintext, Deck: deck.PublicID}
	if v, err := client.Run(context.Background(), request); err != nil || v.Pulled != 1 || v.Legacy {
		t.Fatalf("legacy download: result=%+v err=%v", v, err)
	}
	proxy.setHideProtocol(false)

	// Restore the protocol-1 binding format produced by older clients.
	var binding struct {
		Key, Baseline string
		Protocol      int
	}
	if err := local.db.Table("client_deck_bindings").First(&binding).Error; err != nil {
		t.Fatal(err)
	}
	var baseline map[string]map[string]any
	if err := json.Unmarshal([]byte(binding.Baseline), &baseline); err != nil {
		t.Fatal(err)
	}
	for _, item := range baseline {
		delete(item, "Revision")
	}
	rawBaseline, _ := json.Marshal(baseline)
	if err := local.db.Table("client_deck_bindings").
		Where("key = ?", binding.Key).
		Updates(map[string]any{"protocol": 1, "baseline": string(rawBaseline)}).Error; err != nil {
		t.Fatal(err)
	}
	var localDeck store.Deck
	if err := local.db.Take(&localDeck).Error; err != nil {
		t.Fatal(err)
	}
	return server, local, deck, nt, key, proxy, srv, client, request, localDeck.PublicID
}

func TestLegacyReplicaUpgradeAppliesRemoteOnlyEdit(t *testing.T) {
	server, local, _, nt, key, _, _, client, request, _ := legacyUpgradeFixture(t)
	remote := noteByFront(t, server.db, "initial")
	status, raw := doJSON(t, server.router(), http.MethodPatch, "/api/v1/notes/"+remote.PublicID, key.Plaintext,
		fmt.Sprintf(`{"note_type":%q,"fields":{"front":"remote edited","back":"answer"}}`, nt.PublicID))
	if status != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", status, raw)
	}

	v, err := client.Run(context.Background(), request)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if v.Conflicts != 0 || v.Pulled != 1 || v.Pushed != 0 {
		t.Fatalf("upgrade result=%+v", v)
	}
	if got := noteField(t, local.db, noteByFront(t, local.db, "remote edited").PublicID, "front"); got != "remote edited" {
		t.Fatalf("local front after remote-only edit = %q", got)
	}
	if got := noteField(t, server.db, remote.PublicID, "front"); got != "remote edited" {
		t.Fatalf("server front was changed during upgrade: %q", got)
	}
}

func TestLegacyReplicaUpgradePreservesConflictWhenBothSidesEdit(t *testing.T) {
	server, local, _, nt, key, _, _, client, request, _ := legacyUpgradeFixture(t)
	localNote := noteByFront(t, local.db, "initial")
	if _, err := store.NewNoteStore(local.db).Update(context.Background(), &localNote,
		map[string]any{"front": "local edit", "back": "answer"}); err != nil {
		t.Fatal(err)
	}
	remote := noteByFront(t, server.db, "initial")
	status, raw := doJSON(t, server.router(), http.MethodPatch, "/api/v1/notes/"+remote.PublicID, key.Plaintext,
		fmt.Sprintf(`{"note_type":%q,"fields":{"front":"remote edit","back":"answer"}}`, nt.PublicID))
	if status != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", status, raw)
	}

	v, err := client.Run(context.Background(), request)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if v.Conflicts != 1 || v.Pushed != 0 {
		t.Fatalf("upgrade result=%+v", v)
	}
	if got := noteField(t, local.db, localNote.PublicID, "front"); got != "local edit" {
		t.Fatalf("conflicting local edit was overwritten: %q", got)
	}
	if got := noteField(t, server.db, remote.PublicID, "front"); got != "remote edit" {
		t.Fatalf("conflicting remote edit was overwritten: %q", got)
	}
	var conflicts int64
	if err := local.db.Table("client_sync_conflicts").Count(&conflicts).Error; err != nil || conflicts != 1 {
		t.Fatalf("stored conflicts=%d err=%v", conflicts, err)
	}
	if v, err = client.Run(context.Background(), request); err != nil || v.Conflicts != 1 || v.Pushed != 0 {
		t.Fatalf("repeated upgrade sync=%+v err=%v", v, err)
	}
}

func TestAccountlessAPKGReplicaUpgrade(t *testing.T) {
	ctx := context.Background()
	server := newTestEnv(t, 5000, 5000)
	local := newTestEnv(t, 5000, 5000)
	user := seedUser(t, server.db, "old_remote", store.RoleUser)
	seedUser(t, local.db, "old_local", store.RoleUser)
	deck := seedDeck(t, server.db, user.ID)
	nt := createStockNoteType(t, server.db, deck.ID, "basic")
	key := seedKey(t, server.keys, user.ID, []string{store.ScopeRead, store.ScopeWrite, store.ScopeReview}, nil)
	otherUser := seedUser(t, server.db, "other_remote", store.RoleUser)
	if err := store.NewGrantStore(server.db).Grant(ctx, deck.ID, otherUser.ID, store.RoleEditor, &user.ID); err != nil {
		t.Fatal(err)
	}
	otherKey := seedKey(t, server.keys, otherUser.ID, []string{store.ScopeRead, store.ScopeWrite, store.ScopeReview}, nil)
	server.api.mediaRoot = t.TempDir()
	createNotesREST(t, server.router(), deck.PublicID, nt.PublicID, key.Plaintext, []map[string]string{{"front": "old", "back": "answer"}})
	var card store.Card
	if err := server.db.First(&card).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := server.api.SubmitReview(ctx, user, nil, SubmitReviewInput{CardID: card.PublicID, Rating: 3, ExpectedVersion: 0}); err != nil {
		t.Fatal(err)
	}
	proxy := &legacySyncProxy{handler: server.router(), hideAccount: true}
	srv := httptest.NewServer(proxy)
	defer srv.Close()
	client := decksync.Client{DB: local.db, Media: t.TempDir()}
	q := decksync.Request{Address: srv.URL, AllowHTTP: true, Key: key.Plaintext, Deck: deck.PublicID}
	if result, err := client.Run(ctx, q); err != nil || !result.Legacy || result.Pulled != 1 {
		t.Fatalf("old APKG download: %+v %v", result, err)
	}
	var before struct {
		Key, LocalID, Baseline string
		Protocol               int
	}
	if err := local.db.Table("client_deck_bindings").Take(&before).Error; err != nil {
		t.Fatal(err)
	}
	var localNote store.Note
	if err := local.db.First(&localNote).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.NewNoteStore(local.db).Update(ctx, &localNote, map[string]any{"front": "offline", "back": "answer"}); err != nil {
		t.Fatal(err)
	}
	proxy.mu.Lock()
	proxy.hideAccount = false
	proxy.mu.Unlock()
	q.BoundOnly = true
	wrong := q
	wrong.Key = otherKey.Plaintext
	if _, err := client.Run(ctx, wrong); !errors.Is(err, decksync.ErrReplicaUnavailable) {
		t.Fatalf("unverified key reused old replica: %v", err)
	}
	proxy.setFailChanges(true)
	if _, err := client.Run(ctx, q); err == nil {
		t.Fatal("interrupted upgrade succeeded")
	}
	var unchanged struct {
		Key, LocalID, Baseline string
		Protocol               int
	}
	if err := local.db.Table("client_deck_bindings").Take(&unchanged).Error; err != nil || unchanged.Key != before.Key || unchanged.Baseline != before.Baseline || unchanged.Protocol != before.Protocol {
		t.Fatalf("partial binding changed: %+v %v", unchanged, err)
	}
	proxy.setFailChanges(false)
	result, err := client.Run(ctx, q)
	if err != nil || result.Pushed != 1 {
		t.Fatalf("upgrade: %+v %v", result, err)
	}
	var after struct {
		Key, LocalID string
		Protocol     int
	}
	if err := local.db.Table("client_deck_bindings").Take(&after).Error; err != nil || after.Key == before.Key || after.LocalID != before.LocalID || after.Protocol != 2 {
		t.Fatalf("upgrade binding: %+v %v", after, err)
	}
	var remoteReviewCount, localReviewCount int64
	server.db.Model(&store.Review{}).Count(&remoteReviewCount)
	local.db.Model(&store.Review{}).Count(&localReviewCount)
	if remoteReviewCount != 1 || localReviewCount != 1 {
		t.Fatalf("history changed: %d %d", remoteReviewCount, localReviewCount)
	}
	var remoteHistory, localHistory store.Review
	if err := server.db.First(&remoteHistory).Error; err != nil {
		t.Fatal(err)
	}
	if err := local.db.First(&localHistory).Error; err != nil {
		t.Fatal(err)
	}
	if remoteHistory.PublicID != localHistory.PublicID && result.Conflicts == 0 {
		t.Fatal("unverifiable review history was not reported")
	}

	if result, err := client.Run(ctx, q); err != nil || result.Pushed != 0 {
		t.Fatalf("retry duplicated a write: %+v %v", result, err)
	}
}

func TestIncrementalReplicaRefusesProtocolDowngrade(t *testing.T) {
	server, local, deck, _, _, proxy, _, client, request, _ := legacyUpgradeFixture(t)
	ctx := context.Background()
	proxy.setHideProtocol(false)
	if _, err := client.Run(ctx, request); err != nil {
		t.Fatal(err)
	}
	var note store.Note
	if err := local.db.First(&note).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.NewNoteStore(local.db).Update(ctx, &note, map[string]any{"front": "offline during downgrade", "back": "answer"}); err != nil {
		t.Fatal(err)
	}
	proxy.setHideProtocol(true)
	if _, err := client.Run(ctx, request); err == nil {
		t.Fatal("unsafe legacy fallback accepted")
	}
	var remoteNote store.Note
	if err := server.db.Where("deck_id = ?", deck.ID).Take(&remoteNote).Error; err != nil || strings.Contains(remoteNote.FieldsJSON, "offline during downgrade") {
		t.Fatalf("downgrade wrote remote content: %v", err)
	}
	proxy.setHideProtocol(false)
	if result, err := client.Run(ctx, request); err != nil || result.Pushed != 1 {
		t.Fatalf("retry after restoring protocol: %+v %v", result, err)
	}
}
