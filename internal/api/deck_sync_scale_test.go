package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/store"
)

type scaleTraffic struct {
	requests, snapshots, packages, fullProgress, contentChanges, pushes int
	uploadBytes, downloadBytes                                          int64
}

type scaleResponse struct {
	http.ResponseWriter
	bytes   int64
	changes []byte
	capture bool
}

func (w *scaleResponse) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	if w.capture {
		w.changes = append(w.changes, p[:n]...)
	}
	return n, err
}

// Seed valid persisted notes, cards and change history in batches. The subsequent
// replica download and all mutations and synchronization use production paths.
func seedScaleDeck(t *testing.T, f *incrementalFixture, count int) []string {
	t.Helper()
	db := f.server.db
	var example store.Note
	var card store.Card
	if err := db.Where("deck_id = ?", f.deck.ID).Take(&example).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("note_id = ?", example.ID).Take(&card).Error; err != nil {
		t.Fatal(err)
	}
	var stream store.SyncStream
	if err := db.Where("deck_id = ? AND stream = ? AND user_id = 0", f.deck.ID, store.SyncStreamContent).Take(&stream).Error; err != nil {
		t.Fatal(err)
	}
	ids := []string{example.PublicID}
	cfg, err := f.noteType.Config()
	if err != nil {
		t.Fatal(err)
	}
	fields := store.NoteFieldValues(example.FieldsJSON)
	started := time.Now()
	if err := db.Transaction(func(tx *gorm.DB) error {
		for start := 1; start < count; start += 200 {
			notes := make([]store.Note, min(200, count-start))
			for i := range notes {
				n := example
				n.ID, n.PublicID, n.ExternalRef = 0, uuid.NewString(), nil
				fields[cfg.Fields[0].ID] = fmt.Sprintf("scale sample %06d", start+i)
				encoded, err := json.Marshal(fields)
				if err != nil {
					return err
				}
				n.FieldsJSON, n.SearchText = string(encoded), fmt.Sprintf("scale sample %06d answer", start+i)
				n.MarkdownFieldsJSON = nil
				notes[i] = n
				ids = append(ids, n.PublicID)
			}
			if err := tx.CreateInBatches(&notes, 50).Error; err != nil {
				return err
			}
			cards := make([]store.Card, len(notes))
			changes := make([]store.SyncChange, len(notes))
			for i, n := range notes {
				c := card
				c.ID, c.PublicID, c.NoteID = 0, uuid.NewString(), n.ID
				cards[i] = c
				payload, version, err := store.NoteSyncSnapshot(&n, f.noteType)
				if err != nil {
					return err
				}
				stream.Seq++
				changes[i] = store.SyncChange{DeckID: f.deck.ID, Stream: store.SyncStreamContent, Seq: stream.Seq, Entity: store.SyncEntityNote, EntityID: n.PublicID, Version: version, Op: store.SyncOpUpsert, PayloadJSON: payload, DeviceID: "scale-fixture", OperationID: uuid.NewString(), CreatedAt: n.CreatedAt}
			}
			if err := tx.CreateInBatches(&cards, 50).Error; err != nil {
				return err
			}
			if err := tx.CreateInBatches(&changes, 50).Error; err != nil {
				return err
			}
		}
		return tx.Model(&store.SyncStream{}).Where("deck_id = ? AND stream = ? AND user_id = 0", f.deck.ID, store.SyncStreamContent).Update("seq", stream.Seq).Error
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("seeded %d notes/cards and history in %s", count, time.Since(started))
	return ids
}

func TestIncrementalClientSQLiteScale(t *testing.T) {
	if os.Getenv("ENGRAM_SYNC_SCALE_TEST") != "1" {
		t.Skip("set ENGRAM_SYNC_SCALE_TEST=1 to run the 100,000-card acceptance test")
	}
	const count = 100000
	server := newTestEnv(t, DefaultReadLimit, DefaultWriteLimit)
	local := newTestEnv(t, 10000, 10000)
	user := seedUser(t, server.db, "scale_remote", store.RoleUser)
	seedUser(t, local.db, "scale_local", store.RoleUser)
	deck := seedDeck(t, server.db, user.ID)
	nt := createStockNoteType(t, server.db, deck.ID, "basic")
	key := seedKey(t, server.keys, user.ID, []string{store.ScopeRead, store.ScopeWrite, store.ScopeReview}, nil).Plaintext
	server.api.mediaRoot = t.TempDir()
	router := server.router()
	createNotesREST(t, router, deck.PublicID, nt.PublicID, key, []map[string]string{{"front": "initial", "back": "answer"}})
	f := &incrementalFixture{server: server, local: local, user: user, deck: deck, noteType: nt, key: key}
	ids := seedScaleDeck(t, f, count)
	var mu sync.Mutex
	var traffic scaleTraffic
	proxy := newSyncProxy(router)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content := r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/changes") && r.URL.Query().Get("stream") == store.SyncStreamContent
		res := &scaleResponse{ResponseWriter: w, capture: content}
		proxy.ServeHTTP(res, r)
		mu.Lock()
		defer mu.Unlock()
		traffic.requests++
		traffic.uploadBytes += max(0, r.ContentLength)
		traffic.downloadBytes += res.bytes
		if strings.HasSuffix(r.URL.Path, "/snapshot") || (strings.HasSuffix(r.URL.Path, "/notes") && r.URL.Query().Get("sync") == "1") {
			traffic.snapshots++
		}
		if strings.HasSuffix(r.URL.Path, "/package") {
			traffic.packages++
		}
		if strings.HasSuffix(r.URL.Path, "/progress") && r.URL.RawQuery == "" {
			traffic.fullProgress++
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/changes") {
			traffic.pushes++
		}
		if content {
			var page struct{ Changes []json.RawMessage }
			if err := json.Unmarshal(res.changes, &page); err == nil {
				traffic.contentChanges += len(page.Changes)
			}
		}
	}))
	defer srv.Close()
	f.client = decksync.Client{DB: local.db, Media: t.TempDir()}
	f.request = decksync.Request{Address: srv.URL, AllowHTTP: true, Key: key, Deck: deck.PublicID}
	f.proxy = proxy
	measured := func(label string) (decksync.Result, scaleTraffic) {
		t.Helper()
		mu.Lock()
		traffic = scaleTraffic{}
		mu.Unlock()
		started := time.Now()
		result := f.mustSync(t)
		mu.Lock()
		observed := traffic
		mu.Unlock()
		t.Logf("%s elapsed=%s traffic=%+v result=%+v", label, time.Since(started), observed, result)
		return result, observed
	}
	checkCount := func(db *gorm.DB) {
		t.Helper()
		for _, model := range []any{&store.Note{}, &store.Card{}} {
			var n int64
			if err := db.Model(model).Count(&n).Error; err != nil || n != count {
				t.Fatalf("%T count=%d want=%d err=%v", model, n, count, err)
			}
		}
	}
	result, observed := measured("initial download")
	if result.Pulled != count || result.Conflicts != 0 || observed.packages != 1 || observed.snapshots != 40 || observed.requests > DefaultReadLimit {
		t.Fatalf("unexpected download: %+v %+v", result, observed)
	}
	checkCount(local.db)
	checkCount(server.db)
	var localDeck store.Deck
	if err := local.db.Take(&localDeck).Error; err != nil {
		t.Fatal(err)
	}
	f.localDeck = localDeck.PublicID
	// The test clock is fixed. A fresh key for the same account simulates the
	// next quota window without waiting a minute between measurements.
	f.request.Key = seedKey(t, server.keys, user.ID, []string{store.ScopeRead, store.ScopeWrite, store.ScopeReview}, nil).Plaintext
	result, _ = measured("establish progress cursor")
	if result.Pulled != 0 || result.Pushed != 0 || result.Conflicts != 0 {
		t.Fatalf("unexpected baseline reconciliation: %+v", result)
	}
	for i, id := range []string{ids[0], ids[count/2], ids[count-1]} {
		status, raw := doJSON(t, router, http.MethodPatch, "/api/v1/notes/"+id, key, fmt.Sprintf(`{"note_type":%q,"fields":{"front":"changed %d","back":"answer"}}`, nt.PublicID, i))
		if status != http.StatusOK {
			t.Fatalf("patch status=%d body=%s", status, raw)
		}
	}
	result, observed = measured("three remote changes")
	if result.Pulled != 3 || result.Pushed != 0 || result.Conflicts != 0 || observed.contentChanges != 3 || observed.snapshots != 0 || observed.packages != 0 || observed.fullProgress != 0 || observed.pushes != 0 || observed.downloadBytes > 16384 {
		t.Fatalf("unexpected incremental traffic: %+v %+v", result, observed)
	}
	for i, id := range []string{ids[0], ids[count/2], ids[count-1]} {
		var n store.Note
		if err := local.db.Where("external_ref = ?", "anki:engram-"+id).Take(&n).Error; err != nil {
			t.Fatal(err)
		}
		if got := noteField(t, local.db, n.PublicID, "front"); got != fmt.Sprintf("changed %d", i) {
			t.Fatalf("changed field: %q", got)
		}
	}
	for i, id := range []string{ids[0], ids[count/2], ids[count-1]} {
		var n store.Note
		if err := local.db.Where("external_ref = ?", "anki:engram-"+id).Take(&n).Error; err != nil {
			t.Fatal(err)
		}
		f.editLocalNote(t, n.PublicID, fmt.Sprintf("local change %d", i))
	}
	result, observed = measured("three local changes")
	if result.Pulled != 0 || result.Pushed != 3 || result.Conflicts != 0 || observed.contentChanges != 3 || observed.pushes != 1 || observed.snapshots != 0 || observed.packages != 0 || observed.fullProgress != 0 || observed.uploadBytes+observed.downloadBytes > 16384 {
		t.Fatalf("unexpected upload traffic: %+v %+v", result, observed)
	}
	for i, id := range []string{ids[0], ids[count/2], ids[count-1]} {
		if got := noteField(t, server.db, id, "front"); got != fmt.Sprintf("local change %d", i) {
			t.Fatalf("uploaded field: %q", got)
		}
	}
	var streamBefore, streamAfter store.SyncStream
	streamQuery := server.db.Where("deck_id = ? AND stream = ? AND user_id = 0", deck.ID, store.SyncStreamContent)
	if err := streamQuery.Take(&streamBefore).Error; err != nil {
		t.Fatal(err)
	}
	result, observed = measured("unchanged repeat")
	if result.Pulled != 0 || result.Pushed != 0 || result.Conflicts != 0 || observed.contentChanges != 0 || observed.pushes != 0 || observed.snapshots != 0 || observed.fullProgress != 0 {
		t.Fatalf("repeat wrote data: %+v %+v", result, observed)
	}
	if err := streamQuery.Take(&streamAfter).Error; err != nil || streamAfter.Seq != streamBefore.Seq {
		t.Fatalf("repeat advanced content stream from %d to %d: %v", streamBefore.Seq, streamAfter.Seq, err)
	}
	checkCount(local.db)
	checkCount(server.db)
}

