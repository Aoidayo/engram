package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func migrateSyncStore(t *testing.T, db *gorm.DB) *SyncStore {
	t.Helper()
	if err := db.AutoMigrate(AllModels()...); err != nil {
		t.Fatalf("AutoMigrate sync models: %v", err)
	}
	return NewSyncStore(db)
}

func contentInput(deckID uint64, entityID, payload string) SyncChangeInput {
	return SyncChangeInput{
		DeckID: deckID, Stream: SyncStreamContent, Entity: SyncEntityNote, EntityID: entityID,
		Version: "v1", Op: SyncOpUpsert, PayloadJSON: payload,
		DeviceID: "key:" + uuid.NewString(), OperationID: uuid.NewString(),
	}
}

func progressInput(deckID, userID uint64, reviewID string) SyncChangeInput {
	return SyncChangeInput{
		DeckID: deckID, Stream: SyncStreamProgress, UserID: userID,
		Entity: SyncEntityReview, EntityID: reviewID, Version: "v1", Op: SyncOpUpsert,
		PayloadJSON: `{"rating":3}`, DeviceID: "key:" + uuid.NewString(), OperationID: uuid.NewString(),
	}
}

func streamSeq(t *testing.T, db *gorm.DB, deckID, userID uint64, stream string) uint64 {
	t.Helper()
	var row SyncStream
	if err := db.Where("deck_id = ? AND stream = ? AND user_id = ?", deckID, stream, userID).Take(&row).Error; err != nil {
		t.Fatalf("load stream (%d,%s,%d): %v", deckID, stream, userID, err)
	}
	return row.Seq
}

func TestSyncChangeAppendIdempotencyAndIsolation(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx := context.Background()
			store := migrateSyncStore(t, db)
			const deckA, deckB, userA, userB = uint64(11), uint64(12), uint64(21), uint64(22)

			firstInput := contentInput(deckA, "note-a", `{ "tags": ["a"], "fields": {"front": "q"} }`)
			first, duplicate, err := store.RecordChange(ctx, nil, firstInput)
			if err != nil || duplicate || first.Seq != 1 || first.PayloadJSON != `{"fields":{"front":"q"},"tags":["a"]}` {
				t.Fatalf("first change = %+v duplicate=%v err=%v", first, duplicate, err)
			}
			// JSON whitespace and key order do not turn an identical retry into a different operation.
			retry := firstInput
			retry.PayloadJSON = `{"tags":["a"],"fields":{"front":"q"}}`
			again, duplicate, err := store.RecordChange(ctx, nil, retry)
			if err != nil || !duplicate || again.ID != first.ID || again.Seq != first.Seq {
				t.Fatalf("retry = %+v duplicate=%v err=%v", again, duplicate, err)
			}
			var count int64
			db.Model(&SyncChange{}).Count(&count)
			if count != 1 || streamSeq(t, db, deckA, 0, SyncStreamContent) != 1 {
				t.Fatalf("duplicate advanced stream: count=%d seq=%d", count, streamSeq(t, db, deckA, 0, SyncStreamContent))
			}

			reused := firstInput
			reused.PayloadJSON = `{"fields":{"front":"changed"}}`
			if _, _, err := store.RecordChange(ctx, nil, reused); !errors.Is(err, ErrSyncOperationConflict) {
				t.Fatalf("reused operation error = %v", err)
			}
			otherDevice := firstInput
			otherDevice.DeviceID = "key:" + uuid.NewString()
			second, duplicate, err := store.RecordChange(ctx, nil, otherDevice)
			if err != nil || duplicate || second.Seq != 2 {
				t.Fatalf("same operation id on another device = %+v duplicate=%v err=%v", second, duplicate, err)
			}

			progressA, _, err := store.RecordChange(ctx, nil, progressInput(deckA, userA, "review-a"))
			if err != nil || progressA.Seq != 1 {
				t.Fatalf("user A progress = %+v err=%v", progressA, err)
			}
			progressB, _, err := store.RecordChange(ctx, nil, progressInput(deckA, userB, "review-b"))
			if err != nil || progressB.Seq != 1 {
				t.Fatalf("user B progress = %+v err=%v", progressB, err)
			}
			otherDeck, _, err := store.RecordChange(ctx, nil, contentInput(deckB, "note-b", `{"fields":{}}`))
			if err != nil || otherDeck.Seq != 1 {
				t.Fatalf("other deck = %+v err=%v", otherDeck, err)
			}
			if got := streamSeq(t, db, deckA, 0, SyncStreamContent); got != 2 {
				t.Fatalf("content stream = %d, want 2", got)
			}
			if got := streamSeq(t, db, deckA, userA, SyncStreamProgress); got != 1 {
				t.Fatalf("user A progress stream = %d, want 1", got)
			}
			if got := streamSeq(t, db, deckA, userB, SyncStreamProgress); got != 1 {
				t.Fatalf("user B progress stream = %d, want 1", got)
			}
			if got := streamSeq(t, db, deckB, 0, SyncStreamContent); got != 1 {
				t.Fatalf("other deck content stream = %d, want 1", got)
			}

			rollback := errors.New("rollback test")
			attempt := contentInput(deckA, "rolled-back", `{"fields":{}}`)
			err = db.Transaction(func(tx *gorm.DB) error {
				change, _, e := store.RecordChange(ctx, tx, attempt)
				if e != nil || change.Seq != 3 {
					t.Fatalf("rolled back change = %+v err=%v", change, e)
				}
				return rollback
			})
			if !errors.Is(err, rollback) {
				t.Fatalf("rollback transaction = %v", err)
			}
			afterRollback, _, err := store.RecordChange(ctx, nil, contentInput(deckA, "after-rollback", `{"fields":{}}`))
			if err != nil || afterRollback.Seq != 3 {
				t.Fatalf("sequence after rollback = %+v err=%v", afterRollback, err)
			}
			if err := db.Where("operation_id = ?", attempt.OperationID).Take(&SyncChange{}).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatalf("rolled back change persisted: %v", err)
			}
		})
	}
}

