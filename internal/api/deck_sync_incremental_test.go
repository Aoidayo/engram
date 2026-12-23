package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/media"
	"git.nite07.com/nite/engram/internal/store"
)

type syncProxy struct {
	mu             sync.Mutex
	handler        http.Handler
	dropPush       bool
	dropResolution bool
	corruptMedia   bool
	fullProgress   int
	subsetProgress int
	failPullAt     int
	pullCounter    int
}

func newSyncProxy(handler http.Handler) *syncProxy {
	return &syncProxy{handler: handler}
}

func (p *syncProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	corrupt := p.corruptMedia
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/progress") {
		if r.URL.RawQuery == "" {
			p.fullProgress++
		} else {
			p.subsetProgress++
		}
	}
	p.mu.Unlock()
	if corrupt && r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/media/") {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("corrupt"))
		return
	}
	if r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/sync/decks/") && strings.HasSuffix(r.URL.Path, "/changes") {
		p.mu.Lock()
		drop := p.dropPush
		p.dropPush = false
		p.mu.Unlock()
		if drop {
			// Apply the operation on the server, then lose the response.
			p.handler.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
	}
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/conflicts/resolve") {
		p.mu.Lock()
		drop := p.dropResolution
		p.dropResolution = false
		p.mu.Unlock()
		if drop {
			p.handler.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
	}
	if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/sync/decks/") && strings.HasSuffix(r.URL.Path, "/changes") {
		p.mu.Lock()
		if p.failPullAt > 0 {
			p.pullCounter++
			if p.pullCounter >= p.failPullAt {
				p.failPullAt = 0
				p.mu.Unlock()
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		p.mu.Unlock()
	}
	p.handler.ServeHTTP(w, r)
}

type incrementalFixture struct {
	server    *testEnv
	local     *testEnv
	user      *store.User
	deck      *store.Deck
	noteType  *store.NoteType
	key       string
	proxy     *syncProxy
	srv       *httptest.Server
	client    decksync.Client
	request   decksync.Request
	localDeck string
}

func newIncrementalFixture(t *testing.T) *incrementalFixture {
	t.Helper()
	server := newTestEnv(t, 5000, 5000)
	local := newTestEnv(t, 5000, 5000)
	user := seedUser(t, server.db, "remote_inc", store.RoleUser)
	seedUser(t, local.db, "local_inc", store.RoleUser)
	deck := seedDeck(t, server.db, user.ID)
	nt := createStockNoteType(t, server.db, deck.ID, "basic")
	key := seedKey(t, server.keys, user.ID, []string{store.ScopeRead, store.ScopeWrite, store.ScopeReview}, nil)
	server.api.mediaRoot = t.TempDir()
	createNotesREST(t, server.router(), deck.PublicID, nt.PublicID, key.Plaintext, []map[string]string{{"front": "initial", "back": "answer"}})
	proxy := newSyncProxy(server.router())
	srv := httptest.NewServer(proxy)
	t.Cleanup(srv.Close)
	client := decksync.Client{DB: local.db, Media: t.TempDir()}
	request := decksync.Request{Address: srv.URL, AllowHTTP: true, Key: key.Plaintext, Deck: deck.PublicID}
	f := &incrementalFixture{server: server, local: local, user: user, deck: deck, noteType: nt,
		key: key.Plaintext, proxy: proxy, srv: srv, client: client, request: request}
	v, err := client.Run(context.Background(), request)
	if err != nil || v.Pulled != 1 {
		t.Fatalf("initial download: result=%+v err=%v", v, err)
	}
	var localDeck store.Deck
	if err := local.db.Take(&localDeck).Error; err != nil {
		t.Fatal(err)
	}
	f.localDeck = localDeck.PublicID
	return f
}

func (f *incrementalFixture) sync(t *testing.T) (decksync.Result, error) {
	t.Helper()
	return f.client.Run(context.Background(), f.request)
}

func (f *incrementalFixture) mustSync(t *testing.T) decksync.Result {
	t.Helper()
	v, err := f.sync(t)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	return v
}

func (f *incrementalFixture) createLocalNote(t *testing.T, front, back string) string {
	t.Helper()
	ctx := context.Background()
	var deck store.Deck
	if err := f.local.db.Where("public_id = ?", f.localDeck).Take(&deck).Error; err != nil {
		t.Fatal(err)
	}
	var types []store.NoteType
	if err := f.local.db.Where("deck_id = ?", deck.ID).Order("id ASC").Find(&types).Error; err != nil || len(types) == 0 {
		t.Fatalf("local note types: %v %v", types, err)
	}
	id := uuid.NewString()
	note := store.Note{
		PublicID: id, DeckID: deck.ID, NoteTypeID: &types[0].ID,
		TagsJSON: store.TagsJSON([]string{"local"}), Source: store.Ptr("sync"),
	}
	if _, err := store.NewNoteStore(f.local.db).Create(ctx, &note, map[string]any{"front": front, "back": back}); err != nil {
		t.Fatalf("create local note: %v", err)
	}
	return id
}

