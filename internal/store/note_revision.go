package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

// NoteRevision binds a conditional write to the exact content and schema read by the client.
func NoteRevision(n *Note, nt *NoteType) string {
	raw, _ := json.Marshal([]any{n.PublicID, n.FieldsJSON, n.MarkdownFieldsJSON, n.TagsJSON, n.SourceURL, n.ExtraJSON, n.UpdatedAt.UTC(), nt.PublicID, nt.Version, nt.ConfigJSON})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

type revisionKey struct{}

func WithNoteRevision(ctx context.Context, revision string) context.Context {
	return context.WithValue(ctx, revisionKey{}, revision)
}
