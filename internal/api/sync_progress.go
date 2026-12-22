package api

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/decksync"
	"git.nite07.com/nite/engram/internal/store"
)

// Only requests originating in the native client's loopback server carry this marker.
type offlineKey struct{}

func WithOfflineReviews(ctx context.Context) context.Context {
	return context.WithValue(ctx, offlineKey{}, true)
}

func saveOfflineAnswer(tx *gorm.DB, reviewID uint64, in SubmitReviewInput) error {
	var row store.Review
	if e := tx.First(&row, reviewID).Error; e != nil {
		return e
	}
	return tx.Create(&decksync.Answer{Event: row.PublicID, Payload: string(in.Answer), GiveUp: in.GiveUp, Rating: in.Rating}).Error
}

func (a *API) syncProgress(c *gin.Context) {
	u, _ := CurrentUser(c)
	ctx := c.Request.Context()
	id, ok := pathPublicID(c, "id")
	if !ok {
		return
	}
	d, e := a.decks.ByPublicID(ctx, id)
	if e != nil {
		abortNotFound(c)
		return
	}
	if _, e = a.RequireDeckRole(ctx, u.ID, d.ID, store.RoleReader); e != nil {
		writeServiceError(c, e)
		return
	}
	notes, cards := c.QueryArray("note"), c.QueryArray("card")
	if len(notes)+len(cards) > 200 {
		abortError(c, 400, CodeInvalidRequest, "")
		return
	}
	for _, id := range append(append([]string{}, notes...), cards...) {
		if uuid.Validate(id) != nil {
			abortError(c, 400, CodeInvalidRequest, "")
			return
		}
	}
	var rows []decksync.Progress
	e = a.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		rows, err = decksync.ProgressForSubset(tx, d.ID, u.ID, notes, cards)
		return err
	})
	if e != nil {
		abortError(c, 500, CodeInternal, "")
		return
	}
	c.JSON(200, rows)
}

func (a *API) syncReview(c *gin.Context) {
	u, _ := CurrentUser(c)
	var event decksync.Event
	if c.ShouldBindJSON(&event) != nil || uuid.Validate(event.ID) != nil || event.At.IsZero() || event.At.After(a.now().Add(5*time.Minute)) || event.Version < 0 {
		abortError(c, 400, CodeInvalidRequest, "")
		return
	}
	in := SubmitReviewInput{CardID: event.Card, Rating: event.Rating, Answer: event.Answer, GiveUp: event.GiveUp, ExpectedVersion: event.Version, ElapsedMS: event.Elapsed, offline: &event}
	res, e := a.SubmitReview(c.Request.Context(), u, CurrentAPIKeyID(c), in)
	if e != nil {
		writeServiceError(c, e)
		return
	}
	c.JSON(200, res)
}