func (f *incrementalFixture) serverNoteIDs(t *testing.T) map[string]bool {
	t.Helper()
	var ids []string
	if err := f.server.db.Model(&store.Note{}).Where("deck_id = ?", f.deck.ID).Pluck("public_id", &ids).Error; err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

func noteField(t *testing.T, db *gorm.DB, publicID, fieldName string) string {
	t.Helper()
	var note store.Note
	if err := db.Where("public_id = ?", publicID).Take(&note).Error; err != nil {
		t.Fatalf("load note %s: %v", publicID, err)
	}
	var nt store.NoteType
	if err := db.Where("id = ?", *note.NoteTypeID).Take(&nt).Error; err != nil {
		t.Fatalf("load note type: %v", err)
	}
	cfg, err := nt.Config()
	if err != nil {
		t.Fatalf("decode note type: %v", err)
	}
	values := store.NoteFieldValues(note.FieldsJSON)
	for _, field := range cfg.Fields {
		if field.Name == fieldName {
			return values[field.ID]
		}
	}
	t.Fatalf("field %q not found", fieldName)
	return ""
}

func TestLocalReplicaDeletionClearsReviews(t *testing.T) {
	for _, tc := range []struct {
		name              string
		localClient, bulk bool
	}{
		{name: "single", localClient: true},
		{name: "bulk", localClient: true, bulk: true},
		{name: "central store preserves reviews"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f := newIncrementalFixture(t)
			var remoteCard store.Card
			if err := f.server.db.Take(&remoteCard).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := f.server.api.SubmitReview(store.WithSyncChanges(ctx, store.SyncServerDeviceID), f.user, nil, SubmitReviewInput{CardID: remoteCard.PublicID, Rating: 3}); err != nil {
				t.Fatal(err)
			}
			f.mustSync(t)
			var review store.Review
			if err := f.local.db.Take(&review).Error; err != nil {
				t.Fatal(err)
			}
			if err := f.local.db.Create(&decksync.Answer{Event: review.PublicID, Payload: "null", Rating: 3}).Error; err != nil {
				t.Fatal(err)
			}
			if tc.localClient {
				f.local.api.decks = store.NewLocalClientDeckStore(f.local.db)
			}
			ordinary := seedDeck(t, f.local.db, review.UserID)
			note := seedBasicNote(t, f.local, ordinary.ID, "ordinary", "answer", nil)
			var ordinaryCard store.Card
			if err := f.local.db.Take(&ordinaryCard, "note_id = ?", note.ID).Error; err != nil {
				t.Fatal(err)
			}
			ordinaryReview := review
			ordinaryReview.ID, ordinaryReview.PublicID, ordinaryReview.CardID = 0, "", ordinaryCard.ID
			if err := f.local.db.Create(&ordinaryReview).Error; err != nil {
				t.Fatal(err)
			}
			key := seedKey(t, f.local.keys, review.UserID, []string{store.ScopeWrite}, nil)
			assertProgress := func(want int64) {
				t.Helper()
				if n := countRows(t, f.local, &store.Review{}, "public_id = ?", review.PublicID); n != want {
					t.Fatalf("replica reviews = %d, want %d", n, want)
				}
				if n := countRows(t, f.local, &decksync.Answer{}, "event = ?", review.PublicID); n != want {
					t.Fatalf("replica saved answers = %d, want %d", n, want)
				}
			}
			if tc.bulk {
				body := fmt.Sprintf(`{"action":"delete","deck_ids":[%q,%q]`, f.localDeck, ordinary.PublicID)
				if status, raw := postBulkDecks(t, f.local, key.Plaintext, body+`,"dry_run":true}`); status != http.StatusOK {
					t.Fatalf("dry run: %d %s", status, raw)
				}
				assertProgress(1)
				if status, raw := postBulkDecks(t, f.local, key.Plaintext, body+"}"); status != http.StatusOK {
					t.Fatalf("bulk delete: %d %s", status, raw)
				}
			} else {
				for _, id := range []string{f.localDeck, ordinary.PublicID} {
					if status, raw := doJSON(t, f.local.router(), http.MethodDelete, "/api/v1/decks/"+id, key.Plaintext, ""); status != http.StatusOK {
						t.Fatalf("delete: %d %s", status, raw)
					}
				}
			}
			want := int64(1)
			if tc.localClient {
				want = 0
			}
			assertProgress(want)
			if n := countRows(t, f.local, &store.Review{}, "public_id = ?", ordinaryReview.PublicID); n != 1 {
				t.Fatalf("ordinary deck reviews = %d, want 1", n)
			}
			if n := countRows(t, f.server, &store.Review{}, "public_id = ?", review.PublicID); n != 1 {
				t.Fatalf("server reviews = %d, want 1", n)
			}
			if tc.localClient {
				f.mustSync(t)
				if n := countRows(t, f.local, &store.Review{}, "public_id = ?", review.PublicID); n != 1 {
					t.Fatalf("restored reviews = %d, want 1", n)
				}
			}
		})
	}
}

