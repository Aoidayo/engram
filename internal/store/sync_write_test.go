package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"
)

func resetSyncChanges(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []any{&SyncChange{}, &SyncStream{}, &SyncState{}, &SyncConflict{}} {
		if err := db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error; err != nil {
			t.Fatalf("clear %T: %v", table, err)
		}
	}
}

func loadChanges(t *testing.T, db *gorm.DB, deckID, userID uint64, stream string) []SyncChange {
	t.Helper()
	var rows []SyncChange
	if err := db.Where("deck_id = ? AND user_id = ? AND stream = ?", deckID, userID, stream).
		Order("seq ASC").Find(&rows).Error; err != nil {
		t.Fatalf("load sync changes: %v", err)
	}
	return rows
}

func TestSyncWritesCoverNoteCreateUpdateTagsAndDeletes(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			if err := db.AutoMigrate(AllModels()...); err != nil {
				t.Fatalf("AutoMigrate() error = %v", err)
			}
			owner := seedUsers(t, db, "sync_note_owner")[0]
			deckID := seedDeck(t, db, owner)
			nt := seedNoteType(t, db, deckID, "Basic")
			resetSyncChanges(t, db)
			ns := NewNoteStore(db)
			base := context.Background()
			syncCtx := WithSyncChanges(base, "api-key:test-device")

			// Local replica writes do not opt in and must not pollute central streams.
			local := Note{DeckID: deckID, NoteTypeID: &nt.ID, TagsJSON: `[]`}
			if _, err := ns.Create(base, &local, map[string]any{"Front": "local", "Back": "only"}); err != nil {
				t.Fatalf("local create: %v", err)
			}
			if rows := loadChanges(t, db, deckID, 0, SyncStreamContent); len(rows) != 0 {
				t.Fatalf("local write recorded central changes: %+v", rows)
			}

			n := Note{DeckID: deckID, NoteTypeID: &nt.ID, TagsJSON: `["one"]`}
			if _, err := ns.Create(syncCtx, &n, map[string]any{"Front": "question", "Back": "answer"}); err != nil {
				t.Fatalf("create note: %v", err)
			}
			rows := loadChanges(t, db, deckID, 0, SyncStreamContent)
			if len(rows) != 1 || rows[0].Seq != 1 || rows[0].Entity != SyncEntityNote ||
				rows[0].EntityID != n.PublicID || rows[0].Op != SyncOpUpsert ||
				rows[0].DeviceID != "api-key:test-device" || rows[0].OperationID == "" {
				t.Fatalf("create change = %+v", rows)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(rows[0].PayloadJSON), &payload); err != nil {
				t.Fatalf("decode create payload: %v", err)
			}
			fields := payload["fields"].(map[string]any)
			if payload["note_type_id"] != nt.PublicID || fields["f-front"] != "question" ||
				fields["f-back"] != "answer" {
				t.Fatalf("create payload = %v", payload)
			}
			createVersion := rows[0].Version

			update := n
			if _, err := ns.Update(syncCtx, &update, map[string]any{"Front": "changed", "Back": "answer"}); err != nil {
				t.Fatalf("update note: %v", err)
			}
			if _, err := ns.AddTags(syncCtx, []uint64{n.ID}, []string{"two"}, false); err != nil {
				t.Fatalf("add tag: %v", err)
			}
			rows = loadChanges(t, db, deckID, 0, SyncStreamContent)
			if len(rows) != 3 {
				t.Fatalf("write changes = %d, want 3", len(rows))
			}
			if rows[1].Version == createVersion || rows[2].Version == rows[1].Version {
				t.Fatalf("versions did not change: %q %q %q", createVersion, rows[1].Version, rows[2].Version)
			}
			if err := json.Unmarshal([]byte(rows[2].PayloadJSON), &payload); err != nil {
				t.Fatalf("decode tag payload: %v", err)
			}
			if tags := payload["tags"].([]any); len(tags) != 2 || tags[1] != "two" {
				t.Fatalf("tag payload = %v", payload)
			}

			if err := ns.Delete(syncCtx, n.ID); err != nil {
				t.Fatalf("delete note: %v", err)
			}
			if err := ns.Delete(syncCtx, n.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatalf("second delete error = %v", err)
			}
			rows = loadChanges(t, db, deckID, 0, SyncStreamContent)
			if len(rows) != 4 || rows[3].Op != SyncOpDelete || rows[3].PayloadJSON != `{"deleted":true}` {
				t.Fatalf("delete change = %+v", rows)
			}

			// A rolled-back business write must remove both the entity and its change
			// without reserving a sequence number.
			boom := errors.New("rollback")
			rolled := Note{DeckID: deckID, NoteTypeID: &nt.ID, TagsJSON: `[]`}
			err := db.Transaction(func(tx *gorm.DB) error {
				if _, err := ns.CreateInTx(syncCtx, tx, &rolled, map[string]any{"Front": "rollback", "Back": "x"}); err != nil {
					return err
				}
				return boom
			})
			if !errors.Is(err, boom) {
				t.Fatalf("rollback transaction = %v", err)
			}
			if got := streamSeq(t, db, deckID, 0, SyncStreamContent); got != 4 {
				t.Fatalf("stream after rollback = %d, want 4", got)
			}

			bulkA := Note{DeckID: deckID, NoteTypeID: &nt.ID, TagsJSON: `[]`}
			bulkB := Note{DeckID: deckID, NoteTypeID: &nt.ID, TagsJSON: `[]`}
			if _, err := ns.Create(base, &bulkA, map[string]any{"Front": "a", "Back": "a"}); err != nil {
				t.Fatalf("create bulk A: %v", err)
			}
			if _, err := ns.Create(base, &bulkB, map[string]any{"Front": "b", "Back": "b"}); err != nil {
				t.Fatalf("create bulk B: %v", err)
			}
			affected, err := ns.DeleteMany(syncCtx, []uint64{bulkA.ID, bulkB.ID}, false)
			if err != nil || affected != 2 {
				t.Fatalf("DeleteMany() affected=%d err=%v", affected, err)
			}
			rows = loadChanges(t, db, deckID, 0, SyncStreamContent)
			if len(rows) != 6 || rows[4].Op != SyncOpDelete || rows[5].Op != SyncOpDelete ||
				rows[4].DeviceID != "api-key:test-device" || rows[4].OperationID == rows[5].OperationID {
				t.Fatalf("bulk delete changes = %+v", rows[4:])
			}

			// A dry-run bulk action writes no rows and appends no change.
			if _, err := ns.DeleteMany(syncCtx, []uint64{local.ID}, true); err != nil {
				t.Fatalf("dry-run DeleteMany: %v", err)
			}
			if got := streamSeq(t, db, deckID, 0, SyncStreamContent); got != 6 {
				t.Fatalf("dry-run advanced stream to %d", got)
			}
		})
	}
}