func TestSyncChangeValidation(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx := context.Background()
			store := migrateSyncStore(t, db)
			valid := contentInput(9, "note", `{"fields":{}}`)
			tombstone := valid
			tombstone.Op = SyncOpDelete
			tombstone.PayloadJSON = `{"deleted":true}`
			if _, _, err := store.RecordChange(ctx, nil, tombstone); err != nil {
				t.Fatalf("valid tombstone: %v", err)
			}

			cases := []struct {
				name string
				edit func(*SyncChangeInput)
			}{
				{"missing deck", func(in *SyncChangeInput) { in.DeckID = 0 }},
				{"unknown stream", func(in *SyncChangeInput) { in.Stream = "other" }},
				{"content owner", func(in *SyncChangeInput) { in.UserID = 1 }},
				{"progress without owner", func(in *SyncChangeInput) { in.Stream = SyncStreamProgress; in.Entity = SyncEntityReview; in.UserID = 0 }},
				{"wrong entity", func(in *SyncChangeInput) { in.Entity = SyncEntityReview }},
				{"missing entity", func(in *SyncChangeInput) { in.EntityID = " " }},
				{"long entity", func(in *SyncChangeInput) { in.EntityID = string(make([]byte, 129)) }},
				{"missing version", func(in *SyncChangeInput) { in.Version = "" }},
				{"unknown op", func(in *SyncChangeInput) { in.Op = "merge" }},
				{"progress delete", func(in *SyncChangeInput) {
					in.Stream = SyncStreamProgress
					in.UserID = 1
					in.Entity = SyncEntityReview
					in.Op = SyncOpDelete
					in.PayloadJSON = `{"deleted":true}`
				}},
				{"empty payload", func(in *SyncChangeInput) { in.PayloadJSON = "" }},
				{"array payload", func(in *SyncChangeInput) { in.PayloadJSON = "[]" }},
				{"invalid payload", func(in *SyncChangeInput) { in.PayloadJSON = "{" }},
				{"delete marker", func(in *SyncChangeInput) { in.Op = SyncOpDelete; in.PayloadJSON = `{"deleted":false}` }},
				{"delete extra field", func(in *SyncChangeInput) { in.Op = SyncOpDelete; in.PayloadJSON = `{"deleted":true,"x":1}` }},
				{"missing device", func(in *SyncChangeInput) { in.DeviceID = "" }},
				{"bad operation id", func(in *SyncChangeInput) { in.OperationID = "retry-1" }},
			}
			for _, tc := range cases {
				in := valid
				in.OperationID = uuid.NewString()
				tc.edit(&in)
				if _, _, err := store.RecordChange(ctx, nil, in); !errors.Is(err, ErrSyncInputInvalid) {
					t.Errorf("%s: error = %v, want ErrSyncInputInvalid", tc.name, err)
				}
			}
			progressTombstone := progressInput(9, 3, "review")
			progressTombstone.Op = SyncOpDelete
			progressTombstone.PayloadJSON = `{"deleted":true}`
			if _, _, err := store.RecordChange(ctx, nil, progressTombstone); !errors.Is(err, ErrSyncInputInvalid) {
				t.Fatalf("progress tombstone error = %v", err)
			}
			var count int64
			db.Model(&SyncChange{}).Count(&count)
			if count != 1 {
				t.Fatalf("invalid inputs wrote %d changes, want 1", count)
			}
		})
	}
}

