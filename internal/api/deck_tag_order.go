package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"git.nite07.com/nite/engram/internal/store"
)

type deckTagOrderReply struct {
	store.DeckTagOrder
	CanEdit  bool                `json:"can_edit"`
	Conflict *store.DeckTagOrder `json:"conflict,omitempty"`
}

func (a *API) tagOrderDeck(c *gin.Context, role string) (*store.Deck, uint64, bool) {
	id, ok := pathPublicID(c, "id")
	if !ok {
		return nil, 0, false
	}
	user, _ := CurrentUser(c)
	deck, err := a.decks.ByPublicID(c.Request.Context(), id)
	if err != nil {
		abortNotFound(c)
		return nil, 0, false
	}
	deck, err = a.RequireDeckRole(c.Request.Context(), user.ID, deck.ID, role)
	if err != nil {
		writeServiceError(c, err)
		return nil, 0, false
	}
	return deck, user.ID, true
}

func (a *API) getDeckTagOrder(c *gin.Context) {
	deck, userID, ok := a.tagOrderDeck(c, store.RoleReader)
	if !ok {
		return
	}
	_, editErr := a.RequireDeckRole(c.Request.Context(), userID, deck.ID, store.RoleEditor)
	c.JSON(http.StatusOK, deckTagOrderReply{DeckTagOrder: deck.TagOrder(), CanEdit: editErr == nil, Conflict: deck.TagOrderConflict()})
}

func (a *API) putDeckTagOrder(c *gin.Context) {
	deck, _, ok := a.tagOrderDeck(c, store.RoleEditor)
	if !ok {
		return
	}
	var body struct {
		Tags                  []string `json:"tags"`
		ExpectedVersion       *uint64  `json:"expected_version"`
		ExpectedRemoteVersion *uint64  `json:"expected_remote_version,omitempty"`
		Resolve               string   `json:"resolve,omitempty"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	if c.ShouldBindJSON(&body) != nil || body.ExpectedVersion == nil || len(body.Tags) > 10000 {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	tags := make([]string, 0, len(body.Tags))
	seen := make(map[string]bool, len(body.Tags))
	for _, tag := range body.Tags {
		if strings.TrimSpace(tag) == "" || len(tag) > 2048 || seen[tag] {
			abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
			return
		}
		seen[tag] = true
		tags = append(tags, tag)
	}
	conflict := deck.TagOrderConflict()
	if *body.ExpectedVersion != deck.TagOrderVersion || (conflict != nil) != (body.Resolve != "") ||
		(conflict != nil && (body.ExpectedRemoteVersion == nil || *body.ExpectedRemoteVersion != conflict.Version)) {
		abortError(c, http.StatusConflict, CodeVersionConflict, "")
		return
	}
	if body.Resolve != "" && body.Resolve != "local" && body.Resolve != "remote" {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	if conflict == nil && deck.TagOrderVersion != 0 && slices.Equal(tags, deck.TagOrder().Tags) {
		c.JSON(http.StatusOK, deckTagOrderReply{DeckTagOrder: deck.TagOrder(), CanEdit: true})
		return
	}
	version := deck.TagOrderVersion + 1
	updates := map[string]any{"tag_order_version": version}
	if conflict != nil {
		tags = deck.TagOrder().Tags
		updates["tag_order_remote_version"] = conflict.Version
		updates["tag_order_conflict_json"] = ""
		if body.Resolve == "remote" {
			tags = conflict.Tags
			updates["tag_order_synced_version"] = version
		}
	}
	raw, _ := json.Marshal(tags)
	updates["tag_order_json"] = string(raw)
	err := store.UpdateDeckTagOrder(c.Request.Context(), a.db, deck, updates)
	if errors.Is(err, store.ErrTagOrderChanged) {
		abortError(c, http.StatusConflict, CodeVersionConflict, "")
		return
	}
	if err != nil {
		a.logger.Error("save deck tag order failed", "deck_id", deck.ID, "error", err)
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	c.JSON(http.StatusOK, deckTagOrderReply{DeckTagOrder: store.DeckTagOrder{Tags: tags, Version: version}, CanEdit: true})
}
