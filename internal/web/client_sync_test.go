//go:build engramclient && cgo

package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"git.nite07.com/nite/engram/internal/api"
	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/store"
)

func TestAutoSyncSelected(t *testing.T) {
	ctx := context.Background()
	remote, db, owner, _, _ := newNotesServer(t)
	local, ld, uid, cookies, csrf := newNotesServer(t)
	user := userPublicID(t, ld, uid)
	d := seedDeck(t, db, owner, "first")
	seedBasic(t, db, d.ID, "front", "back")
	other := seedDeck(t, db, owner, "second")
	seedBasic(t, db, other.ID, "other", "back")
	if err := ld.AutoMigrate(&decksync.Answer{}); err != nil {
		t.Fatal(err)
	}
	var offline atomic.Bool
	var limited atomic.Bool
	var slow atomic.Bool
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if slow.Load() {
			<-r.Context().Done()
			return
		}
		if offline.Load() {
			panic(http.ErrAbortHandler)
		}
		if limited.Load() {
			w.Header().Set("Retry-After", "32")
			w.WriteHeader(429)
			return
		}
		remote.Handler().ServeHTTP(w, r)
	}))
	defer srv.Close()
	key, e := decksync.DeviceKey(ctx, srv.URL, true, "owner", "Sup3rSecret!", "", nil)
	if e != nil {
		t.Fatal(e)
	}
	client := decksync.Client{DB: ld, Media: t.TempDir()}
	profileDir := filepath.Join(t.TempDir(), "private")
	if e = local.EnableClientSync(client, profileDir); e != nil {
		t.Fatal(e)
	}
	for _, headers := range []map[string]string{{"Origin": "http://example.com"}, {"Origin": "https://example.org", "X-CSRF-Token": csrf}} {
		if rec := postJSON(local, "/api/v1/client/sync", map[string]string{"action": "status"}, cookies, headers); rec.Code != 403 {
			t.Fatal(rec.Code)
		}
	}
	q := decksync.Request{Address: srv.URL, Key: key, AllowHTTP: true, Deck: d.PublicID}
	var item []byte
	vault := func(id string, action int, data []byte) ([]byte, error) {
		if id != user {
			t.Fatal("profile crossed user boundary")
		}
		if action == 1 {
			item = data
		}
		if action == 2 {
			item = nil
		}
		return item, nil
	}
	if _, e = runClientSync(ctx, client, user, "save", q, []string{d.PublicID}, vault); e == nil || item != nil {
		t.Fatal("unbound deck accepted")
	}
	vault = localProfileStore(profileDir)
	profilePath := localProfilePath(profileDir, user)
	if _, statErr := os.Stat(profilePath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("failed unbound save unexpectedly wrote a profile", statErr)
	}
	if v, e := runClientSync(ctx, client, user, "", q, nil, vault); e != nil || v.Pulled != 1 {
		t.Fatal(e, v.Status)
	}
	// A successful API-key connection is reusable across restarts without
	// enabling automatic synchronization or choosing a deck.
	connected, e := runClientSync(ctx, client, user, "status", decksync.Request{}, nil, vault)
	rawStatus, _ := json.Marshal(connected)
	if e != nil || connected.Status != "connected" || connected.Address != srv.URL || len(connected.Selected) != 0 || strings.Contains(string(rawStatus), key) {
		t.Fatal("connection not saved without auto sync", e, connected.Status, len(connected.Selected))
	}
	stored, e := os.ReadFile(profilePath)
	if e != nil || !strings.Contains(string(stored), srv.URL) || !strings.Contains(string(stored), key) {
		t.Fatal("successful connection missing from local profile", e)
	}
	if v, e := runClientSync(ctx, client, user, "auto", decksync.Request{Address: "https://example.invalid"}, nil, vault); e != nil || v.Status != "connected" || v.Pulled != 0 || v.Pushed != 0 {
		t.Fatal("saved connection unexpectedly ran auto sync", e, v.Status)
	}
	var manualNote store.Note
	if err := ld.Take(&manualNote).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.NewNoteStore(ld).SetTags(ctx, []uint64{manualNote.ID}, []string{"manual"}, false); err != nil {
		t.Fatal(err)
	}
	manual, e := runClientSync(ctx, client, user, "manual", decksync.Request{Address: "https://example.invalid"}, []string{d.PublicID, other.PublicID}, vault)
	if e != nil || manual.Status != "synced" || manual.Pushed != 1 || manual.Pulled != 0 || len(manual.Reports) != 2 || manual.Reports[0].Status != "complete" || manual.Reports[1].Reason != "unavailable" {
		t.Fatalf("one-time sync of a downloaded deck and an unbound deck: %+v, %v", manual, e)
	}
	var remoteNote store.Note
	if err := db.Where("deck_id = ?", d.ID).Take(&remoteNote).Error; err != nil || remoteNote.TagsJSON != store.TagsJSON([]string{"manual"}) {
		t.Fatalf("manual change was not uploaded: tags=%s err=%v", remoteNote.TagsJSON, err)
	}
	manualSuccess := manual.Reports[0].LastSuccess
	if manualSuccess == nil || manual.Reports[0].Mode != "manual" || manual.Reports[0].LocalID == "" || manual.Reports[1].LastSuccess != nil {
		t.Fatalf("manual reports missing the mode, replica or success time: %+v", manual.Reports)
	}
	if status, err := runClientSync(ctx, client, user, "status", decksync.Request{}, nil, vault); err != nil || status.Address != srv.URL || len(status.Selected) != 0 || len(status.Reports) != 2 || status.Reports[0].LastSuccess == nil || !manualSuccess.Equal(*status.Reports[0].LastSuccess) {
		t.Fatalf("manual history was not persisted with the original profile: %+v %v", status, err)
	}
	if v, e := runClientSync(ctx, client, user, "saved", decksync.Request{Address: "https://example.invalid"}, nil, vault); e != nil || len(v.Decks) != 2 || v.Status != "ready" {
		t.Fatal("saved connection could not list decks without re-entering the key", e, v.Status)
	}
	otherQ := q
	otherQ.Deck = other.PublicID
	if v, err := runClientSync(ctx, client, user, "", otherQ, nil, vault); err != nil || v.Pulled != 1 {
		t.Fatal(err, v.Status)
	}
	if _, e = runClientSync(ctx, client, user, "save_saved", decksync.Request{}, []string{d.PublicID}, vault); e != nil {
		t.Fatal(e)
	}
	status, e := runClientSync(ctx, client, user, "status", decksync.Request{}, nil, vault)
	raw, _ := json.Marshal(status)
	if e != nil || status.Status != "enabled" || strings.Contains(string(raw), key) {
		t.Fatal("unsafe status response")
	}
	for _, action := range []string{"saved", "save_saved"} {
		v, err := runClientSync(ctx, client, user, action, decksync.Request{Address: "https://example.invalid"}, []string{d.PublicID}, vault)
		body, _ := json.Marshal(v)
		if err != nil || len(v.Decks) == 0 || strings.Contains(string(body), key) {
			t.Fatal(action, err, v.Status)
		}
	}
	manual, e = runClientSync(ctx, client, user, "manual", q, []string{d.PublicID}, vault)
	if e != nil || manual.Status != "synced" || len(manual.Reports) != 1 || manual.Reports[0].LastSuccess == nil {
		t.Fatalf("manual sync with auto enabled: %+v %v", manual, e)
	}
	manualSuccess = manual.Reports[0].LastSuccess
	if _, e = runClientSync(ctx, client, user, "save_saved", decksync.Request{}, []string{d.PublicID}, vault); e != nil {
		t.Fatal(e)
	}
	completedAuto, e := runClientSync(ctx, client, user, "auto", q, nil, vault)
	if e != nil || completedAuto.Status != "synced" || len(completedAuto.Reports) != 1 || completedAuto.Reports[0].LastSuccess == nil || completedAuto.Reports[0].FinishedAt == nil || completedAuto.Reports[0].LocalCheckpoint == nil || len(completedAuto.LocalChanges) != 1 || completedAuto.LocalChanges[d.PublicID] {
		t.Fatalf("automatic success time missing: %+v %v", completedAuto, e)
	}
	autoSuccess := completedAuto.Reports[0].LastSuccess
	offline.Store(true)
	var n store.Note
	if e = ld.First(&n).Error; e != nil {
		t.Fatal(e)
	}
	ns := store.NewNoteStore(ld)
	_, cfg, e := ns.NoteTypeFor(ctx, &n)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = ns.Update(store.WithSyncChanges(ctx, store.SyncServerDeviceID), &n, map[string]any{cfg.Fields[0].ID: "offline", cfg.Fields[1].ID: "back"}); e != nil {
		t.Fatal(e)
	}
	var another store.Note
	if e = ld.Where("id != ?", n.ID).First(&another).Error; e != nil {
		t.Fatal(e)
	}
	_, otherCfg, e := ns.NoteTypeFor(ctx, &another)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = ns.Update(store.WithSyncChanges(ctx, store.SyncServerDeviceID), &another, map[string]any{otherCfg.Fields[0].ID: "do not upload", otherCfg.Fields[1].ID: "back"}); e != nil {
		t.Fatal(e)
	}
	var card store.Card
	if e = ld.Where("note_id = ?", n.ID).First(&card).Error; e != nil {
		t.Fatal(e)
	}
	var actor store.User
	if e = ld.First(&actor, uid).Error; e != nil {
		t.Fatal(e)
	}
	if _, e = local.api.SubmitReview(api.WithOfflineReviews(ctx), &actor, nil, api.SubmitReviewInput{CardID: card.PublicID, Rating: 3, ExpectedVersion: 0}); e != nil {
		t.Fatal(e)
	}
	if v, err := runClientSync(ctx, client, user, "auto", q, nil, vault); err != nil || v.Status != "failed" || len(v.Reports) != 1 || v.Reports[0].LastSuccess == nil || !autoSuccess.Equal(*v.Reports[0].LastSuccess) || v.Reports[0].FinishedAt == nil || !v.LocalChanges[d.PublicID] {
		t.Fatalf("failed run lost the previous automatic success time: %+v %v", v, err)
	}
	if v, err := runClientSync(ctx, client, user, "status", q, nil, vault); err != nil || len(v.Reports) != 2 || len(v.Selected) != 1 || v.Reports[0].Mode != "manual" || v.Reports[0].LastSuccess == nil || !manualSuccess.Equal(*v.Reports[0].LastSuccess) || v.Reports[1].Mode != "auto" || v.Reports[1].Reason == "" {
		t.Fatalf("manual and automatic history did not survive separate runs: %+v %v", v, err)
	}
	var count int64
	db.Model(&store.Review{}).Count(&count)
	if count != 0 {
		t.Fatal("offline review reached remote")
	}
	// Reopen the actual SQLite file with a fresh client to verify persisted baselines.
	var files []struct{ File string }
	if e = ld.Raw("PRAGMA database_list").Scan(&files).Error; e != nil || len(files) == 0 {
		t.Fatal("database filename", e)
	}
	reopened, e := store.Open("sqlite", files[0].File)
	if e != nil {
		t.Fatal(e)
	}
	conn, e := reopened.DB()
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	client = decksync.Client{DB: reopened, Media: client.Media}
	if v, e := runClientSync(ctx, client, user, "status", q, nil, vault); e != nil || v.Status != "enabled" || len(v.Selected) != 1 || v.Selected[0] != d.PublicID {
		t.Fatal("profile lost across reopen", e, v.Status)
	}
	offline.Store(false)
	for i := 0; i < 2; i++ {
		v, e := runClientSync(ctx, client, user, "auto", decksync.Request{Address: "https://example.org"}, nil, vault)
		if e != nil || v.Status != "synced" || v.Pushed != 2*(1-i) || v.Conflicts != 0 {
			t.Fatal(e, v.Status, v.Pushed)
		}
	}
	db.Model(&store.Review{}).Count(&count)
	if count != 1 {
		t.Fatal("review not uploaded exactly once", count)
	}
	var untouched store.Note
	if e = db.Where("deck_id = ?", other.ID).First(&untouched).Error; e != nil || strings.Contains(untouched.FieldsJSON, "do not upload") {
		t.Fatal("unselected deck changed", e)
	}
	{
		// Exercise the actual authenticated endpoint and its deadline, using the local profile.
		slow.Store(true)
		started := time.Now()
		pending := make(chan *httptest.ResponseRecorder, 1)
		beforeExit := requests.Load()
		headers := map[string]string{"Origin": "http://example.com", "X-CSRF-Token": csrf}
		go func() {
			pending <- postJSON(local, "/api/v1/client/sync", map[string]string{"action": "exit"}, cookies, headers)
		}()
		for requests.Load() == beforeExit && time.Since(started) < time.Second {
			time.Sleep(10 * time.Millisecond)
		}
		if requests.Load() == beforeExit {
			t.Fatal("exit check did not reach remote")
		}
		var reply syncReply
		statusRec := postJSON(local, "/api/v1/client/sync", map[string]string{"action": "status"}, cookies, headers)
		if statusRec.Code != 200 || json.Unmarshal(statusRec.Body.Bytes(), &reply) != nil || reply.Status != "enabled" {
			t.Fatal("status blocked by prior page exit", statusRec.Code, reply.Status)
		}
		rec := <-pending
		slow.Store(false)
		if elapsed := time.Since(started); rec.Code != 200 || elapsed < 1900*time.Millisecond || elapsed > 4*time.Second || json.Unmarshal(rec.Body.Bytes(), &reply) != nil || reply.Status != "failed" {
			t.Fatal("exit deadline not enforced", rec.Code, elapsed, reply.Status)
		}
		// A local account switch must see only its own empty profile and leave the original one intact.
		otherUser := createTestUser(t, local, "second_user", "Password123!", store.RoleUser, true)
		secondCookies, secondCSRF := loginJSON(t, local, ld, otherUser.Username, "Password123!")
		before := requests.Load()
		rec = postJSON(local, "/api/v1/client/sync", map[string]string{"action": "auto"}, secondCookies, map[string]string{"Origin": "http://example.com", "X-CSRF-Token": secondCSRF})
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &reply) != nil || reply.Status != "disabled" || requests.Load() != before {
			t.Fatal("another account used saved connection", rec.Code, reply.Status)
		}
		if err := local.accounts.DisableUser(ctx, otherUser.ID); err != nil {
			t.Fatal(err)
		}
		if v, err := runClientSync(ctx, client, user, "status", q, nil, vault); err != nil || v.Status != "enabled" {
			t.Fatal("original profile lost", err, v.Status)
		}
	}
	limited.Store(true)
	if v, e := runClientSync(ctx, client, user, "auto", q, nil, vault); e != nil || v.Status != "limited" || v.RetryAfter != 32 {
		t.Fatal("limit not respected", e, v.Status)
	}
	limited.Store(false)
	var issued store.APIKey
	if e = db.First(&issued).Error; e != nil {
		t.Fatal(e)
	}
	if e = store.NewAPIKeyStore(db).Revoke(ctx, owner, issued.ID, time.Now()); e != nil {
		t.Fatal(e)
	}
	if v, e := runClientSync(ctx, client, user, "auto", q, nil, vault); e != nil || v.Status != "reauthorize" {
		t.Fatal("revocation not reported", e, v.Status)
	}
	q.LocalUser = "another"
	if _, e = client.Run(ctx, q); e == nil {
		t.Fatal("wrong user accepted")
	}
	if _, e = runClientSync(ctx, client, user, "forget", q, nil, vault); e != nil {
		t.Fatal("profile retained")
	}
	before := requests.Load()
	if v, e := runClientSync(ctx, client, user, "auto", q, nil, vault); e != nil || v.Status != "disabled" || requests.Load() != before {
		t.Fatal("disabled profile still syncs", e, v.Status)
	}
	if e = ld.First(&n).Error; e != nil {
		t.Fatal("local copy removed")
	}
}