func TestSyncChangesPaginationAndScope(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx := context.Background()
			store := migrateSyncStore(t, db)
			const deck, userA, userB = uint64(31), uint64(41), uint64(42)
			for i := 0; i < 5; i++ {
				if _, _, err := store.RecordChange(ctx, nil, contentInput(deck, "note-"+string(rune('a'+i)), `{"fields":{}}`)); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := store.RecordChange(ctx, nil, progressInput(deck, userA, "review-a")); err != nil {
				t.Fatal(err)
			}

			page, err := store.ChangesAfter(ctx, nil, deck, SyncStreamContent, 0, 0, 2)
			if err != nil || len(page.Changes) != 2 || page.NextSeq != 2 || page.Highwater != 5 || !page.HasMore {
				t.Fatalf("first page = %+v err=%v", page, err)
			}
			if page.Changes[0].Seq != 1 || page.Changes[1].Seq != 2 {
				t.Fatalf("page order = %d,%d", page.Changes[0].Seq, page.Changes[1].Seq)
			}
			page, err = store.ChangesAfter(ctx, nil, deck, SyncStreamContent, 0, 2, 10)
			if err != nil || len(page.Changes) != 3 || page.NextSeq != 5 || page.Highwater != 5 || page.HasMore {
				t.Fatalf("second page = %+v err=%v", page, err)
			}
			if page.Changes[0].Seq != 3 || page.Changes[2].Seq != 5 {
				t.Fatalf("second page order = %d..%d", page.Changes[0].Seq, page.Changes[2].Seq)
			}
			page, err = store.ChangesAfter(ctx, nil, deck, SyncStreamContent, 0, 5, 10)
			if err != nil || len(page.Changes) != 0 || page.NextSeq != 5 || page.Highwater != 5 || page.HasMore {
				t.Fatalf("caught-up page = %+v err=%v", page, err)
			}
			if _, err := store.ChangesAfter(ctx, nil, deck, SyncStreamContent, 0, 6, 10); !errors.Is(err, ErrSyncCursorInvalid) {
				t.Fatalf("future content cursor error = %v", err)
			}

			progressA, err := store.ChangesAfter(ctx, nil, deck, SyncStreamProgress, userA, 0, 10)
			if err != nil || len(progressA.Changes) != 1 || progressA.Changes[0].Entity != SyncEntityReview || progressA.Highwater != 1 {
				t.Fatalf("user A progress page = %+v err=%v", progressA, err)
			}
			progressB, err := store.ChangesAfter(ctx, nil, deck, SyncStreamProgress, userB, 0, 10)
			if err != nil || len(progressB.Changes) != 0 || progressB.Highwater != 0 || progressB.NextSeq != 0 {
				t.Fatalf("user B progress page = %+v err=%v", progressB, err)
			}
			if _, err := store.ChangesAfter(ctx, nil, deck, SyncStreamProgress, userB, 1, 10); !errors.Is(err, ErrSyncCursorInvalid) {
				t.Fatalf("user B future cursor error = %v", err)
			}
			if _, err := store.ChangesAfter(ctx, nil, deck, SyncStreamContent, 1, 0, 10); !errors.Is(err, ErrSyncInputInvalid) {
				t.Fatalf("content stream with user error = %v", err)
			}
			if _, err := store.ChangesAfter(ctx, nil, 0, SyncStreamContent, 0, 0, 10); !errors.Is(err, ErrSyncInputInvalid) {
				t.Fatalf("missing deck error = %v", err)
			}
		})
	}
}

