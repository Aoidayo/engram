package decksync

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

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

func ProgressFor(db *gorm.DB, deck, user uint64) ([]Progress, error) {
	var cards []struct {
		ID         uint64
		Note, Card string
		Ordinal    int
	}
	if e := db.Model(&store.Card{}).Select("cards.id, cards.public_id AS card, notes.public_id AS note, cards.ordinal").Joins("JOIN notes ON notes.id=cards.note_id AND notes.deleted_at IS NULL").Where("notes.deck_id = ?", deck).Order("cards.id").Scan(&cards).Error; e != nil {
		return nil, e
	}
	rows := make([]Progress, len(cards))
	idx := map[uint64]int{}
	for i, c := range cards {
		idx[c.ID] = i
		rows[i] = Progress{Note: c.Note, Card: c.Card, Ordinal: c.Ordinal, localID: c.ID}
	}
	subset := func() *gorm.DB {
		return db.Model(&store.Card{}).Select("cards.id").Joins("JOIN notes ON notes.id=cards.note_id AND notes.deleted_at IS NULL").Where("notes.deck_id = ?", deck)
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
	local, e := ProgressFor(db, deck, user)
	if e != nil {
		return e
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
		common := 0
		for common < len(p.Reviews) && common < len(l.Reviews) && p.Reviews[common].PublicID == l.Reviews[common].PublicID {
			common++
		}
		if common < min(len(l.Reviews), len(p.Reviews)) {
			out.Conflicts++
			continue
		}
		if len(l.Reviews) > common {
			if l.State.Version != p.State.Version+len(l.Reviews)-common {
				out.Conflicts++
				continue
			}
			for j, v := range l.Reviews[common:] {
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
				out.Pushed++
			}
			continue
		}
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