func TestDeviceKeyNoRedirect(t *testing.T) {
	called := false
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			called = true
		}
		http.Redirect(w, r, "/redirect", 307)
	}))
	defer s.Close()
	if _, e := decksync.DeviceKey(context.Background(), s.URL, true, "user", "test", "", nil); e == nil || called {
		t.Fatal("followed authentication redirect")
	}
}

func TestDeviceKeySecondFactor(t *testing.T) {
	ctx := context.Background()
	srv, db, uid, _, _ := newNotesServer(t)
	var u store.User
	if err := db.First(&u, uid).Error; err != nil {
		t.Fatal(err)
	}
	secret, _, e := srv.totp.Begin(ctx, u.ID, u.Username)
	if e != nil {
		t.Fatal(e)
	}
	code, e := totp.GenerateCode(secret, time.Now())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = srv.totp.Confirm(ctx, u.ID, code); e != nil {
		t.Fatal(e)
	}
	remote := httptest.NewServer(srv.Handler())
	defer remote.Close()
	if key, e := decksync.DeviceKey(ctx, remote.URL, true, u.Username, "Sup3rSecret!", "", nil); !errors.Is(e, decksync.ErrSecondFactor) || key != "" {
		t.Fatal("missing second factor challenge", e)
	}
	code, e = totp.GenerateCode(secret, time.Now().Add(30*time.Second))
	if e != nil {
		t.Fatal(e)
	}
	if _, e := decksync.DeviceKey(ctx, remote.URL, true, u.Username, "Sup3rSecret!", "invalid", nil); e == nil {
		t.Fatal("accepted invalid second factor")
	}
	client := decksync.Client{DB: db, Media: t.TempDir()}
	key, e := decksync.DeviceKey(ctx, remote.URL, true, u.Username, "Sup3rSecret!", code, func(key string) error {
		_, err := client.Run(ctx, decksync.Request{Address: remote.URL, AllowHTTP: true, Key: key})
		return err
	})
	if e != nil || key == "" {
		t.Fatal("valid second factor did not authorize", e)
	}
}

