package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"git.nite07.com/nite/engram/internal/api"
	"git.nite07.com/nite/engram/internal/notetype"
	"git.nite07.com/nite/engram/internal/store"
)

func (s *Server) deckPreviewOutline(c *gin.Context) {
	deck, _, ok := s.previewDeck(c)
	if !ok {
		return
	}
	opts, ok := previewCardListOptions(c, deck.ID)
	if !ok {
		return
	}
	tags, err := s.cards.PreviewTagOutline(c.Request.Context(), deck.ID, opts)
	if err != nil {
		s.logger.Error("read deck preview outline failed", "deck_id", deck.ID, "error", err)
		writeRenderError(c, http.StatusInternalServerError, api.CodeInternal)
		return
	}
	c.JSON(http.StatusOK, gin.H{"tags": tags})
}

type previewQuestion struct {
	Offset int    `json:"offset"`
	Text   string `json:"text"`
}

type previewQuestionPage struct {
	Questions []previewQuestion `json:"questions"`
	Next      *int              `json:"next"`
}

// A search cursor resumes at a preview offset, so the server renders only enough cards to fill
// the next result page. The offset also lets the client jump in its current roaming order.
func (s *Server) deckPreviewQuestions(c *gin.Context) {
	deck, _, ok := s.previewDeck(c)
	if !ok {
		return
	}
	opts, ok := previewCardListOptions(c, deck.ID)
	if !ok {
		return
	}
	query := strings.ToLower(strings.Join(strings.Fields(c.Query("q")), " "))
	start, err := strconv.Atoi(c.DefaultQuery("start", "0"))
	if query == "" || len(query) > 512 || err != nil || start < 0 || start/store.MaxCardPageSize >= store.MaxCardPage {
		writeRenderError(c, http.StatusBadRequest, api.CodeInvalidRequest)
		return
	}
	limit := opts.PerPage
	opts.PerPage = store.MaxCardPageSize
	response := previewQuestionPage{Questions: make([]previewQuestion, 0, limit)}
	ctx := c.Request.Context()
	for opts.Page = start/opts.PerPage + 1; opts.Page <= store.MaxCardPage; opts.Page++ {
		cards, total, err := s.cards.ListByDeck(ctx, deck.ID, opts)
		if err != nil {
			s.logger.Error("list cards for preview question search failed", "deck_id", deck.ID, "error", err)
			writeRenderError(c, http.StatusInternalServerError, api.CodeInternal)
			return
		}
		for i := range cards {
			offset := (opts.Page-1)*opts.PerPage + i
			if offset < start {
				continue
			}
			rendered, err := s.renderCard(ctx, &cards[i], nil, nil)
			if err != nil {
				s.logger.Error("render preview question failed", "card_id", cards[i].ID, "error", err)
				writeRenderError(c, http.StatusInternalServerError, api.CodeInternal)
				return
			}
			text := strings.Join(strings.Fields(notetype.PlainText(rendered.frontHTML)), " ")
			if !strings.Contains(strings.ToLower(text), query) {
				continue
			}
			if len(response.Questions) == limit {
				response.Next = &offset
				c.JSON(http.StatusOK, response)
				return
			}
			runes := []rune(text)
			if len(runes) > 240 {
				text = string(runes[:240])
			}
			response.Questions = append(response.Questions, previewQuestion{Offset: offset, Text: text})
		}
		if int64(opts.Page*opts.PerPage) >= total || len(cards) == 0 {
			break
		}
	}
	c.JSON(http.StatusOK, response)
}
