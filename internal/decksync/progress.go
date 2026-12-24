package decksync

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"git.nite07.com/nite/engram/internal/store"
)

// Raw answers are kept only in the private client so the server can regrade offline work.
type Answer struct {
	Event   string `gorm:"primaryKey"`
	Payload string
	Rating  int
	GiveUp  bool
}

func (Answer) TableName() string { return "client_review_answers" }

type Event struct {
	ID, Card               string
	Version, Rating, Grade int
	At                     time.Time
	Answer                 json.RawMessage `json:",omitempty"`
	GiveUp                 bool
	Elapsed                *int
}
type Progress struct {
	Note, Card string
	Ordinal    int
	State      store.CardState
	Reviews    []store.Review
	localID    uint64
}

func stableReviewOrder(reviews []store.Review) {
	sort.SliceStable(reviews, func(i, j int) bool {
		left, right := reviews[i].ReviewedAt.UTC(), reviews[j].ReviewedAt.UTC()
		if left.Equal(right) {
			return reviews[i].PublicID < reviews[j].PublicID
		}
		return left.Before(right)
	})
}

func ProgressFor(db *gorm.DB, deck, user uint64) ([]Progress, error) {
	return ProgressForSubset(db, deck, user, nil, nil)
}

// ProgressForSubset reads a bounded set of cards identified by their stable remote card
// or note IDs. An empty filter is the compatible full snapshot used on first download.
func ProgressForSubset(db *gorm.DB, deck, user uint64, noteIDs, cardIDs []string) ([]Progress, error) {
	query := func() *gorm.DB {
		q := db.Model(&store.Card{}).Joins("JOIN notes ON notes.id=cards.note_id AND notes.deleted_at IS NULL").Where("notes.deck_id = ?", deck)
		if len(noteIDs) > 0 || len(cardIDs) > 0 {
			q = q.Where("notes.public_id IN (?) OR cards.public_id IN (?)", noteIDs, cardIDs)
		}
		return q
	}
	var cards []struct {
		ID         uint64
		Note, Card string
		Ordinal    int
	}
	if e := query().Select("cards.id, cards.public_id AS card, notes.public_id AS note, cards.ordinal").Order("cards.id").Scan(&cards).Error; e != nil {
		return nil, e
	}
	rows := make([]Progress, len(cards))
	idx := map[uint64]int{}
	for i, c := range cards {
		idx[c.ID] = i
		rows[i] = Progress{Note: c.Note, Card: c.Card, Ordinal: c.Ordinal, localID: c.ID}
	}
	subset := func() *gorm.DB {
		return query().Select("cards.id")
	}
	var states []store.CardState
	var reviews []store.Review
	if e := db.Where("user_id=? AND card_id IN (?)", user, subset()).Find(&states).Error; e != nil {
		return nil, e
	}
	if e := db.Where("user_id=? AND card_id IN (?)", user, subset()).Order("id").Find(&reviews).Error; e != nil {
		return nil, e
	}
	for _, s := range states {
		i, ok := idx[s.CardID]
		if !ok {
			return nil, errors.New("card set changed")
		}
		s.CardID = 0
		s.UserID = 0
		rows[i].State = s
	}
	for _, v := range reviews {
		i, ok := idx[v.CardID]
		if !ok {
			return nil, errors.New("card set changed")
		}
		v.CardID = 0
		v.UserID = 0
		v.ID = 0
		rows[i].Reviews = append(rows[i].Reviews, v)
	}
	return rows, nil
}

func progressKey(note string, ord int) string { return fmt.Sprintf("%s/%d", note, ord) }