func TestSyncWritesCoverNoteTypesAndTypeChanges(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			if err := db.AutoMigrate(AllModels()...); err != nil {
				t.Fatalf("AutoMigrate() error = %v", err)
			}
			owner := seedUsers(t, db, "sync_type_owner")[0]
			deckID := seedDeck(t, db, owner)
			resetSyncChanges(t, db)
			types := NewNoteTypeStore(db)
			notes := NewNoteStore(db)
			base := context.Background()
			syncCtx := WithSyncChanges(base, SyncServerDeviceID)

			cfg := noteTypeConfig("Card 1")
			source := NoteType{DeckID: deckID, Name: "Source"}
			if err := types.Create(syncCtx, &source, cfg); err != nil {
				t.Fatalf("create source type: %v", err)
			}
			rows := loadChanges(t, db, deckID, 0, SyncStreamContent)
			if len(rows) != 1 || rows[0].Entity != SyncEntityNoteType ||
				rows[0].EntityID != source.PublicID || rows[0].Version != "0" {
				t.Fatalf("note type create = %+v", rows)
			}

			stored, err := types.ByID(base, source.ID)
			if err != nil {
				t.Fatalf("reload source type: %v", err)
			}
			updated := *stored
			updated.Name = "Updated"
			cfg.CSS = ".card { color: red; }"
			if _, err := types.Update(syncCtx, &updated, cfg, NoteTypeUpdateOptions{ExpectedVersion: 0}); err != nil {
				t.Fatalf("update type: %v", err)
			}
			rows = loadChanges(t, db, deckID, 0, SyncStreamContent)
			if len(rows) != 2 || rows[1].Version != "1" {
				t.Fatalf("note type update = %+v", rows)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(rows[1].PayloadJSON), &payload); err != nil {
				t.Fatalf("decode type payload: %v", err)
			}
			if payload["name"] != "Updated" || payload["config"] == nil {
				t.Fatalf("note type payload = %v", payload)
			}

			// Dry run rolls back its provisional change and preserves the stream.
			dry := *stored
			dry.Name = "Dry"
			dryCfg := noteTypeConfig("Card 1")
			dryCfg.CSS = ".card { color: blue; }"
			if _, err := types.Update(syncCtx, &dry, dryCfg, NoteTypeUpdateOptions{ExpectedVersion: 1, DryRun: true}); err != nil {
				t.Fatalf("dry-run type update: %v", err)
			}
			if got := streamSeq(t, db, deckID, 0, SyncStreamContent); got != 2 {
				t.Fatalf("dry-run advanced type stream to %d", got)
			}

			target := NoteType{DeckID: deckID, Name: "Target"}
			if err := types.Create(syncCtx, &target, noteTypeConfig("Card 1")); err != nil {
				t.Fatalf("create target type: %v", err)
			}
			created := Note{DeckID: deckID, NoteTypeID: &source.ID, TagsJSON: `[]`}
			if _, err := notes.Create(base, &created, map[string]any{"Front": "move me", "Back": "answer"}); err != nil {
				t.Fatalf("create note for type move: %v", err)
			}
			moved, err := notes.ChangeNoteType(syncCtx, deckID, source.ID, target.ID, NoteTypeChangeOptions{})
			if err != nil || moved.NotesMoved != 1 {
				t.Fatalf("ChangeNoteType() moved=%+v err=%v", moved, err)
			}
			rows = loadChanges(t, db, deckID, 0, SyncStreamContent)
			if len(rows) != 4 || rows[3].Entity != SyncEntityNote || rows[3].EntityID != created.PublicID {
				t.Fatalf("type change log = %+v", rows)
			}
			if err := json.Unmarshal([]byte(rows[3].PayloadJSON), &payload); err != nil {
				t.Fatalf("decode moved note payload: %v", err)
			}
			if payload["note_type_id"] != target.PublicID {
				t.Fatalf("moved note type = %v, want %s", payload["note_type_id"], target.PublicID)
			}

			if _, err := types.Delete(syncCtx, source.ID, NoteTypeDeleteOptions{}); err != nil {
				t.Fatalf("delete empty source type: %v", err)
			}
			rows = loadChanges(t, db, deckID, 0, SyncStreamContent)
			if len(rows) != 5 || rows[4].Entity != SyncEntityNoteType || rows[4].Op != SyncOpDelete ||
				rows[4].EntityID != source.PublicID {
				t.Fatalf("type delete log = %+v", rows[4:])
			}
		})
	}
}