func TestDeviceKeyCleanup(t *testing.T) {
	ctx := context.Background()
	srv, db, _, _, _ := newNotesServer(t)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/decks" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		srv.Handler().ServeHTTP(w, r)
	}))
	defer remote.Close()
	client := decksync.Client{DB: db, Media: t.TempDir()}
	key, err := decksync.DeviceKey(ctx, remote.URL, true, "owner", "Sup3rSecret!", "", func(key string) error {
		_, e := client.Run(ctx, decksync.Request{Address: remote.URL, AllowHTTP: true, Key: key})
		return e
	})
	if err == nil || key != "" || errors.Is(err, decksync.ErrDeviceCleanup) {
		t.Fatal("failed validation did not revoke key", err)
	}
	var k store.APIKey
	if e := db.First(&k).Error; e != nil || k.RevokedAt == nil {
		t.Fatal("unused key still active", e)
	}
}

// The browser calls the authenticated handler, not DeviceKey directly. Verify
// that challenge and cleanup statuses survive the real local JSON contract.
func TestClientLoginHandlerSecondFactor(t *testing.T) {
	ctx := context.Background()
	remote, db, owner, _, _ := newNotesServer(t)
	var u store.User
	if err := db.First(&u, owner).Error; err != nil {
		t.Fatal(err)
	}
	secret, _, err := remote.totp.Begin(ctx, u.ID, u.Username)
	if err != nil {
		t.Fatal(err)
	}
	confirm, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = remote.totp.Confirm(ctx, u.ID, confirm); err != nil {
		t.Fatal(err)
	}
	remoteHTTP := httptest.NewServer(remote.Handler())
	defer remoteHTTP.Close()
	local, ld, _, cookies, csrf := newNotesServer(t)
	if err := local.EnableClientSync(decksync.Client{DB: ld, Media: t.TempDir()}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Origin": "http://example.com", "X-CSRF-Token": csrf}
	login := func(code string) string {
		rec := postJSON(local, "/api/v1/client/sync", map[string]any{
			"action": "login", "address": remoteHTTP.URL, "allowHTTP": true,
			"username": u.Username, "password": "Sup3rSecret!", "code": code,
		}, cookies, headers)
		var result syncReply
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
			t.Fatal("login handler failed", rec.Code)
		}
		return result.Status
	}
	if status := login(""); status != "totp" {
		t.Fatal("missing second factor challenge", status)
	}
	if status := login("invalid"); status != "login_failed" {
		t.Fatal("invalid second factor accepted", status)
	}
	var active int64
	db.Model(&store.APIKey{}).Where("revoked_at IS NULL").Count(&active)
	if active != 0 {
		t.Fatal("failed sign-in issued a device key")
	}
	code, err := totp.GenerateCode(secret, time.Now().Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if status := login(code); status != "ready" {
		t.Fatal("valid second factor did not authorize", status)
	}
	db.Model(&store.APIKey{}).Where("revoked_at IS NULL").Count(&active)
	if active != 1 {
		t.Fatal("authorized login did not issue exactly one device key", active)
	}
}

func TestClientLoginHandlerCleansFailedListing(t *testing.T) {
	remote, db, _, _, _ := newNotesServer(t)
	remoteHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Sign-in and key revocation still reach the real server.
		if r.URL.Path == "/api/v1/decks" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		remote.Handler().ServeHTTP(w, r)
	}))
	defer remoteHTTP.Close()
	local, ld, _, cookies, csrf := newNotesServer(t)
	if err := local.EnableClientSync(decksync.Client{DB: ld, Media: t.TempDir()}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	rec := postJSON(local, "/api/v1/client/sync", map[string]any{
		"action": "login", "address": remoteHTTP.URL, "allowHTTP": true,
		"username": "owner", "password": "Sup3rSecret!",
	}, cookies, map[string]string{"Origin": "http://example.com", "X-CSRF-Token": csrf})
	var result syncReply
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.Status != "login_failed" {
		t.Fatal("listing failure did not report failed sign-in", rec.Code, result.Status)
	}
	var keys []store.APIKey
	if err := db.Where("name = ?", "Engram Desktop").Find(&keys).Error; err != nil || len(keys) == 0 {
		t.Fatal("listing failure did not create a key to clean up", err)
	}
	for _, key := range keys {
		if key.RevokedAt == nil {
			t.Fatal("failed listing left an active key", key.PublicID)
		}
	}
}