func TestIncrementalClientRedownloadRestoresReviews(t *testing.T) {
	for _, live := range []bool{false, true} {
		name := "deleted replica"
		if live {
			name = "review still belongs to a live card"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newIncrementalFixture(t)
			var remoteCard, oldCard store.Card
			if err := f.server.db.Take(&remoteCard).Error; err != nil {
				t.Fatal(err)
			}
			if err := f.local.db.Take(&oldCard).Error; err != nil {
				t.Fatal(err)
			}
			grade := func(version int) {
				t.Helper()
				if _, err := f.server.api.SubmitReview(store.WithSyncChanges(ctx, store.SyncServerDeviceID), f.user, nil, SubmitReviewInput{CardID: remoteCard.PublicID, Rating: 3, ExpectedVersion: version}); err != nil {
					t.Fatal(err)
				}
			}
			grade(0)
			f.mustSync(t)
			var first store.Review
			if err := f.local.db.Take(&first).Error; err != nil {
				t.Fatal(err)
			}
			var replica store.Deck
			if err := f.local.db.Take(&replica, "public_id = ?", f.localDeck).Error; err != nil {
				t.Fatal(err)
			}
			if live {
				// A second address makes a separate binding to the same server.
				alias := httptest.NewServer(f.proxy)
				t.Cleanup(alias.Close)
				f.request.Address = alias.URL
			} else if err := store.NewDeckStore(f.local.db).Delete(ctx, replica.OwnerUserID, replica.ID); err != nil {
				t.Fatal(err)
			}
			grade(1)
			result, err := f.sync(t)
			if live {
				if !errors.Is(err, store.ErrVersionConflict) {
					t.Fatalf("redownload with live card: %+v, %v", result, err)
				}
			} else if err != nil || result.Status != "downloaded" || result.Conflicts != 0 {
				t.Fatalf("redownload: %+v, %v", result, err)
			}
			var decks, cards int64
			if err := f.local.db.Model(&store.Deck{}).Count(&decks).Error; err != nil || decks != 1 {
				t.Fatalf("local decks = %d, %v", decks, err)
			}
			if err := f.local.db.Model(&store.Card{}).Count(&cards).Error; err != nil || cards != 1 {
				t.Fatalf("local cards = %d, %v", cards, err)
			}
			var history []store.Review
			want := 2
			if live {
				want = 1
			}
			if err := f.local.db.Order("id").Find(&history).Error; err != nil || len(history) != want {
				t.Fatalf("local reviews = %d, want %d (%v)", len(history), want, err)
			}
			if !reflect.DeepEqual(history[0], first) || history[want-1].CardID != oldCard.ID {
				t.Fatal("download changed an existing review or lost its card association")
			}
			if !live {
				var restored store.Card
				if err := f.local.db.Take(&restored, oldCard.ID).Error; err != nil {
					t.Fatalf("restored card missing: %v", err)
				}
				var state store.CardState
				if err := f.local.db.Take(&state, "card_id = ? AND user_id = ?", oldCard.ID, replica.OwnerUserID).Error; err != nil || state.Version != 2 {
					t.Fatalf("restored state = %+v, %v", state, err)
				}
				if again := f.mustSync(t); again.Conflicts+again.Pulled+again.Pushed != 0 {
					t.Fatalf("sync after redownload: %+v", again)
				}
			}
		})
	}
}

func TestIncrementalClientPushRetryAndRemotePropagation(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()

	// Local add is pushed once with the local public id.
	localID := f.createLocalNote(t, "local add", "answer")
	v := f.mustSync(t)
	if v.Pushed != 1 || v.Conflicts != 0 {
		t.Fatalf("push local add = %+v", v)
	}
	var serverNote store.Note
	if err := f.server.db.Where("public_id = ?", localID).Take(&serverNote).Error; err != nil {
		t.Fatalf("pushed note missing on server: %v", err)
	}
	if !strings.Contains(serverNote.FieldsJSON, "local add") {
		t.Fatalf("server fields = %s", serverNote.FieldsJSON)
	}
	if v = f.mustSync(t); v.Pushed != 0 || v.Pulled != 0 || v.Conflicts != 0 {
		t.Fatalf("second sync after push = %+v", v)
	}

	// Response loss after the server applied a push: the retry must reuse the
	// operation id and must not create a second note.
	retryID := f.createLocalNote(t, "retry add", "answer")
	f.proxy.mu.Lock()
	f.proxy.dropPush = true
	f.proxy.mu.Unlock()
	if _, err := f.sync(t); err == nil {
		t.Fatal("expected lost response to fail")
	}
	if err := f.server.db.Where("public_id = ?", retryID).Take(&store.Note{}).Error; err != nil {
		t.Fatalf("server did not receive lost-response push: %v", err)
	}
	v = f.mustSync(t)
	if v.Conflicts != 0 || v.Pushed != 1 {
		t.Fatalf("retry after lost response = %+v", v)
	}
	var count int64
	f.server.db.Model(&store.Note{}).Where("public_id = ?", retryID).Count(&count)
	if count != 1 {
		t.Fatalf("retry created %d notes", count)
	}

	// Server add, update and delete are pulled incrementally.
	before := f.serverNoteIDs(t)
	createNotesREST(t, f.server.router(), f.deck.PublicID, f.noteType.PublicID, f.key, []map[string]string{{"front": "remote add", "back": "answer"}})
	after := f.serverNoteIDs(t)
	var remoteID string
	for id := range after {
		if !before[id] {
			remoteID = id
		}
	}
	if remoteID == "" {
		t.Fatal("no new server note")
	}
	v = f.mustSync(t)
	if v.Pulled != 1 || v.Pushed != 0 || v.Conflicts != 0 {
		t.Fatalf("pull remote add = %+v", v)
	}
	if front := noteField(t, f.local.db, remoteID, "front"); front != "remote add" {
		t.Fatalf("local remote-added front = %q", front)
	}
	status, raw := doJSON(t, f.server.router(), http.MethodPatch, "/api/v1/notes/"+remoteID, f.key,
		fmt.Sprintf(`{"note_type":%q,"fields":{"front":"remote edited","back":"answer"}}`, f.noteType.PublicID))
	if status != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", status, raw)
	}
	v = f.mustSync(t)
	if v.Pulled != 1 || v.Conflicts != 0 {
		t.Fatalf("pull remote update = %+v", v)
	}
	if front := noteField(t, f.local.db, remoteID, "front"); front != "remote edited" {
		t.Fatalf("local remote-edited front = %q", front)
	}
	status, raw = doJSON(t, f.server.router(), http.MethodDelete, "/api/v1/notes/"+remoteID, f.key, "")
	if status != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", status, raw)
	}
	v = f.mustSync(t)
	if v.Pulled != 1 || v.Conflicts != 0 {
		t.Fatalf("pull remote delete = %+v", v)
	}
	if err := f.local.db.Where("public_id = ?", remoteID).Take(&store.Note{}).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("deleted remote note still live locally: %v", err)
	}
	if v = f.mustSync(t); v.Pushed != 0 || v.Pulled != 0 || v.Conflicts != 0 {
		t.Fatalf("delete resurrected = %+v", v)
	}
	var deleted store.Note
	if err := f.server.db.Unscoped().Where("public_id = ?", remoteID).Take(&deleted).Error; err != nil || !deleted.DeletedAt.Valid {
		t.Fatalf("server note was resurrected: %+v %v", deleted, err)
	}
	_ = ctx
}