// restoreReviewedCard reuses a removed card's database identity on download so its
// existing reviews remain attached without rewriting the append-only review log.
func restoreReviewedCard(tx *gorm.DB, user uint64, l *Progress, p Progress) error {
	if len(p.Reviews) == 0 {
		return nil
	}
	ids := make([]string, len(p.Reviews))
	for i, review := range p.Reviews {
		ids[i] = review.PublicID
	}
	var oldID uint64
	// Bound the number of SQL parameters for cards with a long review history.
	for start := 0; start < len(ids); start += 500 {
		var owners []store.Review
		if err := tx.Select("card_id", "user_id").Distinct().Where("public_id IN ?", ids[start:min(start+500, len(ids))]).Find(&owners).Error; err != nil {
			return fmt.Errorf("find existing review owners: %w", err)
		}
		for _, owner := range owners {
			if owner.UserID != user || (oldID != 0 && oldID != owner.CardID) {
				return fmt.Errorf("review history belongs to another card or user: %w", store.ErrVersionConflict)
			}
			oldID = owner.CardID
		}
	}
	if oldID == 0 {
		return nil
	}
	var history []store.Review
	if err := tx.Where("card_id = ?", oldID).Order("id").Find(&history).Error; err != nil {
		return fmt.Errorf("load previous card reviews: %w", err)
	}
	if len(history) > len(ids) || len(l.Reviews) != 0 || l.State.State != "" {
		return fmt.Errorf("cannot restore a card with divergent progress: %w", store.ErrVersionConflict)
	}
	for i, review := range history {
		if review.UserID != user || review.PublicID != ids[i] {
			return fmt.Errorf("previous card history is not a prefix of the server history: %w", store.ErrVersionConflict)
		}
	}
	result := tx.Model(&store.Card{}).Where("id = ?", l.localID).
		Where("NOT EXISTS (SELECT 1 FROM cards WHERE id = ?)", oldID).
		Update("id", oldID)
	if result.Error != nil {
		return fmt.Errorf("restore previous card identity: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("previous card identity is still in use: %w", store.ErrVersionConflict)
	}
	l.localID, l.Reviews = oldID, history
	return nil
}

func applyProgress(db *gorm.DB, user uint64, l, p Progress) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var cur store.CardState
		err := tx.Where("card_id=? AND user_id=?", l.localID, user).Take(&cur).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if cur.Version != l.State.Version {
			return store.ErrVersionConflict
		}
		for _, review := range p.Reviews[len(l.Reviews):] {
			review.ID = 0
			review.UserID = user
			review.CardID = l.localID
			if e := tx.Create(&review).Error; e != nil {
				return e
			}
		}
		if p.State.State != "" {
			s := p.State
			s.UserID = user
			s.CardID = l.localID
			if e := tx.Save(&s).Error; e != nil {
				return e
			}
		}
		return nil
	})
}