func TestAutoSyncContinuesAfterDeckFailure(t *testing.T) {
	ctx := context.Background()
	remote, db, owner, _, _ := newNotesServerWithRate(t, 5000, 5000)
	_, ld, uid, _, _ := newNotesServer(t)
	user := userPublicID(t, ld, uid)
	first := seedDeck(t, db, owner, "first")
	second := seedDeck(t, db, owner, "second")
	third := seedDeck(t, db, owner, "unselected")
	fourth := seedDeck(t, db, owner, "native")
	fifth := seedDeck(t, db, owner, "not downloaded")
	for _, deck := range []*store.Deck{first, second, third, fourth, fifth} {
		seedBasic(t, db, deck.ID, deck.Name, "back")
	}
	var fail atomic.Bool
	var legacyMode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() && strings.Contains(r.URL.Path, "/sync/decks/"+first.PublicID+"/") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if legacyMode.Load() > 0 && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/decks") {
			rec := httptest.NewRecorder()
			remote.Handler().ServeHTTP(rec, r)
			rec.Header().Del("Engram-Sync-Protocol")
			if legacyMode.Load() == 1 {
				rec.Header().Del("Engram-Sync-User")
			}
			for name, values := range rec.Header() {
				w.Header()[name] = values
			}
			w.WriteHeader(rec.Code)
			_, _ = w.Write(rec.Body.Bytes())
			return
		}
		remote.Handler().ServeHTTP(w, r)
	}))
	defer srv.Close()
	key, err := decksync.DeviceKey(ctx, srv.URL, true, "owner", "Sup3rSecret!", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	client := decksync.Client{DB: ld, Media: t.TempDir()}
	vault := localProfileStore(filepath.Join(t.TempDir(), "profile"))
	q := decksync.Request{Address: srv.URL, Key: key, AllowHTTP: true}
	for i, deck := range []*store.Deck{first, second, third, fourth} {
		if i < 2 {
			legacyMode.Store(int32(i + 1))
		} else {
			legacyMode.Store(0)
		}
		q.Deck = deck.PublicID
		if result, err := runClientSync(ctx, client, user, "", q, nil, vault); err != nil || result.Pulled != 1 {
			t.Fatalf("download: %+v %v", result, err)
		}
	}
	if _, err := runClientSync(ctx, client, user, "save_saved", decksync.Request{}, []string{first.PublicID, second.PublicID, fourth.PublicID}, vault); err != nil {
		t.Fatal(err)
	}
	var localDecks []store.Deck
	if err := ld.Find(&localDecks).Error; err != nil {
		t.Fatal(err)
	}
	for _, deck := range localDecks {
		var note store.Note
		if err := ld.Where("deck_id = ?", deck.ID).Take(&note).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := store.NewNoteStore(ld).Update(ctx, &note, map[string]any{"front": deck.Name + " edited", "back": "back"}); err != nil {
			t.Fatal(err)
		}
	}
	fail.Store(true)
	result, err := runClientSync(ctx, client, user, "auto", decksync.Request{}, nil, vault)
	if err != nil || result.Status != "failed" || len(result.Reports) != 3 || result.Reports[0].Status != "failed" || result.Reports[1].Status != "complete" || result.Reports[1].Pushed != 1 || result.Reports[2].Status != "complete" || result.Reports[2].Pushed != 1 {
		t.Fatalf("mixed batch: %+v %v", result, err)
	}
	var untouched store.Note
	if err := db.Where("deck_id = ?", third.ID).Take(&untouched).Error; err != nil || strings.Contains(untouched.FieldsJSON, "edited") {
		t.Fatalf("unselected deck changed: %v", err)
	}
	fail.Store(false)
	result, err = runClientSync(ctx, client, user, "auto", decksync.Request{}, nil, vault)
	if err != nil || result.Status != "synced" || result.Reports[0].Pushed != 1 || result.Reports[1].Pushed != 0 || result.Reports[2].Pushed != 0 {
		t.Fatalf("retry: %+v %v", result, err)
	}
	if status, err := runClientSync(ctx, client, user, "status", decksync.Request{}, nil, vault); err != nil || len(status.Reports) != 3 || len(status.Selected) != 3 {
		t.Fatalf("persisted reports: %+v %v", status, err)
	}
	if _, err := runClientSync(ctx, client, user, "save_saved", decksync.Request{}, []string{fifth.PublicID}, vault); err == nil {
		t.Fatal("unbound deck selected")
	}
	if result, err := runClientSync(ctx, client, user, "save_saved", decksync.Request{}, nil, vault); err != nil || result.Status != "connected" || len(result.Selected) != 0 {
		t.Fatalf("clear scope: %+v %v", result, err)
	}
}

