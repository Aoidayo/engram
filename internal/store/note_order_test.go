package store

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/pgtest"
)

func TestCustomNoteOrderKeepsSiblingCardsTogether(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deck, notes := setupMarkdownNotes(t, db)
			create := func(kind, front string) (*Note, []Card) {
				t.Helper()
				note := noteOfKind(t, db, deck, kind)
				cards, err := notes.Create(ctx, note, map[string]any{"front": front, "back": "Answer"})
				if err != nil {
					t.Fatal(err)
				}
				return note, cards
			}
			second, card := create("basic", "Second")
			first, siblings := create("basic_both", "First")
			if len(siblings) != 2 || len(card) != 1 {
				t.Fatalf("expected two and one cards, got %d and %d", len(siblings), len(card))
			}
			before, err := notes.ByID(ctx, first.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := notes.MoveInDeck(ctx, deck, first.PublicID, second.PublicID, false); err != nil {
				t.Fatal(err)
			}
			after, err := notes.ByID(ctx, first.ID)
			if err != nil || after.FieldsJSON != before.FieldsJSON || !after.UpdatedAt.Equal(before.UpdatedAt) {
				t.Fatalf("move changed note content metadata: %v", err)
			}
			store := NewCardStore(db)
			got, count, err := store.ListByDeck(ctx, deck, CardListOptions{Sort: CardListSortCustom})
			if err != nil || count != 3 {
				t.Fatalf("list custom preview got %d cards: %v", count, err)
			}
			var ids []uint64
			for _, c := range got {
				ids = append(ids, c.ID)
			}
			if want := []uint64{siblings[0].ID, siblings[1].ID, card[0].ID}; !reflect.DeepEqual(ids, want) {
				t.Fatalf("preview order is %v, want %v", ids, want)
			}
			for _, tc := range []struct {
				at      int
				forward bool
				want    int64
			}{
				{1, true, 3}, {2, true, 3}, {2, false, 0}, {3, false, 1}, {3, true, 0}, {4, false, 0},
			} {
				step, err := store.NoteStepPosition(ctx, deck, CardListSortCustom, tc.at, tc.forward)
				if err != nil || step != tc.want {
					t.Errorf("step from %d forward=%t = %d, %v; want %d", tc.at, tc.forward, step, err, tc.want)
				}
			}
		})
	}
}

func TestCustomNoteOrderAppendsUnrankedOldestFirst(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deck, notes := setupMarkdownNotes(t, db)
			base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
			cardForNote := make(map[uint64]uint64)
			create := func(createdAt time.Time) *Note {
				t.Helper()
				note := noteOfKind(t, db, deck, "basic")
				note.CreatedAt = createdAt
				cards, err := notes.Create(ctx, note, map[string]any{"front": "Question", "back": "Answer"})
				if err != nil || len(cards) != 1 {
					t.Fatalf("create note returned %d cards: %v", len(cards), err)
				}
				cardForNote[note.ID] = cards[0].ID
				return note
			}
			assertNotes := func(sort string, want ...*Note) {
				t.Helper()
				got, total, err := notes.List(ctx, NoteListOptions{DeckID: deck, Sort: sort})
				if err != nil || total != int64(len(want)) || len(got) != len(want) {
					t.Fatalf("list %q returned %d/%d notes: %v; want %d", sort, len(got), total, err, len(want))
				}
				for i, note := range want {
					if got[i].ID != note.ID {
						t.Errorf("list %q at %d = %d, want %d", sort, i, got[i].ID, note.ID)
					}
				}
			}

			later := create(base.Add(time.Hour))
			oldest := create(base)
			tied := create(base)
			assertNotes(NoteListSortCustom, oldest, tied, later)
			if err := notes.MoveInDeck(ctx, deck, later.PublicID, oldest.PublicID, false); err != nil {
				t.Fatal(err)
			}
			next := create(base.Add(2 * time.Hour))
			newest := create(base.Add(3 * time.Hour))
			want := []*Note{later, oldest, tied, next, newest}
			assertNotes(NoteListSortCustom, want...)
			assertNotes("", newest, next, later, tied, oldest)

			cards, total, err := NewCardStore(db).ListByDeck(ctx, deck, CardListOptions{Sort: CardListSortCustom})
			if err != nil || total != int64(len(want)) || len(cards) != len(want) {
				t.Fatalf("custom preview returned %d/%d cards: %v; want %d", len(cards), total, err, len(want))
			}
			for i, note := range want {
				if cards[i].ID != cardForNote[note.ID] {
					t.Errorf("custom preview at %d = %d, want %d", i, cards[i].ID, cardForNote[note.ID])
				}
			}
		})
	}
}

func TestDeckDeletionWaitsForOrderLockBeforeDeletingNotes(t *testing.T) {
	db, ok := pgtest.Open(t)
	if !ok {
		t.Skip("the row-lock ordering case requires PostgreSQL")
	}
	_, deck, _ := setupMarkdownNotes(t, db)
	locker := db.Begin()
	if locker.Error != nil {
		t.Fatal(locker.Error)
	}
	defer locker.Rollback()
	if err := locker.Exec("UPDATE decks SET name = name WHERE id = ?", deck).Error; err != nil {
		t.Fatal(err)
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout = '100ms'").Error; err != nil {
			return err
		}
		return deleteDeckTx(tx, deck)
	})
	if err == nil || !strings.Contains(err.Error(), "lock deck for write") || !strings.Contains(err.Error(), "55P03") {
		t.Fatalf("delete should wait for the deck lock before starting its cascade, got %v", err)
	}
}

func TestPositionedNoteRollsBackWhenTargetDisappears(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deck, notes := setupMarkdownNotes(t, db)
			target := noteOfKind(t, db, deck, "basic")
			fields := map[string]any{"front": "Question", "back": "Answer"}
			if _, err := notes.Create(ctx, target, fields); err != nil {
				t.Fatal(err)
			}
			if err := db.WithContext(ctx).Delete(target).Error; err != nil {
				t.Fatal(err)
			}
			note := noteOfKind(t, db, deck, "basic")
			err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				return notes.CreatePositionedInTx(ctx, tx, note, fields, target.PublicID, false)
			})
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatalf("insert relative to a deleted target returned %v, want not found", err)
			}
			if _, err := notes.ByPublicID(ctx, note.PublicID); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatalf("positioned insert was not rolled back: %v", err)
			}
			if _, count, err := NewCardStore(db).ListByDeck(ctx, deck, CardListOptions{Sort: CardListSortCustom}); err != nil || count != 0 {
				t.Fatalf("rollback left a visible card: count=%d, error=%v", count, err)
			}
		})
	}
}