func progress(r remote, db *gorm.DB, user, deck uint64, b *binding, source []Progress, out *Result, initial bool) error {
	var bases map[string]base
	if e := json.Unmarshal([]byte(b.Baseline), &bases); e != nil {
		return e
	}
	var local []Progress
	var e error
	if initial {
		local, e = ProgressFor(db, deck, user)
	} else {
		ids := make([]string, 0, len(source))
		for _, p := range source {
			if base, ok := bases[p.Note]; ok {
				ids = append(ids, base.Local)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		// Each remote request is bounded; the full compatibility snapshot can exceed
		// SQLite's bound parameter count, so read the matching local deck in that case.
		if len(ids) > 200 {
			local, e = ProgressFor(db, deck, user)
		} else {
			local, e = ProgressForSubset(db, deck, user, ids, nil)
		}
	}
	if e != nil {
		return e
	}
	blocked := map[string]bool{}
	if b.Protocol >= 2 {
		conflicts, err := loadSyncConflicts(db, b.Key)
		if err != nil {
			return err
		}
		for _, conflict := range conflicts {
			if conflict.Entity == store.SyncEntityNote {
				blocked[conflict.EntityID] = true
			}
			if conflict.Entity == store.SyncEntityNoteType {
				for id, b := range bases {
					if b.Type == conflict.EntityID {
						blocked[id] = true
					}
				}
			}
		}
	}
	targets := map[string]Progress{}
	for _, l := range local {
		k := progressKey(l.Note, l.Ordinal)
		if _, ok := targets[k]; ok {
			return errors.New("ambiguous card ordinal")
		}
		targets[k] = l
	}
	for _, p := range source {
		if blocked[p.Note] {
			out.Skipped++
			continue
		}
		x, ok := bases[p.Note]
		if !ok {
			continue
		}
		k := progressKey(x.Local, p.Ordinal)
		l, ok := targets[k]
		if !ok {
			if initial {
				return errors.New("missing card")
			}
			out.Conflicts++
			continue
		}
		delete(targets, k)
		if initial {
			if err := restoreReviewedCard(db, user, &l, p); err != nil {
				return err
			}
		}
		remoteIDs := make(map[string]bool, len(p.Reviews))
		for _, review := range p.Reviews {
			remoteIDs[review.PublicID] = true
		}
		localNew := make([]store.Review, 0, len(l.Reviews))
		for _, review := range l.Reviews {
			if remoteIDs[review.PublicID] {
				if b.Protocol >= 2 {
					if err := ackLocalReview(db, b.Key, review.PublicID); err != nil {
						return err
					}
				}
				continue
			}
			localNew = append(localNew, review)
		}
		stableReviewOrder(localNew)
		if len(localNew) > 0 {
			if l.State.Version < p.State.Version+len(localNew) {
				out.Conflicts++
				continue
			}
			for j, v := range localNew {
				var a Answer
				if e = db.Take(&a, "event = ?", v.PublicID).Error; e != nil {
					out.Conflicts++
					break
				}
				ev := Event{ID: v.PublicID, Card: p.Card, Version: p.State.Version + j, At: v.ReviewedAt, Elapsed: v.ElapsedMS, Rating: a.Rating, Grade: v.Rating, GiveUp: a.GiveUp, Answer: json.RawMessage(a.Payload)}
				res, err := r.call("/sync/reviews", ev, "")
				if err != nil {
					if stopBatch(err) {
						return err
					}
					out.Conflicts++
					break
				}
				res.Body.Close()
				if b.Protocol >= 2 {
					if err := ackLocalReview(db, b.Key, v.PublicID); err != nil {
						return err
					}
				}
				out.Pushed++
			}
			continue
		}
		common := len(p.Reviews)
		if !initial && (l.State.Version > p.State.Version || len(p.Reviews) > common && p.State.Version <= l.State.Version) {
			out.Conflicts++
			continue
		}
		if !initial && len(p.Reviews) == common && digest(p.State) == digest(l.State) {
			continue
		}
		if initial && p.State.State == "" && len(p.Reviews) == 0 {
			continue
		}
		if !initial && p.State.State == "" && l.State.State == store.CardStateNew && l.State.Version == 0 && len(l.Reviews) == 0 && l.State.Reps == 0 && l.State.LastReviewAt == nil && l.State.SuspendedAt == nil {
			// APKG materializes an unstudied card as an explicit new row, while
			// the center may represent the same state by the absence of a row.
			continue
		}
		if !initial && p.State.State == "" && l.State.State != "" {
			out.Conflicts++
			continue
		}
		if e = applyProgress(db, user, l, p); e != nil {
			return e
		}
		if !initial {
			out.Pulled += len(p.Reviews) - common
		}
	}
	if initial && len(targets) > 0 {
		return errors.New("card count mismatch")
	}
	return nil
}

// reviewAck is private client metadata. Raw answers remain available for later
// review reconciliation; acknowledgements only prevent rescanning sent answers.
type reviewAck struct {
	BindingKey string `gorm:"primaryKey"`
	Event      string `gorm:"primaryKey"`
}

func (reviewAck) TableName() string { return "client_sync_review_acks" }
func ackLocalReview(db *gorm.DB, key, event string) error {
	var count int64
	if err := db.Model(&Answer{}).Where("event = ?", event).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return nil
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&reviewAck{BindingKey: key, Event: event}).Error
}
