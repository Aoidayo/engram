package api

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"git.nite07.com/nite/engram/internal/store"
)

// Large, compact snapshot pages keep a typical 100,000-note download within
// the ordinary per-key read quota. Limit both row count and encoded bytes so
// unusually large notes cannot turn a page into an unbounded response.
const (
	syncSnapshotPageSize     = 5000
	syncSnapshotPageBytes    = 16 << 20
	syncSnapshotMaxNoteBytes = 60 << 20
)

func (a *API) syncSnapshot(c *gin.Context) {
	deck, _, ok := a.syncDeckAndStream(c, store.SyncStreamContent)
	if !ok {
		return
	}
	after := c.Query("after")
	if after != "" && uuid.Validate(after) != nil {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	ctx := c.Request.Context()
	types, err := store.NewNoteTypeStore(a.db).ListByDeck(ctx, deck.ID)
	if err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	byID := make(map[uint64]*store.NoteType, len(types))
	for i := range types {
		byID[types[i].ID] = &types[i]
	}
	rows := make([]json.RawMessage, 0, syncSnapshotPageSize)
	encodedBytes := 0
	next := ""
	// Fetch at most the normal list page size from the database at once. The
	// larger wire page is assembled from small queries, so even a deck of very
	// large note bodies does not require loading 5,000 unbounded rows at once.
	for len(rows) < syncSnapshotPageSize {
		limit := min(store.MaxNotePageSize, syncSnapshotPageSize-len(rows))
		notes, err := a.notes.SyncSnapshotPage(ctx, deck.ID, after, limit+1)
		if err != nil {
			abortError(c, http.StatusInternalServerError, CodeInternal, "")
			return
		}
		truncated := false
		for i := 0; i < min(len(notes), limit); i++ {
			n := &notes[i]
			if n.NoteTypeID == nil || byID[*n.NoteTypeID] == nil {
				abortError(c, http.StatusInternalServerError, CodeInternal, "")
				return
			}
			nt := byID[*n.NoteTypeID]
			raw, err := json.Marshal(map[string]any{
				"id": n.PublicID, "revision": store.NoteRevision(n, nt), "note_type": nt.PublicID,
				"external_ref": n.ExternalRef, "fields": store.NoteFieldValues(n.FieldsJSON),
				"markdown_fields": store.MarkdownFieldSources(n.MarkdownFieldsJSON), "tags": store.TagsOrEmpty(n.TagsJSON),
				"source_url": n.SourceURL, "extra": noteExtra(n.ExtraJSON),
			})
			if err != nil {
				abortError(c, http.StatusInternalServerError, CodeInternal, "")
				return
			}
			if len(rows) > 0 && encodedBytes+len(raw)+1 > syncSnapshotPageBytes {
				truncated = true
				break
			}
			if len(raw) > syncSnapshotMaxNoteBytes {
				abortError(c, http.StatusRequestEntityTooLarge, CodeInvalidRequest, "")
				return
			}
			rows = append(rows, raw)
			encodedBytes += len(raw) + 1
			after = n.PublicID
		}
		if truncated || len(notes) > limit {
			next = after
			if truncated {
				break
			}
		} else {
			next = ""
			break
		}
	}
	c.JSON(http.StatusOK, gin.H{"notes": rows, "next": next})
}