func TestSyncAcknowledgeMonotonicAndSeparateStates(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx := context.Background()
			store := migrateSyncStore(t, db)
			const deck, user = uint64(51), uint64(61)
			for i := 0; i < 3; i++ {
				if _, _, err := store.RecordChange(ctx, nil, contentInput(deck, "note-"+string(rune('a'+i)), `{"fields":{}}`)); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := store.RecordChange(ctx, nil, progressInput(deck, user, "review")); err != nil {
				t.Fatal(err)
			}
			t1 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			state, err := store.Acknowledge(ctx, nil, SyncAck{UserID: 0, DeviceID: "key:device-a", DeckID: deck, Stream: SyncStreamContent, Seq: 2, At: t1})
			if err != nil || state.AckSeq != 2 || state.LastSuccessAt == nil || !state.LastSuccessAt.Equal(t1) {
				t.Fatalf("first ack = %+v err=%v", state, err)
			}
			t2 := t1.Add(time.Minute)
			state, err = store.Acknowledge(ctx, nil, SyncAck{UserID: 0, DeviceID: "key:device-a", DeckID: deck, Stream: SyncStreamContent, Seq: 1, At: t2})
			if err != nil || state.AckSeq != 2 || !state.LastSuccessAt.Equal(t2) {
				t.Fatalf("lower repeated ack = %+v err=%v", state, err)
			}
			t3 := t2.Add(time.Minute)
			state, err = store.Acknowledge(ctx, nil, SyncAck{UserID: 0, DeviceID: "key:device-a", DeckID: deck, Stream: SyncStreamContent, Seq: 3, At: t3})
			if err != nil || state.AckSeq != 3 || !state.LastSuccessAt.Equal(t3) {
				t.Fatalf("forward ack = %+v err=%v", state, err)
			}
			if _, err := store.Acknowledge(ctx, nil, SyncAck{UserID: 0, DeviceID: "key:device-a", DeckID: deck, Stream: SyncStreamContent, Seq: 4, At: t3}); !errors.Is(err, ErrSyncCursorInvalid) {
				t.Fatalf("future ack error = %v", err)
			}
			var saved SyncState
			if err := db.Where("user_id = 0 AND device_id = ? AND deck_id = ? AND stream = ?", "key:device-a", deck, SyncStreamContent).Take(&saved).Error; err != nil || saved.AckSeq != 3 {
				t.Fatalf("persisted ack = %+v err=%v", saved, err)
			}

			progress, err := store.Acknowledge(ctx, nil, SyncAck{UserID: user, DeviceID: "key:device-a", DeckID: deck, Stream: SyncStreamProgress, Seq: 1, At: t1})
			if err != nil || progress.AckSeq != 1 {
				t.Fatalf("progress ack = %+v err=%v", progress, err)
			}
			otherDevice, err := store.Acknowledge(ctx, nil, SyncAck{UserID: 0, DeviceID: "key:device-b", DeckID: deck, Stream: SyncStreamContent, Seq: 1, At: t1})
			if err != nil || otherDevice.AckSeq != 1 {
				t.Fatalf("other device ack = %+v err=%v", otherDevice, err)
			}
			empty, err := store.Acknowledge(ctx, nil, SyncAck{UserID: 0, DeviceID: "key:device-a", DeckID: 52, Stream: SyncStreamContent, Seq: 0, At: t1})
			if err != nil || empty.AckSeq != 0 {
				t.Fatalf("empty stream zero ack = %+v err=%v", empty, err)
			}
			if _, err := store.Acknowledge(ctx, nil, SyncAck{UserID: 0, DeviceID: "key:device-a", DeckID: 52, Stream: SyncStreamContent, Seq: 1, At: t1}); !errors.Is(err, ErrSyncCursorInvalid) {
				t.Fatalf("empty stream future ack error = %v", err)
			}
			if _, err := store.Acknowledge(ctx, nil, SyncAck{UserID: 1, DeviceID: "key:device-a", DeckID: deck, Stream: SyncStreamContent, Seq: 1, At: t1}); !errors.Is(err, ErrSyncInputInvalid) {
				t.Fatalf("wrong owner ack error = %v", err)
			}
			if _, err := store.Acknowledge(ctx, nil, SyncAck{UserID: 0, DeviceID: " ", DeckID: deck, Stream: SyncStreamContent, Seq: 1, At: t1}); !errors.Is(err, ErrSyncInputInvalid) {
				t.Fatalf("missing device ack error = %v", err)
			}
		})
	}
}