func TestSQLiteConcurrentSyncRequests(t *testing.T) {
	f := newIncrementalFixture(t)
	ctx := context.Background()
	cfg, err := f.noteType.Config()
	if err != nil {
		t.Fatal(err)
	}
	payload := func(front string) json.RawMessage {
		raw, err := json.Marshal(syncNotePayload{NoteTypeID: f.noteType.PublicID, Fields: map[string]string{cfg.Fields[0].ID: front, cfg.Fields[1].ID: "answer"}, Tags: []string{}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	var original store.Note
	if err := f.server.db.Take(&original).Error; err != nil {
		t.Fatal(err)
	}
	before := pullSync(t, f.server.router(), f.deck.PublicID, f.key, store.SyncStreamContent, "")
	rollback := errors.New("intentional rollback")
	rolledBack := store.Note{PublicID: uuid.NewString(), DeckID: f.deck.ID, NoteTypeID: &f.noteType.ID}
	if err := f.server.db.Transaction(func(tx *gorm.DB) error {
		_, err := store.NewNoteStore(tx).CreateInTx(store.WithSyncChanges(ctx, store.SyncServerDeviceID), tx, &rolledBack, map[string]any{"front": "rollback", "back": "answer"})
		if err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("rollback error: %v", err)
	}
	if err := f.server.db.Unscoped().Where("public_id = ?", rolledBack.PublicID).Take(&store.Note{}).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("rolled back note: %v", err)
	}
	if page := pullSync(t, f.server.router(), f.deck.PublicID, f.key, store.SyncStreamContent, before.Cursor); len(page.Changes) != 0 {
		t.Fatalf("rollback emitted change: %+v", page)
	}

	const creates = 16
	const preexisting = 4
	var firstBatch []syncPushOperation
	for i := 0; i < preexisting; i++ {
		firstBatch = append(firstBatch, syncPushOperation{OperationID: uuid.NewString(), Entity: store.SyncEntityNote, EntityID: uuid.NewString(), Operation: store.SyncOpUpsert, Payload: payload(fmt.Sprintf("page seed %d", i))})
	}
	for _, result := range pushSync(t, f.server.router(), f.deck.PublicID, f.key, firstBatch).Results {
		if result.Status != "applied" {
			t.Fatalf("seed page: %+v", result)
		}
	}
	operations := make([]syncPushOperation, 0, creates*2+2)
	for i := 0; i < creates; i++ {
		op := syncPushOperation{OperationID: uuid.NewString(), Entity: store.SyncEntityNote, EntityID: uuid.NewString(), Operation: store.SyncOpUpsert, Payload: payload(fmt.Sprintf("parallel %d", i))}
		operations = append(operations, op, op)
	}
	for i := 0; i < 2; i++ {
		operations = append(operations, syncPushOperation{OperationID: uuid.NewString(), Entity: store.SyncEntityNote, EntityID: original.PublicID, Version: store.NoteRevision(&original, f.noteType), Operation: store.SyncOpUpsert, Payload: payload(fmt.Sprintf("racing edit %d", i))})
	}
	type outcome struct {
		status string
		err    error
	}
	outcomes := make(chan outcome, len(operations))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, op := range operations {
		wg.Add(1)
		go func(op syncPushOperation) {
			defer wg.Done()
			<-start
			body, err := json.Marshal(map[string]any{"stream": store.SyncStreamContent, "operations": []syncPushOperation{op}})
			if err != nil {
				outcomes <- outcome{err: err}
				return
			}
			req, err := http.NewRequest(http.MethodPost, f.srv.URL+"/api/v1/sync/decks/"+f.deck.PublicID+"/changes", bytes.NewReader(body))
			if err != nil {
				outcomes <- outcome{err: err}
				return
			}
			req.Header.Set("Authorization", "Bearer "+f.key)
			req.Header.Set("Content-Type", "application/json")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				outcomes <- outcome{err: err}
				return
			}
			defer res.Body.Close()
			var result syncPushResponse
			if err := json.NewDecoder(res.Body).Decode(&result); err != nil || res.StatusCode != http.StatusOK || len(result.Results) != 1 {
				outcomes <- outcome{err: fmt.Errorf("push HTTP %d response=%+v err=%v", res.StatusCode, result, err)}
				return
			}
			outcomes <- outcome{status: result.Results[0].Status}
		}(op)
	}
	// Begin paging before the concurrent requests are released. Small pages
	// expose gaps and duplicate delivery when the stream grows between reads.
	cursor := before.Cursor
	seen := map[string]bool{}
	pullPage := func() bool {
		t.Helper()
		path := fmt.Sprintf("/api/v1/sync/decks/%s/changes?stream=content&limit=3&cursor=%s", f.deck.PublicID, cursor)
		status, raw := doJSON(t, f.server.router(), http.MethodGet, path, f.key, "")
		var page syncPullResponse
		if err := json.Unmarshal(raw, &page); err != nil || status != http.StatusOK {
			t.Fatalf("page HTTP %d: %s %v", status, raw, err)
		}
		for _, change := range page.Changes {
			if seen[change.OperationID] {
				t.Fatalf("duplicate change %s", change.OperationID)
			}
			seen[change.OperationID] = true
		}
		cursor = page.Cursor
		return page.HasMore
	}
	if !pullPage() || len(seen) != 3 {
		close(start)
		wg.Wait()
		t.Fatal("expected a partial page before concurrent writes")
	}
	close(start)
	pullPage()
	wg.Wait()
	close(outcomes)
	statuses := map[string]int{}
	for result := range outcomes {
		if result.err != nil {
			t.Fatal(result.err)
		}
		statuses[result.status]++
	}
	if statuses["applied"] != creates+1 || statuses["duplicate"] != creates || statuses["conflict"] != 1 {
		t.Fatalf("concurrent results=%v", statuses)
	}
	for pullPage() {
	}
	if len(seen) != preexisting+creates+1 {
		t.Fatalf("paged updates=%d want=%d", len(seen), preexisting+creates+1)
	}
	result := f.mustSync(t)
	if result.Pulled != preexisting+creates+1 || result.Pushed != 0 || result.Conflicts != 0 {
		t.Fatalf("replica after concurrent writes: %+v", result)
	}
	for _, db := range []*gorm.DB{f.server.db, f.local.db} {
		for _, model := range []any{&store.Note{}, &store.Card{}} {
			var count int64
			if err := db.Model(model).Count(&count).Error; err != nil || count != preexisting+creates+1 {
				t.Fatalf("%T count=%d err=%v", model, count, err)
			}
		}
	}
	var changes []store.SyncChange
	if err := f.server.db.Where("deck_id = ? AND stream = ?", f.deck.ID, store.SyncStreamContent).Order("seq").Find(&changes).Error; err != nil {
		t.Fatal(err)
	}
	for i, change := range changes {
		if change.Seq != uint64(i+1) {
			t.Fatalf("sequence gap at %d: %d", i, change.Seq)
		}
	}
	if len(changes) != len(before.Changes)+preexisting+creates+1 {
		t.Fatalf("change count=%d", len(changes))
	}
	if result = f.mustSync(t); result.Pulled != 0 || result.Pushed != 0 || result.Conflicts != 0 {
		t.Fatalf("repeat sync=%+v", result)
	}
	t.Logf("%d concurrent HTTP requests: %v; %d unique changes, contiguous stream and both replicas converge", len(operations), statuses, len(seen))
}

func TestSQLiteRejectedSyncWriteRollsBackBusinessRows(t *testing.T) {
	f := newIncrementalFixture(t)
	cfg, err := f.noteType.Config()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(syncNotePayload{NoteTypeID: f.noteType.PublicID, Fields: map[string]string{cfg.Fields[0].ID: "rollback after note write", cfg.Fields[1].ID: "answer"}, Tags: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	op := syncPushOperation{OperationID: uuid.NewString(), Entity: store.SyncEntityNote, EntityID: uuid.NewString(), Operation: store.SyncOpUpsert, Payload: payload}
	router := f.server.router()
	before := pullSync(t, router, f.deck.PublicID, f.key, store.SyncStreamContent, "")
	// Fail the log insert after the business note and its card have been written.
	if err := f.server.db.Exec(`CREATE TRIGGER sync_test_fail_change BEFORE INSERT ON sync_changes BEGIN SELECT RAISE(ABORT, 'injected sync failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	result := pushSync(t, router, f.deck.PublicID, f.key, []syncPushOperation{op})
	if len(result.Results) != 1 || result.Results[0].Status != "rejected" {
		t.Fatalf("failed write result=%+v", result)
	}
	for _, model := range []any{&store.Note{}, &store.Card{}} {
		var count int64
		if err := f.server.db.Unscoped().Model(model).Count(&count).Error; err != nil || count != 1 {
			t.Fatalf("partial %T write: count=%d err=%v", model, count, err)
		}
	}
	if page := pullSync(t, router, f.deck.PublicID, f.key, store.SyncStreamContent, before.Cursor); len(page.Changes) != 0 {
		t.Fatalf("rejected write advanced stream: %+v", page)
	}
	if err := f.server.db.Exec("DROP TRIGGER sync_test_fail_change").Error; err != nil {
		t.Fatal(err)
	}
	result = pushSync(t, router, f.deck.PublicID, f.key, []syncPushOperation{op})
	if result.Results[0].Status != "applied" {
		t.Fatalf("retry result=%+v", result)
	}
	result = pushSync(t, router, f.deck.PublicID, f.key, []syncPushOperation{op})
	if result.Results[0].Status != "duplicate" {
		t.Fatalf("deduplicated retry result=%+v", result)
	}
	if page := pullSync(t, router, f.deck.PublicID, f.key, store.SyncStreamContent, before.Cursor); len(page.Changes) != 1 || page.Changes[0].EntityID != op.EntityID {
		t.Fatalf("retry change page=%+v", page)
	}
	if result := f.mustSync(t); result.Pulled != 1 || result.Conflicts != 0 {
		t.Fatalf("replica after retry=%+v", result)
	}
}