func TestSyncWritesCoverReviewSubmitAndUndo(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			if err := db.AutoMigrate(AllModels()...); err != nil {
				t.Fatalf("AutoMigrate() error = %v", err)
			}
			owner := seedUsers(t, db, "sync_review_owner")[0]
			deckID := seedDeck(t, db, owner)
			nt := seedNoteType(t, db, deckID, "Basic")
			n := Note{DeckID: deckID, NoteTypeID: &nt.ID, TagsJSON: `[]`}
			cards, err := NewNoteStore(db).Create(context.Background(), &n, map[string]any{"Front": "q", "Back": "a"})
			if err != nil || len(cards) != 1 {
				t.Fatalf("seed note cards=%d err=%v", len(cards), err)
			}
			resetSyncChanges(t, db)
			syncCtx := WithSyncChanges(context.Background(), "api-key:review-device")
			review := Review{
				CardID: cards[0].ID, UserID: owner, Rating: 3, GradeSource: "self",
				ReviewedAt: time.Date(2026, 12, 20, 2, 0, 0, 0, time.UTC),
				ReviewDay:  "2026-12-20", StateBefore: 0,
			}

			err = db.WithContext(syncCtx).Transaction(func(tx *gorm.DB) error {
				if err := tx.Create(&review).Error; err != nil {
					return err
				}
				return RecordReviewChange(syncCtx, tx, &review)
			})
			if err != nil {
				t.Fatalf("record review submit: %v", err)
			}
			err = db.WithContext(syncCtx).Transaction(func(tx *gorm.DB) error {
				if err := tx.Delete(&Review{}, review.ID).Error; err != nil {
					return err
				}
				return RecordReviewUndo(syncCtx, tx, &review)
			})
			if err != nil {
				t.Fatalf("record review undo: %v", err)
			}
			rows := loadChanges(t, db, deckID, owner, SyncStreamProgress)
			if len(rows) != 2 || rows[0].Seq != 1 || rows[1].Seq != 2 ||
				rows[0].Entity != SyncEntityReview || rows[0].EntityID != review.PublicID ||
				rows[0].Op != SyncOpUpsert || rows[1].Op != SyncOpUpsert {
				t.Fatalf("review progress changes = %+v", rows)
			}
			var submit, undo map[string]any
			if err := json.Unmarshal([]byte(rows[0].PayloadJSON), &submit); err != nil {
				t.Fatalf("decode submit payload: %v", err)
			}
			if err := json.Unmarshal([]byte(rows[1].PayloadJSON), &undo); err != nil {
				t.Fatalf("decode undo payload: %v", err)
			}
			if submit["action"] != "submit" || submit["card_id"] != cards[0].PublicID ||
				undo["action"] != "undo" || undo["review_id"] != review.PublicID {
				t.Fatalf("review payloads submit=%v undo=%v", submit, undo)
			}

			// Reviews imported without opting in remain invisible to central streams.
			other := Review{
				CardID: cards[0].ID, UserID: owner, Rating: 3, GradeSource: "self",
				ReviewedAt: time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC),
				ReviewDay:  "2026-12-21", StateBefore: 0,
			}
			if err := db.Create(&other).Error; err != nil {
				t.Fatalf("create local review: %v", err)
			}
			if err := RecordReviewChange(context.Background(), db, &other); err != nil {
				t.Fatalf("disabled RecordReviewChange: %v", err)
			}
			if got := streamSeq(t, db, deckID, owner, SyncStreamProgress); got != 2 {
				t.Fatalf("disabled review advanced stream to %d", got)
			}
		})
	}
}
