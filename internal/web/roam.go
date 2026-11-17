package web

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"git.nite07.com/nite/engram/internal/api"
	"git.nite07.com/nite/engram/internal/auth"
)

func (s *Server) registerRoamRoutes(router *gin.Engine) {
	if s.sessions == nil || s.decks == nil || s.cards == nil {
		return
	}
	if s.notes != nil {
		router.GET("/roam", s.roamPageRoute)
	}
	router.GET("/api/v1/roam/decks", s.roamDecksAPI)
}

// roamPageRoute protects the shell; the preview API separately authorizes the selected deck.
func (s *Server) roamPageRoute(c *gin.Context) {
	if _, ok := s.requireUser(c); ok {
		s.shell.ServeIndex(c)
	}
}

type roamDeck struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	CardCount   int64  `json:"card_count"`
}

// roamDecksAPI supplies Today with content totals from the same visibility scope as the browser.
func (s *Server) roamDecksAPI(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		writeRenderError(c, http.StatusUnauthorized, api.CodeUnauthorized)
		return
	}
	if _, ok := auth.CurrentSession(c); !ok {
		writeRenderError(c, http.StatusUnauthorized, api.CodeUnauthorized)
		return
	}
	ctx := c.Request.Context()
	decks, err := s.decks.ListVisible(ctx, user.ID)
	if err != nil {
		s.logger.Error("list roaming decks failed", "user_id", user.ID, "error", err)
		writeRenderError(c, http.StatusInternalServerError, api.CodeInternal)
		return
	}
	counts, err := s.cards.CountByVisibleDeck(ctx, user.ID)
	if err != nil {
		s.logger.Error("count roaming cards failed", "user_id", user.ID, "error", err)
		writeRenderError(c, http.StatusInternalServerError, api.CodeInternal)
		return
	}
	out := make([]roamDeck, 0, len(decks))
	for _, deck := range decks {
		out = append(out, roamDeck{
			ID: deck.PublicID, Name: deck.Name, Description: deck.Description, CardCount: counts[deck.ID],
		})
	}
	c.JSON(http.StatusOK, gin.H{"decks": out})
}