func (f *incrementalFixture) editLocalNote(t *testing.T, publicID, front string) {
	t.Helper()
	var note store.Note
	if err := f.local.db.Where("public_id = ?", publicID).Take(&note).Error; err != nil {
		t.Fatalf("load local note %s: %v", publicID, err)
	}
	fields := map[string]any{}
	for _, name := range []string{"front", "back"} {
		fields[name] = "answer"
	}
	fields["front"] = front
	if _, err := store.NewNoteStore(f.local.db).Update(context.Background(), &note, fields); err != nil {
		t.Fatalf("edit local note %s: %v", publicID, err)
	}
}

func (f *incrementalFixture) serverNoteByFront(t *testing.T, front string) string {
	t.Helper()
	for id := range f.serverNoteIDs(t) {
		if noteField(t, f.server.db, id, "front") == front {
			return id
		}
	}
	t.Fatalf("server note with front %q not found", front)
	return ""
}

func (f *incrementalFixture) localNoteByFront(t *testing.T, front string) string {
	t.Helper()
	var notes []store.Note
	if err := f.local.db.Find(&notes).Error; err != nil {
		t.Fatal(err)
	}
	for i := range notes {
		if noteField(t, f.local.db, notes[i].PublicID, "front") == front {
			return notes[i].PublicID
		}
	}
	t.Fatalf("local note with front %q not found", front)
	return ""
}

