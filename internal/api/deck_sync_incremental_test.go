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

type syncProxy struct {
	mu          sync.Mutex
	handler     http.Handler
	dropPush    bool
	failPullAt  int
	pullCounter int
}

func newSyncProxy(handler http.Handler) *syncProxy {
	return &syncProxy{handler: handler}
}

func (p *syncProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	if v.Conflicts != 1 || v.Pushed != 0 || v.Pulled != 1 {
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
