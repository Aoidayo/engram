package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/store"
)

func TestOfflineReplica(t *testing.T) {
	ctx := context.Background()
	server := newTestEnv(t, 500, 500)
	local := newTestEnv(t, 500, 500)
	u := seedUser(t, server.db, "remote", store.RoleUser)
	lu := seedUser(t, local.db, "local", store.RoleUser)
	if err := local.db.AutoMigrate(&decksync.Answer{}); err != nil {
		t.Fatal(err)
	}
	d := seedDeck(t, server.db, u.ID)
	nt := createStockNoteType(t, server.db, d.ID, "basic")
	k := seedKey(t, server.keys, u.ID, []string{store.ScopeRead, store.ScopeWrite, store.ScopeReview}, nil)
	server.api.mediaRoot = t.TempDir()
	router := server.router()
	body := fmt.Sprintf(`{"notes":[{"note_type":%q,"fields":{"front":"question","back":"answer"},"external_ref":"n:1"}]}`, nt.PublicID)
	if status, raw := doJSON(t, router, "POST", "/api/v1/decks/"+d.PublicID+"/notes", k.Plaintext, body); status != 200 {
		t.Fatal(status, string(raw))
	}
	srv := httptest.NewServer(router)
	defer srv.Close()
	client := decksync.Client{DB: local.db, Media: t.TempDir()}
	q := decksync.Request{Address: srv.URL, AllowHTTP: true, Key: k.Plaintext, Deck: d.PublicID}
	sync := func() decksync.Result {
		t.Helper()
		v, e := client.Run(ctx, q)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	if v := sync(); v.Pulled != 1 || v.Legacy {
		t.Fatal(v)
	}
	if v := sync(); v.Pulled+v.Pushed+v.Conflicts != 0 {
		t.Fatal(v)
	}
	edit := func(env *testEnv, text string) {
		t.Helper()
		var n store.Note
		if e := env.db.First(&n).Error; e != nil {
			t.Fatal(e)
		}
		ns := store.NewNoteStore(env.db)
		writeCtx := ctx
		if env == server {
			// The central server records business writes in its content stream.
			writeCtx = store.WithSyncChanges(ctx, store.SyncServerDeviceID)
		}
		_, cfg, e := ns.NoteTypeFor(writeCtx, &n)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = ns.Update(writeCtx, &n, map[string]any{cfg.Fields[0].ID: text, cfg.Fields[1].ID: "answer"}); e != nil {
			t.Fatal(e)
		}
	}
	edit(local, "local change")
	if v := sync(); v.Pushed != 1 {
		t.Fatal(v)
	}
	edit(server, "remote change")
	if v := sync(); v.Pulled != 1 {
		t.Fatal(v)
	}
	review := func(env *testEnv, actor *store.User, version int) {
		t.Helper()
		var card store.Card
		if e := env.db.First(&card).Error; e != nil {
			t.Fatal(e)
		}
		c := ctx
		if env == local {
			c = WithOfflineReviews(ctx)
		}
		if _, e := env.api.SubmitReview(c, actor, nil, SubmitReviewInput{CardID: card.PublicID, Rating: 3, ExpectedVersion: version}); e != nil {
			t.Fatal(e)
		}
	}
	review(local, lu, 0)
	if v := sync(); v.Pushed != 1 || v.Conflicts != 0 {
		t.Fatal(v)
	}
	if v := sync(); v.Pushed+v.Conflicts != 0 {
		t.Fatal(v)
	}
	review(server, u, 1)
	if v := sync(); v.Pulled != 1 || v.Conflicts != 0 {
		t.Fatal(v)
	}
	for _, env := range []*testEnv{local, server} {
		var count int64
		env.db.Model(&store.Review{}).Count(&count)
		if count != 2 {
			t.Fatal(count)
		}
	}
	review(server, u, 2)
	review(local, lu, 2)
	if v := sync(); v.Conflicts != 1 || v.Pushed+v.Pulled != 0 {
		t.Fatal(v)
	}
	edit(local, "mine")
	edit(server, "theirs")
	if v := sync(); v.Conflicts != 1 || v.Pulled+v.Pushed != 0 {
		t.Fatal(v)
	}
	for _, env := range []*testEnv{local, server} {
		var count int64
		env.db.Model(&store.Note{}).Count(&count)
		if count != 1 {
			t.Fatal(count)
		}
	}
}

func TestReplicaLegacyAndStaleWrite(t *testing.T) {
	ctx := context.Background()
	server := newTestEnv(t, 100, 100)
	local := newTestEnv(t, 100, 100)
	u := seedUser(t, server.db, "remote", store.RoleUser)
	seedUser(t, local.db, "local", store.RoleUser)
	d := seedDeck(t, server.db, u.ID)
	nt := createStockNoteType(t, server.db, d.ID, "basic")
	k := seedKey(t, server.keys, u.ID, []string{store.ScopeRead, store.ScopeWrite}, nil)
	server.api.mediaRoot = t.TempDir()
	router := server.router()
	body := fmt.Sprintf(`{"notes":[{"note_type":%q,"fields":{"front":"old","back":"answer"},"external_ref":"anki:stable-guid"}]}`, nt.PublicID)
	if status, raw := doJSON(t, router, "POST", "/api/v1/decks/"+d.PublicID+"/notes", k.Plaintext, body); status != 200 {
		t.Fatal(status, string(raw))
	}
	var n store.Note
	if err := server.db.First(&n).Error; err != nil {
		t.Fatal(err)
	}
	rev := store.NoteRevision(&n, nt)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("legacy write")
		}
		r.URL.RawQuery = strings.ReplaceAll(r.URL.RawQuery, "sync=1", "sync=0")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		w.WriteHeader(rec.Code)
		w.Write(rec.Body.Bytes())
	}))
	defer srv.Close()
	c := decksync.Client{DB: local.db, Media: t.TempDir()}
	q := decksync.Request{Address: srv.URL, Key: k.Plaintext, Deck: d.PublicID}
	if _, e := c.Run(ctx, q); e == nil {
		t.Fatal("HTTP without confirmation")
	}
	q.AllowHTTP = true
	for i := 0; i < 2; i++ {
		v, e := c.Run(ctx, q)
		if e != nil || !v.Legacy || v.Pulled != 1-i {
			t.Fatal(v, e)
		}
	}
	if _, err := store.NewNoteStore(server.db).Update(ctx, &n, map[string]any{"front": "new", "back": "answer"}); err != nil {
		t.Fatal(err)
	}
	payload := fmt.Sprintf(`{"note_type":%q,"fields":{"front":"stale","back":"answer"}}`, nt.PublicID)
	req := httptest.NewRequest("PUT", "/api/v1/sync/notes/"+n.PublicID, strings.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+k.Plaintext)
	req.Header.Set("If-Match", `"`+rev+`"`)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 409 {
		t.Fatal(rec.Code, rec.Body.String())
	}
}
