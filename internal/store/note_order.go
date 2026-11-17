package store

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"
)

const NoteListSortCustom = "custom"

const noteCreatedOrder = "notes.created_at DESC, notes.id DESC"

// Unpositioned notes follow saved ranks. Oldest-first ordering makes each new note join the tail without a backfill.
// Keep the existing tie-breaker for equal saved ranks, such as when an old note is restored.
const noteCustomOrder = "CASE WHEN notes.custom_position IS NULL THEN 1 ELSE 0 END ASC, notes.custom_position ASC, " +
	"CASE WHEN notes.custom_position IS NULL THEN notes.created_at END ASC, " +
	"CASE WHEN notes.custom_position IS NULL THEN notes.id END ASC, " + noteCreatedOrder

type notePosition struct {
	ID             uint64
	PublicID       string
	CustomPosition *int64
}

// MoveInDeck moves a visible note before or after another visible note in the same deck.
// The deck lock orders concurrent moves before either request reads the old order.
func (s *NoteStore) MoveInDeck(ctx context.Context, deckID uint64, noteID, targetID string, after bool) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		locked, err := lockDeckForWrite(tx, deckID)
		if err != nil {
			return err
		}
		if !locked {
			return gorm.ErrRecordNotFound
		}

		var positions []notePosition
		if err := tx.Model(&Note{}).Select("id", "public_id", "custom_position").
			Where("notes.deck_id = ?", deckID).Order(noteCustomOrder).Find(&positions).Error; err != nil {
			return fmt.Errorf("read deck order: %w", err)
		}
		from := slices.IndexFunc(positions, func(p notePosition) bool { return p.PublicID == noteID })
		if from < 0 {
			return gorm.ErrRecordNotFound
		}
		moving := positions[from]
		positions = slices.Delete(positions, from, from+1)
		to := slices.IndexFunc(positions, func(p notePosition) bool { return p.PublicID == targetID })
		if to < 0 {
			return gorm.ErrRecordNotFound
		}
		if after {
			to++
		}
		if to == from {
			return nil
		}
		return writeNotePositions(tx, deckID, slices.Insert(positions, to, moving))
	})
}

func writeNotePositions(tx *gorm.DB, deckID uint64, positions []notePosition) error {
	// An initial move gives the existing list a rank so later notes can follow it.
	// Write only changed ranks and batch them below either driver's parameter limit.
	const batchSize = 100
	var ranks []int64
	var ids []uint64
	updateBatch := func() error {
		args := make([]any, 0, 2*len(ids))
		for i, id := range ids {
			args = append(args, id, ranks[i])
		}
		expr := "CASE id" + strings.Repeat(" WHEN ? THEN CAST(? AS BIGINT)", len(ids)) + " ELSE custom_position END"
		return tx.Model(&Note{}).Where("deck_id = ? AND id IN ?", deckID, ids).
			UpdateColumn("custom_position", gorm.Expr(expr, args...)).Error
	}
	for i, note := range positions {
		rank := int64(i + 1)
		if note.CustomPosition != nil && *note.CustomPosition == rank {
			continue
		}
		ids, ranks = append(ids, note.ID), append(ranks, rank)
		if len(ids) == batchSize {
			if err := updateBatch(); err != nil {
				return fmt.Errorf("write deck order: %w", err)
			}
			ids, ranks = ids[:0], ranks[:0]
		}
	}
	if len(ids) > 0 {
		if err := updateBatch(); err != nil {
			return fmt.Errorf("write deck order: %w", err)
		}
	}
	return nil
}