func TestDeletedReplicaIsRemovedFromSyncScopeAndCanBeDownloadedAgain(t *testing.T) {
	ctx := context.Background()
	remote, db, owner, _, _ := newNotesServer(t)
	_, localDB, localOwner, _, _ := newNotesServer(t)
	localUser := userPublicID(t, localDB, localOwner)
	first := seedDeck(t, db, owner, "first")
	seedBasic(t, db, first.ID, "first front", "back")
	second := seedDeck(t, db, owner, "second")
	seedBasic(t, db, second.ID, "second front", "back")
	var pushes atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/changes") {
			pushes.Add(1)
		}
		remote.Handler().ServeHTTP(w, r)
	}))
	defer srv.Close()
	key, err := decksync.DeviceKey(ctx, srv.URL, true, "owner", "Sup3rSecret!", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	client := decksync.Client{DB: localDB, Media: t.TempDir()}
	vault := localProfileStore(t.TempDir())
	request := decksync.Request{Address: srv.URL, Key: key, AllowHTTP: true}
	for _, remoteDeck := range []string{first.PublicID, second.PublicID} {
		request.Deck = remoteDeck
		if result, err := runClientSync(ctx, client, localUser, "", request, nil, vault); err != nil || result.Pulled != 1 {
			t.Fatalf("download: %+v, %v", result, err)
		}
	}
	selected := []string{first.PublicID, second.PublicID}
	if _, err := runClientSync(ctx, client, localUser, "save_saved", decksync.Request{}, selected, vault); err != nil {
		t.Fatal(err)
	}
	var oldReplica store.Deck
	if err := localDB.Where("name = ?", first.Name).Take(&oldReplica).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.NewDeckStore(localDB).Delete(ctx, localOwner, oldReplica.ID); err != nil {
		t.Fatal(err)
	}
	result, err := runClientSync(ctx, client, localUser, "auto", decksync.Request{}, nil, vault)
	if err != nil || result.Status != "synced" || len(result.Selected) != 1 || result.Selected[0] != second.PublicID || len(result.Reports) != 1 || result.Reports[0].Status != "complete" {
		t.Fatalf("sync after local deletion: %+v, %v", result, err)
	}
	status, err := runClientSync(ctx, client, localUser, "status", decksync.Request{}, nil, vault)
	if err != nil || len(status.Selected) != 1 || status.Selected[0] != second.PublicID {
		t.Fatalf("stored selection: %+v, %v", status, err)
	}
	listed, err := runClientSync(ctx, client, localUser, "saved", decksync.Request{}, nil, vault)
	if err != nil || len(listed.Decks) != 2 {
		t.Fatalf("deck list: %+v, %v", listed, err)
	}
	for _, d := range listed.Decks {
		if d.Downloaded != (d.ID == second.PublicID) || d.Downloaded != (d.LocalID != "") {
			t.Fatalf("incorrect download status: %+v", d)
		}
	}
	result, err = runClientSync(ctx, client, localUser, "saved", decksync.Request{Deck: first.PublicID}, nil, vault)
	if err != nil || result.Pulled != 1 {
		t.Fatalf("redownload: %+v, %v", result, err)
	}
	var newReplica store.Deck
	if err := localDB.Where("name = ?", first.Name).Take(&newReplica).Error; err != nil || newReplica.PublicID == oldReplica.PublicID {
		t.Fatalf("replacement replica: %+v, %v", newReplica, err)
	}
	if _, err := runClientSync(ctx, client, localUser, "save_saved", decksync.Request{}, selected, vault); err != nil {
		t.Fatal(err)
	}
	result, err = runClientSync(ctx, client, localUser, "auto", decksync.Request{}, nil, vault)
	if err != nil || result.Status != "synced" || result.Pushed != 0 || result.Pulled != 0 || result.Conflicts != 0 || pushes.Load() != 0 {
		t.Fatalf("sync after redownload: %+v, pushes=%d, err=%v", result, pushes.Load(), err)
	}
	var remoteNotes int64
	if err := db.Model(&store.Note{}).Where("deck_id = ?", first.ID).Count(&remoteNotes).Error; err != nil || remoteNotes != 1 {
		t.Fatalf("remote notes after local delete and download: %d, %v", remoteNotes, err)
	}
}