func TestIncrementalClientPaginationResumesAfterInterruption(t *testing.T) {
	f := newIncrementalFixture(t)
	fields := make([]map[string]string, 205)
	for i := range fields {
		fields[i] = map[string]string{"front": fmt.Sprintf("bulk %03d", i), "back": "answer"}
	}
	createNotesREST(t, f.server.router(), f.deck.PublicID, f.noteType.PublicID, f.key, fields)

	f.proxy.mu.Lock()
	f.proxy.failPullAt = 2
	f.proxy.pullCounter = 0
	f.proxy.mu.Unlock()
	if v, err := f.sync(t); err == nil {
		t.Fatalf("expected the second change page to be interrupted; result=%+v", v)
	}
	var localCount int64
	if err := f.local.db.Model(&store.Note{}).Count(&localCount).Error; err != nil {
		t.Fatal(err)
	}
	if localCount != 101 {
		t.Fatalf("notes after first committed page = %d, want 101", localCount)
	}
	v := f.mustSync(t)
	if v.Conflicts != 0 {
		t.Fatalf("resumed sync = %+v", v)
	}
	var serverCount int64
	if err := f.server.db.Model(&store.Note{}).Count(&serverCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.local.db.Model(&store.Note{}).Count(&localCount).Error; err != nil {
		t.Fatal(err)
	}
	if serverCount != 206 || localCount != 206 {
		t.Fatalf("note counts server=%d local=%d, want 206", serverCount, localCount)
	}
	if v = f.mustSync(t); v.Pulled != 0 || v.Pushed != 0 || v.Conflicts != 0 {
		t.Fatalf("sync after completed pagination = %+v", v)
	}
}

func TestIncrementalClientConflictDoesNotBlockOtherNotes(t *testing.T) {
	f := newIncrementalFixture(t)
	createNotesREST(t, f.server.router(), f.deck.PublicID, f.noteType.PublicID, f.key,
		[]map[string]string{{"front": "second", "back": "answer"}})
	if v := f.mustSync(t); v.Pulled != 1 || v.Conflicts != 0 {
		t.Fatalf("pull second note = %+v", v)
	}
	note1 := f.serverNoteByFront(t, "initial")
	note2 := f.serverNoteByFront(t, "second")
	note1Local := f.localNoteByFront(t, "initial")
	if err := f.local.db.AutoMigrate(&decksync.Answer{}); err != nil {
		t.Fatal(err)
	}
	var actor store.User
	if err := f.local.db.First(&actor).Error; err != nil {
		t.Fatal(err)
	}
	for _, noteID := range []string{note1Local, note2} {
		var card store.Card
		if err := f.local.db.Joins("JOIN notes ON notes.id = cards.note_id").Where("notes.public_id = ?", noteID).Take(&card).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := f.local.api.SubmitReview(WithOfflineReviews(context.Background()), &actor, nil, SubmitReviewInput{CardID: card.PublicID, Rating: 3, ExpectedVersion: 0}); err != nil {
			t.Fatal(err)
		}
	}

	f.editLocalNote(t, note1Local, "mine")
	status, raw := doJSON(t, f.server.router(), http.MethodPatch, "/api/v1/notes/"+note1, f.key,
		fmt.Sprintf(`{"note_type":%q,"fields":{"front":"theirs","back":"answer"}}`, f.noteType.PublicID))
	if status != http.StatusOK {
		t.Fatalf("server edit note1 status=%d body=%s", status, raw)
	}
	status, raw = doJSON(t, f.server.router(), http.MethodPatch, "/api/v1/notes/"+note2, f.key,
		fmt.Sprintf(`{"note_type":%q,"fields":{"front":"theirs","back":"answer"}}`, f.noteType.PublicID))
	if status != http.StatusOK {
		t.Fatalf("server edit note2 status=%d body=%s", status, raw)
	}
	v := f.mustSync(t)
	if v.Conflicts != 1 || v.Pushed != 1 || v.Pulled != 1 {
		t.Fatalf("conflicted sync = %+v", v)
	}
	if got := noteField(t, f.local.db, note1Local, "front"); got != "mine" {
		t.Fatalf("local conflicting note was overwritten: %q", got)
	}
	if got := noteField(t, f.server.db, note1, "front"); got != "theirs" {
		t.Fatalf("server conflicting note was overwritten: %q", got)
	}
	if got := noteField(t, f.local.db, note2, "front"); got != "theirs" {
		t.Fatalf("unrelated remote note was blocked: %q", got)
	}
	var reviews int64
	if err := f.server.db.Model(&store.Review{}).Joins("JOIN cards ON cards.id = reviews.card_id").Joins("JOIN notes ON notes.id = cards.note_id").Where("notes.public_id = ?", note2).Count(&reviews).Error; err != nil || reviews != 1 {
		t.Fatalf("unrelated review not uploaded: %d %v", reviews, err)
	}
	if err := f.server.db.Model(&store.Review{}).Joins("JOIN cards ON cards.id = reviews.card_id").Joins("JOIN notes ON notes.id = cards.note_id").Where("notes.public_id = ?", note1).Count(&reviews).Error; err != nil || reviews != 0 {
		t.Fatalf("conflicting review uploaded: %d %v", reviews, err)
	}
	if v = f.mustSync(t); v.Conflicts != 1 || v.Pushed != 0 || v.Pulled != 0 {
		t.Fatalf("repeated conflicted sync = %+v", v)
	}

	f.editLocalNote(t, note2, "local keep")
	status, raw = doJSON(t, f.server.router(), http.MethodDelete, "/api/v1/notes/"+note2, f.key, "")
	if status != http.StatusOK {
		t.Fatalf("server delete note2 status=%d body=%s", status, raw)
	}
	v = f.mustSync(t)
	if v.Conflicts != 2 || v.Pushed != 0 || v.Pulled != 0 {
		t.Fatalf("edit/delete conflict sync = %+v", v)
	}
	if got := noteField(t, f.local.db, note2, "front"); got != "local keep" {
		t.Fatalf("deleted remote note removed local edit: %q", got)
	}
	var deleted store.Note
	if err := f.server.db.Unscoped().Where("public_id = ?", note2).Take(&deleted).Error; err != nil || !deleted.DeletedAt.Valid {
		t.Fatalf("server note2 deletion lost: %+v %v", deleted, err)
	}
	if v = f.mustSync(t); v.Conflicts != 2 || v.Pushed != 0 || v.Pulled != 0 {
		t.Fatalf("repeated edit/delete conflict sync = %+v", v)
	}
}

func TestIncrementalClientPullsNewNoteTypeAndNote(t *testing.T) {
	f := newIncrementalFixture(t)
	cfg, err := f.noteType.Config()
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"name": "Extra", "config": cfg})
	if err != nil {
		t.Fatal(err)
	}
	status, raw := doJSON(t, f.server.router(), http.MethodPost, "/api/v1/decks/"+f.deck.PublicID+"/note-types", f.key, string(body))
	if status != http.StatusCreated {
		t.Fatalf("create note type status=%d body=%s", status, raw)
	}
	var created NoteTypeJSON
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode note type: %v", err)
	}
	createNotesREST(t, f.server.router(), f.deck.PublicID, created.ID, f.key,
		[]map[string]string{{"front": "extra note", "back": "answer"}})
	v := f.mustSync(t)
	if v.Pulled != 1 || v.Conflicts != 0 {
		t.Fatalf("pull new note type and note = %+v", v)
	}
	if got := noteField(t, f.local.db, f.localNoteByFront(t, "extra note"), "front"); got != "extra note" {
		t.Fatalf("new type note front = %q", got)
	}
	var localTypes []store.NoteType
	if err := f.local.db.Where("deck_id = (SELECT id FROM decks WHERE public_id = ?)", f.localDeck).Find(&localTypes).Error; err != nil {
		t.Fatal(err)
	}
	if len(localTypes) < 2 {
		t.Fatalf("local note types = %d, want at least 2", len(localTypes))
	}

	// A server-side note type update is recorded and pulled before a later
	// note edit; the local mapping must remain usable.
	updateBody, err := json.Marshal(map[string]any{
		"name": created.Name, "version": created.Version,
		"config": func() map[string]any {
			raw, _ := json.Marshal(created.Config)
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			m["css"] = ".card { color: red; }"
			return m
		}(),
	})
	if err != nil {
		t.Fatal(err)
	}
	status, raw = doJSON(t, f.server.router(), http.MethodPatch, "/api/v1/decks/"+f.deck.PublicID+"/note-types/"+created.ID, f.key, string(updateBody))
	if status != http.StatusOK {
		t.Fatalf("update note type status=%d body=%s", status, raw)
	}
	extraServerID := f.serverNoteByFront(t, "extra note")
	status, raw = doJSON(t, f.server.router(), http.MethodPatch, "/api/v1/notes/"+extraServerID, f.key,
		fmt.Sprintf(`{"note_type":%q,"fields":{"front":"extra edited","back":"answer"}}`, created.ID))
	if status != http.StatusOK {
		t.Fatalf("update extra note status=%d body=%s", status, raw)
	}
	v = f.mustSync(t)
	if v.Conflicts != 0 || v.Pulled != 1 {
		t.Fatalf("pull type update and note edit = %+v", v)
	}
	if got := noteField(t, f.local.db, extraServerID, "front"); got != "extra edited" {
		t.Fatalf("extra note after type update = %q", got)
	}
}

