package decksync

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sort"

	"git.nite07.com/nite/engram/internal/store"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (c Client) syncIncrementalProgress(ctx context.Context, r remote, db *gorm.DB, user, deck uint64, remoteDeckID string, link *binding, out *Result) error {
	path := "/decks/" + remoteDeckID
	var cursor syncCursor
	err := db.Take(&cursor, "binding_key = ? AND stream = ?", link.Key, store.SyncStreamProgress).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	saveCursor := func(value string) error {
		row := syncCursor{BindingKey: link.Key, Stream: store.SyncStreamProgress, Cursor: value}
		if err := db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "binding_key"}, {Name: "stream"}}, DoUpdates: clause.AssignmentColumns([]string{"cursor"})}).Create(&row).Error; err != nil {
			return err
		}
		return r.ackStreamChanges(path, value, store.SyncStreamProgress)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// The old server may have historical reviews that predate its progress stream.
		// Establish a snapshot once, using a high-water mark captured before that snapshot.
		first, err := r.pullStreamChanges(path, "", 1, store.SyncStreamProgress)
		if err != nil {
			return err
		}
		var states []Progress
		if _, err = r.get("/sync"+path+"/progress", &states); err != nil {
			return err
		}
		before, beforeSkipped := out.Conflicts, out.Skipped
		if err = progress(r, db, user, deck, link, states, out, false); err != nil {
			return err
		}
		if out.Conflicts == before && out.Skipped == beforeSkipped {
			return saveCursor(first.Highwater)
		}
		return nil
	}
	// Pull only cards touched by a committed remote review event. Continue past a
	// conflicting page, but keep its cursor unconfirmed so the conflict remains visible.
	blocked := false
	processedCards := map[string]bool{}
	for {
		page, err := r.pullStreamChanges(path, cursor.Cursor, 100, store.SyncStreamProgress)
		if err != nil {
			return err
		}
		cards := map[string]bool{}
		for _, change := range page.Changes {
			var payload struct {
				CardID string `json:"card_id"`
			}
			if change.Entity != store.SyncEntityReview || json.Unmarshal(change.Payload, &payload) != nil || !idPattern.MatchString(payload.CardID) {
				return errors.New("invalid progress change")
			}
			cards[payload.CardID] = true
		}
		if len(cards) > 0 {
			query := url.Values{}
			for id := range cards {
				query.Add("card", id)
			}
			var states []Progress
			if _, err = r.get("/sync"+path+"/progress?"+query.Encode(), &states); err != nil {
				return err
			}
			for _, state := range states {
				processedCards[state.Card] = true
			}
			before, beforeSkipped := out.Conflicts, out.Skipped
			if err = progress(r, db, user, deck, link, states, out, false); err != nil {
				return err
			}
			blocked = blocked || out.Conflicts > before || out.Skipped > beforeSkipped
		}
		cursor.Cursor = page.Cursor
		if !blocked && cursor.Cursor != "" {
			if err = saveCursor(cursor.Cursor); err != nil {
				return err
			}
		}
		if !page.HasMore {
			break
		}
	}
	// Local answers are independently queued even when the remote stream has no events.
	var notes []string
	if err := db.Model(&store.Review{}).Distinct("notes.public_id").Joins("JOIN client_review_answers AS answers ON answers.event = reviews.public_id").Joins("JOIN cards ON cards.id = reviews.card_id").Joins("JOIN notes ON notes.id = cards.note_id AND notes.deleted_at IS NULL").Joins("LEFT JOIN client_sync_review_acks AS ack ON ack.event = reviews.public_id AND ack.binding_key = ?", link.Key).Where("reviews.user_id = ? AND notes.deck_id = ? AND ack.event IS NULL", user, deck).Pluck("notes.public_id", &notes).Error; err != nil {
		return err
	}
	if len(notes) == 0 {
		return nil
	}
	var bases map[string]base
	if err := json.Unmarshal([]byte(link.Baseline), &bases); err != nil {
		return err
	}
	pending := map[string]bool{}
	for _, id := range notes {
		pending[id] = true
	}
	var remoteIDs []string
	for remoteID, b := range bases {
		if pending[b.Local] {
			remoteIDs = append(remoteIDs, remoteID)
		}
	}
	sort.Strings(remoteIDs)
	for start := 0; start < len(remoteIDs); start += 100 {
		query := url.Values{}
		for _, id := range remoteIDs[start:min(start+100, len(remoteIDs))] {
			query.Add("note", id)
		}
		var states []Progress
		if _, err := r.get("/sync"+path+"/progress?"+query.Encode(), &states); err != nil {
			return err
		}
		filtered := states[:0]
		for _, state := range states {
			if !processedCards[state.Card] {
				filtered = append(filtered, state)
			}
		}
		if err := progress(r, db, user, deck, link, filtered, out, false); err != nil {
			return err
		}
	}
	return nil
}