func TestSyncConcurrentCommitAndRollback(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			if driver == "sqlite" {
				connection, err := db.DB()
				if err != nil {
					t.Fatal(err)
				}
				connection.SetMaxOpenConns(1)
			}
			ss := migrateSyncStore(t, db)
			ctx := context.Background()
			const deck = uint64(72)
			const writers = 16
			rollback := errors.New("rollback sample")
			var wg sync.WaitGroup
			errs := make(chan error, writers)
			for i := 0; i < writers; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					err := db.Transaction(func(tx *gorm.DB) error {
						_, _, err := ss.RecordChange(ctx, tx, contentInput(deck, fmt.Sprintf("note-%d", i), `{"fields":{}}`))
						if err != nil {
							return err
						}
						if i%4 == 0 {
							return rollback
						}
						return nil
					})
					if err != nil && !errors.Is(err, rollback) {
						errs <- err
					}
				}(i)
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				t.Error(err)
			}
			page, err := ss.ChangesAfter(ctx, nil, deck, SyncStreamContent, 0, 0, 100)
			if err != nil || len(page.Changes) != 12 || page.Highwater != 12 {
				t.Fatalf("committed stream: %+v %v", page, err)
			}
			for i, change := range page.Changes {
				if change.Seq != uint64(i+1) {
					t.Fatalf("sequence gap at %d", i)
				}
			}
		})
	}
}

func TestSyncLargeStreamThreeChanges(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ss := migrateSyncStore(t, db)
			ctx := context.Background()
			const deck = uint64(83)
			const count = 100000
			// Seed a committed historical stream without running an import of 100,000 cards.
			// The measured operation uses the real writer, cursor query and JSON encoding.
			rows := make([]SyncChange, count)
			now := time.Now().UTC()
			for i := range rows {
				rows[i] = SyncChange{DeckID: deck, Stream: SyncStreamContent, Seq: uint64(i + 1), Entity: SyncEntityNote, EntityID: fmt.Sprintf("note-%d", i), Version: "v1", Op: SyncOpUpsert, PayloadJSON: `{"fields":{"front":"sample","back":"answer"}}`, DeviceID: "scale-test", OperationID: uuid.NewString(), CreatedAt: now}
			}
			if err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.CreateInBatches(rows, 50).Error; err != nil {
					return err
				}
				return tx.Create(&SyncStream{DeckID: deck, Stream: SyncStreamContent, Seq: count, UpdatedAt: now}).Error
			}); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 3; i++ {
				if _, _, err := ss.RecordChange(ctx, nil, contentInput(deck, fmt.Sprintf("note-%d", i), `{"fields":{"front":"changed"}}`)); err != nil {
					t.Fatal(err)
				}
			}
			started := time.Now()
			page, err := ss.ChangesAfter(ctx, nil, deck, SyncStreamContent, 0, count, 100)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(page)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Changes) != 3 || page.HasMore || page.NextSeq != count+3 {
				t.Fatalf("incremental page: %+v", page)
			}
			t.Logf("historical changes=%d returned=%d encoded_bytes=%d elapsed=%s", count, len(page.Changes), len(raw), time.Since(started))
		})
	}
}

func TestSyncMediaAliasesCommitAndRollbackTogether(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ss := migrateSyncStore(t, db)
			ctx := WithSyncChanges(context.Background(), SyncServerDeviceID)
			const deck = uint64(94)
			first, second := strings.Repeat("a", 64), strings.Repeat("b", 64)
			names := NewMediaNameStore(db)
			if err := names.Upsert(ctx, deck, "alias.png", first); err != nil {
				t.Fatal(err)
			}
			if err := names.Upsert(ctx, deck, "alias.png", first); err != nil {
				t.Fatal(err)
			}
			sentinel := errors.New("rollback media alias")
			if err := db.Transaction(func(tx *gorm.DB) error {
				if err := NewMediaNameStore(tx).Upsert(ctx, deck, "alias.png", second); err != nil {
					return err
				}
				return sentinel
			}); !errors.Is(err, sentinel) {
				t.Fatal(err)
			}
			row, err := names.ByName(ctx, deck, "alias.png")
			if err != nil || row.Sha256 != first {
				t.Fatalf("rolled back name: %+v %v", row, err)
			}
			if err := names.RegisterSyncAlias(ctx, deck, "alias.png", second); !errors.Is(err, ErrMediaNameConflict) {
				t.Fatalf("alias overwritten: %v", err)
			}
			page, err := ss.ChangesAfter(ctx, nil, deck, SyncStreamContent, 0, 0, 100)
			if err != nil || len(page.Changes) != 1 || page.Changes[0].Entity != SyncEntityMedia {
				t.Fatalf("media stream: %+v %v", page, err)
			}
			if err := names.Upsert(ctx, deck, "alias.png", second); err != nil {
				t.Fatal(err)
			}
			page, err = ss.ChangesAfter(ctx, nil, deck, SyncStreamContent, 0, 1, 100)
			if err != nil || len(page.Changes) != 1 || page.Changes[0].Seq != 2 {
				t.Fatalf("updated alias stream: %+v %v", page, err)
			}
		})
	}
}