func TestIncrementalClientDeleteConvergesWithoutConflict(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()
	serverInitial := f.serverNoteByFront(t, "initial")
	localInitial := f.localNoteByFront(t, "initial")
	var localNote store.Note
	if err := f.local.db.Where("public_id = ?", localInitial).Take(&localNote).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.NewNoteStore(f.local.db).Delete(ctx, localNote.ID); err != nil {
		t.Fatalf("delete local note: %v", err)
	}
	v := f.mustSync(t)
	if v.Conflicts != 0 || v.Pushed != 1 || v.Pulled != 1 {
		t.Fatalf("local delete sync = %+v", v)
	}
	if err := f.server.db.Where("public_id = ?", serverInitial).Take(&store.Note{}).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("server note after local delete: %v", err)
	}
	if v = f.mustSync(t); v.Pushed != 0 || v.Pulled != 0 || v.Conflicts != 0 {
		t.Fatalf("sync after local delete = %+v", v)
	}

	// Both devices delete the same note before either syncs: they agree, so no
	// conflict is recorded.
	createNotesREST(t, f.server.router(), f.deck.PublicID, f.noteType.PublicID, f.key,
		[]map[string]string{{"front": "delete both", "back": "answer"}})
	if v = f.mustSync(t); v.Pulled != 1 || v.Conflicts != 0 {
		t.Fatalf("pull note for concurrent delete = %+v", v)
	}
	serverID := f.serverNoteByFront(t, "delete both")
	localID := f.localNoteByFront(t, "delete both")
	localNote = store.Note{}
	if err := f.local.db.Where("public_id = ?", localID).Take(&localNote).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.NewNoteStore(f.local.db).Delete(ctx, localNote.ID); err != nil {
		t.Fatalf("delete local note concurrently: %v", err)
	}
	status, raw := doJSON(t, f.server.router(), http.MethodDelete, "/api/v1/notes/"+serverID, f.key, "")
	if status != http.StatusOK {
		t.Fatalf("concurrent server delete status=%d body=%s", status, raw)
	}
	if v = f.mustSync(t); v.Conflicts != 0 {
		t.Fatalf("concurrent delete conflict = %+v", v)
	}
	if err := f.server.db.Unscoped().Where("public_id = ?", serverID).Take(&store.Note{}).Error; err != nil {
		t.Fatal(err)
	}
	if v = f.mustSync(t); v.Pushed != 0 || v.Pulled != 0 || v.Conflicts != 0 {
		t.Fatalf("sync after concurrent delete = %+v", v)
	}
}

