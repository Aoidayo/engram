package store

import (
	"context"
	"encoding/json"
	"errors"

	"gorm.io/gorm"
)

var ErrTagOrderChanged = errors.New("deck tag order changed")

type DeckTagOrder struct {
	Tags    []string `json:"tags"`
	Version uint64   `json:"version"`
}

func (d Deck) TagOrder() DeckTagOrder {
	return DeckTagOrder{Tags: TagsOrEmpty(d.TagOrderJSON), Version: d.TagOrderVersion}
}

func (d Deck) TagOrderConflict() *DeckTagOrder {
	var order DeckTagOrder
	if json.Unmarshal([]byte(d.TagOrderConflictJSON), &order) != nil {
		return nil
	}
	return &order
}

// UpdateDeckTagOrder commits only against the same local and remote baselines.
// The local revision also guards a browser edit that arrives while sync is in flight.
func UpdateDeckTagOrder(ctx context.Context, db *gorm.DB, deck *Deck, change map[string]any) error {
	result := db.WithContext(ctx).Model(&Deck{}).
		Where("id = ? AND COALESCE(tag_order_version, 0) = ? AND COALESCE(tag_order_remote_version, 0) = ? AND COALESCE(tag_order_conflict_json, '') = ?",
			deck.ID, deck.TagOrderVersion, deck.TagOrderRemoteVersion, deck.TagOrderConflictJSON).
		Updates(change)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrTagOrderChanged
	}
	return nil
}
