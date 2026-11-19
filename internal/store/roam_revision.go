package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// RoamRevision hashes metadata that affects the downloaded faces or their order
// without rendering cards or reading media bodies. Review state is not included.
func (s *CardStore) RoamRevision(ctx context.Context, deck *Deck) (string, time.Time, error) {
	db := s.db.WithContext(ctx)
	type noteRevision struct {
		ID             uint64
		NoteTypeID     *uint64
		CustomPosition *int64
		TagsJSON       string
		UpdatedAt      time.Time
		DeletedAt      *time.Time
	}
	type cardRevision struct {
		ID, NoteID uint64
		Template   string
		DeckPath   *string
		Ordinal    int
		CreatedAt  time.Time
		DeletedAt  *time.Time
	}
	type typeRevision struct {
		ID        uint64
		Version   int
		UpdatedAt time.Time
	}
	var notes []noteRevision
	var cards []cardRevision
	var types []typeRevision
	for _, query := range []*gorm.DB{
		db.Table("notes").Select("id, note_type_id, custom_position, tags_json, updated_at, deleted_at").Where("deck_id = ?", deck.ID).Order("notes.id").Find(&notes),
		db.Table("cards").Select("cards.id, cards.note_id, cards.template, cards.deck_path, cards.ordinal, cards.created_at, cards.deleted_at").Joins("JOIN notes ON notes.id = cards.note_id").Where("notes.deck_id = ?", deck.ID).Order("cards.id").Find(&cards),
		db.Table("note_types").Select("id, version, updated_at").Where("deck_id = ?", deck.ID).Order("note_types.id").Find(&types),
	} {
		if query.Error != nil {
			return "", time.Time{}, fmt.Errorf("read roam revision: %w", query.Error)
		}
	}
	media, err := NewMediaNameStore(s.db).DeckReferencedMediaVersions(ctx, deck.ID)
	if err != nil {
		return "", time.Time{}, err
	}
	changed := deck.CreatedAt
	for _, n := range notes {
		if n.UpdatedAt.After(changed) {
			changed = n.UpdatedAt
		}
		if n.DeletedAt != nil && n.DeletedAt.After(changed) {
			changed = *n.DeletedAt
		}
	}
	for _, c := range cards {
		if c.CreatedAt.After(changed) {
			changed = c.CreatedAt
		}
		if c.DeletedAt != nil && c.DeletedAt.After(changed) {
			changed = *c.DeletedAt
		}
	}
	for _, t := range types {
		if t.UpdatedAt.After(changed) {
			changed = t.UpdatedAt
		}
	}
	hash := sha256.New()
	enc := json.NewEncoder(hash)
	for _, value := range []any{deck.Name, deck.AutoplayEnabled(), notes, cards, types, media} {
		if err := enc.Encode(value); err != nil {
			return "", time.Time{}, fmt.Errorf("encode roam revision: %w", err)
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), changed.UTC(), nil
}