func TestIncrementalClientMediaVerifiedAndOrdered(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()
	var localDeck store.Deck
	if err := f.local.db.Take(&localDeck).Error; err != nil {
		t.Fatal(err)
	}
	var localUser store.User
	if err := f.local.db.First(&localUser).Error; err != nil {
		t.Fatal(err)
	}
	localRaw := append([]byte("\x89PNG\r\n\x1a\n"), []byte("local media")...)
	localBlob, err := store.NewMediaStore(f.local.db).SaveBytes(ctx, f.client.Media, "image/png", localRaw, &localUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	name, err := store.RegisterUploadedMediaName(ctx, f.local.db, localDeck.ID, localBlob.Sha256, localBlob.Mime)
	if err != nil {
		t.Fatal(err)
	}
	f.editLocalNote(t, f.localNoteByFront(t, "initial"), `<img src="`+name+`">`)
	if result, err := f.sync(t); err != nil || result.Pushed != 1 {
		t.Fatalf("local media push: %+v %v", result, err)
	}
	remoteMedia, err := media.New(f.server.api.mediaRoot, f.server.db)
	if err != nil {
		t.Fatal(err)
	}
	_, file, err := remoteMedia.Open(ctx, localBlob.Sha256)
	if err != nil {
		t.Fatal(err)
	}
	actual, _ := io.ReadAll(file)
	file.Close()
	if !bytes.Equal(actual, localRaw) {
		t.Fatal("uploaded media changed")
	}
	remoteRaw := append([]byte("\x89PNG\r\n\x1a\n"), []byte("remote media")...)
	remoteBlob, err := store.NewMediaStore(f.server.db).SaveBytes(ctx, f.server.api.mediaRoot, "image/png", remoteRaw, &f.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	remoteName, err := store.RegisterUploadedMediaName(store.WithSyncChanges(ctx, store.SyncServerDeviceID), f.server.db, f.deck.ID, remoteBlob.Sha256, remoteBlob.Mime)
	if err != nil {
		t.Fatal(err)
	}
	var remoteNote store.Note
	if err := f.server.db.First(&remoteNote).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.NewNoteStore(f.server.db).Update(store.WithSyncChanges(ctx, store.SyncServerDeviceID), &remoteNote, map[string]any{"front": `<img src="` + remoteName + `">`, "back": "answer"}); err != nil {
		t.Fatal(err)
	}
	f.proxy.mu.Lock()
	f.proxy.corruptMedia = true
	f.proxy.mu.Unlock()
	if _, err := f.sync(t); err == nil {
		t.Fatal("corrupt media accepted")
	}
	if row, err := store.NewMediaStore(f.local.db).BySha256(ctx, remoteBlob.Sha256); err != nil || row != nil {
		t.Fatalf("corrupt media persisted: %+v %v", row, err)
	}
	f.proxy.mu.Lock()
	f.proxy.corruptMedia = false
	f.proxy.mu.Unlock()
	if result, err := f.sync(t); err != nil || result.Pulled != 1 {
		t.Fatalf("remote media retry: %+v %v", result, err)
	}
	localMedia, err := media.New(f.client.Media, f.local.db)
	if err != nil {
		t.Fatal(err)
	}
	_, file, err = localMedia.Open(ctx, remoteBlob.Sha256)
	if err != nil {
		t.Fatal(err)
	}
	actual, _ = io.ReadAll(file)
	file.Close()
	if !bytes.Equal(actual, remoteRaw) {
		t.Fatal("downloaded media changed")
	}
	if result, err := f.sync(t); err != nil || result.Pushed+result.Pulled+result.Conflicts != 0 {
		t.Fatalf("repeat media sync: %+v %v", result, err)
	}
	// A same-name collision must retain both existing blobs and aliases.
	if err := store.NewMediaNameStore(f.local.db).Upsert(ctx, localDeck.ID, remoteName, localBlob.Sha256); err != nil {
		t.Fatal(err)
	}
	if result, err := f.sync(t); err != nil || result.Conflicts != 1 {
		t.Fatalf("alias conflict: %+v %v", result, err)
	}
	localAlias, err := store.NewMediaNameStore(f.local.db).ByName(ctx, localDeck.ID, remoteName)
	if err != nil || localAlias.Sha256 != localBlob.Sha256 {
		t.Fatal("local alias overwritten")
	}
	serverAlias, err := store.NewMediaNameStore(f.server.db).ByName(ctx, f.deck.ID, remoteName)
	if err != nil || serverAlias.Sha256 != remoteBlob.Sha256 {
		t.Fatal("server alias overwritten")
	}
}

func TestIncrementalClientPushesNewNoteTypeBeforeNote(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()
	var deck store.Deck
	if err := f.local.db.Take(&deck).Error; err != nil {
		t.Fatal(err)
	}
	cfg, err := f.noteType.Config()
	if err != nil {
		t.Fatal(err)
	}
	nt := store.NoteType{DeckID: deck.ID, Name: "New local type"}
	if err := store.NewNoteTypeStore(f.local.db).Create(ctx, &nt, cfg); err != nil {
		t.Fatal(err)
	}
	note := store.Note{DeckID: deck.ID, NoteTypeID: &nt.ID}
	if _, err := store.NewNoteStore(f.local.db).Create(ctx, &note, map[string]any{"front": "new type note", "back": "answer"}); err != nil {
		t.Fatal(err)
	}
	f.proxy.mu.Lock()
	f.proxy.dropPush = true
	f.proxy.mu.Unlock()
	if _, err := f.sync(t); err == nil {
		t.Fatal("expected lost type response")
	}
	if result, err := f.sync(t); err != nil || result.Pushed != 2 || result.Conflicts != 0 {
		t.Fatalf("type retry: %+v %v", result, err)
	}
	var remoteType store.NoteType
	if err := f.server.db.Where("public_id = ? AND deck_id = ?", nt.PublicID, f.deck.ID).Take(&remoteType).Error; err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := f.server.db.Model(&store.Note{}).Where("public_id = ? AND note_type_id = ?", note.PublicID, remoteType.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("dependent note missing: %d %v", count, err)
	}
	if result, err := f.sync(t); err != nil || result.Pushed != 0 || result.Conflicts != 0 {
		t.Fatalf("repeat type sync: %+v %v", result, err)
	}
}

func TestIncrementalClientTypeEditPreservesDependentNotes(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()
	var localType store.NoteType
	if err := f.local.db.First(&localType).Error; err != nil {
		t.Fatal(err)
	}
	cfg, err := localType.Config()
	if err != nil {
		t.Fatal(err)
	}
	cfg.CSS = ".card { color: red; }"
	if _, err := store.NewNoteTypeStore(f.local.db).Update(ctx, &localType, cfg, store.NoteTypeUpdateOptions{ExpectedVersion: localType.Version}); err != nil {
		t.Fatal(err)
	}
	localNote := f.localNoteByFront(t, "initial")
	f.editLocalNote(t, localNote, "edited with type")
	if result, err := f.sync(t); err != nil || result.Pushed != 2 || result.Conflicts != 0 {
		t.Fatalf("type and note push: %+v %v", result, err)
	}
	remoteType, err := store.NewNoteTypeStore(f.server.db).ByID(ctx, f.noteType.ID)
	if err != nil {
		t.Fatal(err)
	}
	remoteCfg, err := remoteType.Config()
	if err != nil || remoteCfg.CSS != cfg.CSS {
		t.Fatalf("type update missing: %+v %v", remoteCfg, err)
	}
	remoteCfg.CSS = ".card { color: blue; }"
	if _, err = store.NewNoteTypeStore(f.server.db).Update(store.WithSyncChanges(ctx, store.SyncServerDeviceID), remoteType, remoteCfg, store.NoteTypeUpdateOptions{ExpectedVersion: remoteType.Version}); err != nil {
		t.Fatal(err)
	}
	if result, err := f.sync(t); err != nil || result.Conflicts != 0 {
		t.Fatalf("remote type pull: %+v %v", result, err)
	}
	localTypeAfter, err := store.NewNoteTypeStore(f.local.db).ByID(ctx, localType.ID)
	if err != nil {
		t.Fatal(err)
	}
	afterCfg, err := localTypeAfter.Config()
	if err != nil || afterCfg.CSS != remoteCfg.CSS {
		t.Fatalf("local type not updated: %+v %v", afterCfg, err)
	}
	if got := noteField(t, f.local.db, localNote, "front"); got != "edited with type" {
		t.Fatal(got)
	}
	if result, err := f.sync(t); err != nil || result.Pushed+result.Pulled+result.Conflicts != 0 {
		t.Fatalf("repeat type sync: %+v %v", result, err)
	}
}

func TestIncrementalClientProgressUsesSubsetAfterBaseline(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()
	// Establish the one-time progress cursor, then verify an idle sync and a
	// local answer never request a complete deck progress snapshot again.
	f.mustSync(t)
	f.proxy.mu.Lock()
	baseline := f.proxy.fullProgress
	f.proxy.mu.Unlock()
	f.mustSync(t)
	var actor store.User
	var card store.Card
	if err := f.local.db.First(&actor).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.local.db.First(&card).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := f.local.api.SubmitReview(WithOfflineReviews(ctx), &actor, nil, SubmitReviewInput{CardID: card.PublicID, Rating: 3, ExpectedVersion: 0}); err != nil {
		t.Fatal(err)
	}
	if result, err := f.sync(t); err != nil || result.Pushed != 1 {
		t.Fatalf("incremental local answer: %+v %v", result, err)
	}
	if result, err := f.sync(t); err != nil || result.Pushed != 0 {
		t.Fatalf("answer replay: %+v %v", result, err)
	}
	f.proxy.mu.Lock()
	full, subset := f.proxy.fullProgress, f.proxy.subsetProgress
	f.proxy.mu.Unlock()
	if full != baseline || subset == 0 {
		t.Fatalf("progress snapshots: baseline=%d full=%d subset=%d", baseline, full, subset)
	}
	var count int64
	if err := f.server.db.Model(&store.Review{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("server review count %d %v", count, err)
	}
}

func TestIncrementalClientUnusedTypeCreateAndDelete(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()
	var deck store.Deck
	if err := f.local.db.Take(&deck).Error; err != nil {
		t.Fatal(err)
	}
	cfg, err := f.noteType.Config()
	if err != nil {
		t.Fatal(err)
	}
	nt := store.NoteType{DeckID: deck.ID, Name: "Unused custom type"}
	if err := store.NewNoteTypeStore(f.local.db).Create(ctx, &nt, cfg); err != nil {
		t.Fatal(err)
	}
	if result, err := f.sync(t); err != nil || result.Pushed != 1 {
		t.Fatalf("unused type push: %+v %v", result, err)
	}
	if _, err := store.NewNoteTypeStore(f.local.db).Delete(ctx, nt.ID, store.NoteTypeDeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if result, err := f.sync(t); err != nil || result.Pushed != 1 {
		t.Fatalf("unused type deletion: %+v %v", result, err)
	}
	if _, err := store.NewNoteTypeStore(f.server.db).ByPublicID(ctx, nt.PublicID); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("server type survived delete: %v", err)
	}
	if result, err := f.sync(t); err != nil || result.Pushed != 0 || result.Conflicts != 0 {
		t.Fatalf("deleted type replay: %+v %v", result, err)
	}
}

func TestSyncMediaUploadRejectsBadHashAndUnauthorizedDeck(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()
	hash := strings.Repeat("a", 64)
	path := "/api/v1/sync/decks/" + f.deck.PublicID + "/media/" + hash + "?name=picture.png"
	request := func(key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, path, strings.NewReader("wrong bytes"))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/octet-stream")
		rec := httptest.NewRecorder()
		f.server.router().ServeHTTP(rec, req)
		return rec
	}
	if rec := request(f.key); rec.Code != http.StatusBadRequest {
		t.Fatalf("corrupt upload status=%d", rec.Code)
	}
	outsider := seedUser(t, f.server.db, "outsider_media", store.RoleUser)
	key := seedKey(t, f.server.keys, outsider.ID, []string{store.ScopeRead, store.ScopeWrite}, nil)
	if rec := request(key.Plaintext); rec.Code != http.StatusForbidden && rec.Code != http.StatusNotFound {
		t.Fatalf("unauthorized upload status=%d", rec.Code)
	}
	if row, err := store.NewMediaStore(f.server.db).BySha256(ctx, hash); err != nil || row != nil {
		t.Fatalf("bad media published: %+v %v", row, err)
	}
}
