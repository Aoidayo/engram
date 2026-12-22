package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"git.nite07.com/nite/engram/internal/mediatype"
)

// mediaDeckName is the one rule that turns a content sha and a mime into a deck-scoped file name:
// "<sha256>.<ext>", with mediatype.Ext falling back to "bin" for an unknown or missing mime.
//
// Both the note write path and the note-type migration use it, so a name written by one is the
// name the other would choose for the same bytes.
func mediaDeckName(sha, mime string) string {
	return sha + "." + mediatype.Ext(mime)
}

// RegisterUploadedMediaName registers the deck-scoped name of one uploaded medium and returns it.
//
// The name is the content form <sha256>.<ext> that the note write path gives an editor reference, so registering it at
// upload time writes the same row a later save would. The editor inserts this name instead of the session-bound
// /media/<sha256> path: the sandboxed editing frame carries no session cookie and can load media only through the frame
// media route, which resolves a name through this row. A row whose note is never saved keeps nothing alive, because
// media collection counts references from notes and note types, not names.
func RegisterUploadedMediaName(ctx context.Context, db *gorm.DB, deckID uint64, sha, mime string) (string, error) {
	name := mediaDeckName(sha, mime)
	if err := NewMediaNameStore(db).Upsert(ctx, deckID, name, sha); err != nil {
		return "", err
	}
	return name, nil
}

// normaliseMediaName is the single normalisation rule for a deck-scoped media file name.
//
// Unicode equivalence: the composed and the decomposed spelling of the same name must resolve to one row, so every writer
// and every lookup passes the name through NFC before it reaches the database. Keeping the rule in one function means a
// writer cannot store a spelling a reader would not find.
func normaliseMediaName(name string) string {
	return norm.NFC.String(name)
}

// MediaNameStore wraps GORM access to the media_names table.
type MediaNameStore struct {
	db *gorm.DB
}

// NewMediaNameStore builds the media name store.
func NewMediaNameStore(db *gorm.DB) *MediaNameStore { return &MediaNameStore{db: db} }

// Upsert registers that deckID refers to the media content sha256 under name.
//
// A repeated (deck_id, name) reassigns the row to the new sha256 instead of inserting a second row: the schema's primary key
// is the unique index, and clause.OnConflict expresses the upsert identically on SQLite and PostgreSQL.
func (s *MediaNameStore) Upsert(ctx context.Context, deckID uint64, name, sha256 string) error {
	name = normaliseMediaName(name)
	if deckID == 0 {
		return errors.New("register media name: deck is required")
	}
	if name == "" {
		return errors.New("register media name: name is required")
	}
	if sha256 == "" {
		return errors.New("register media name: sha256 is required")
	}
	row := MediaName{DeckID: deckID, Name: name, Sha256: sha256}
	write := func(tx *gorm.DB) error {
		res := tx.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "deck_id"}, {Name: "name"}},
			DoUpdates: clause.AssignmentColumns([]string{"sha256"}),
			Where:     clause.Where{Exprs: []clause.Expression{clause.Neq{Column: clause.Column{Table: "media_names", Name: "sha256"}, Value: clause.Column{Table: "excluded", Name: "sha256"}}}},
		}).Create(&row)
		if res.Error != nil {
			return fmt.Errorf("register media name %q for deck %d: %w", name, deckID, res.Error)
		}
		if res.RowsAffected > 0 {
			return recordMediaAliasTx(ctx, tx, row)
		}
		return nil
	}
	if _, enabled := syncDeviceFromContext(ctx); enabled {
		return s.db.WithContext(ctx).Transaction(write)
	}
	return write(s.db)
}

// ErrMediaNameConflict protects an existing alias from sync writes carrying different bytes.
var ErrMediaNameConflict = errors.New("media name already refers to different content")

func ValidSyncMediaName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 1024 && utf8.ValidString(name) && !strings.ContainsAny(name, "/\\\x00")
}

func ValidSyncMediaAlias(name, sha string) bool {
	if !ValidSyncMediaName(name) {
		return false
	}
	match := mediaShaNameRE.FindStringSubmatch(name)
	return match == nil || match[1] == sha
}

// RegisterSyncAlias preserves an existing name and records a new mapping in the same transaction.
func (s *MediaNameStore) RegisterSyncAlias(ctx context.Context, deckID uint64, name, sha string) error {
	name = normaliseMediaName(name)
	if !ValidSyncMediaAlias(name, sha) {
		return errors.New("invalid sync media name")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := MediaName{DeckID: deckID, Name: name, Sha256: sha}
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			existing, err := NewMediaNameStore(tx).ByName(ctx, deckID, name)
			if err != nil {
				return err
			}
			if existing.Sha256 != sha {
				return ErrMediaNameConflict
			}
			return nil
		}
		return recordMediaAliasTx(ctx, tx, row)
	})
}

func recordMediaAliasTx(ctx context.Context, tx *gorm.DB, row MediaName) error {
	device, enabled := syncDeviceFromContext(ctx)
	if !enabled {
		return nil
	}
	// Media registration may be a dependency of a note operation. Give the
	// alias its own operation identity instead of reusing the note operation ID.
	ctx = WithSyncChanges(ctx, device)
	payload, err := json.Marshal(struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
	}{row.Name, row.Sha256})
	if err != nil {
		return err
	}
	id := sha256.Sum256([]byte(row.Name))
	return appendSyncChange(ctx, tx, SyncChangeInput{DeckID: row.DeckID, Stream: SyncStreamContent, Entity: SyncEntityMedia, EntityID: hex.EncodeToString(id[:]), Version: syncContentVersion(payload), Op: SyncOpUpsert, PayloadJSON: string(payload)})
}

// ByName resolves a file name within a deck; the lookup name is NFC-normalised exactly like a stored one.
func (s *MediaNameStore) ByName(ctx context.Context, deckID uint64, name string) (*MediaName, error) {
	var row MediaName
	if err := s.db.WithContext(ctx).Where("deck_id = ? AND name = ?", deckID, normaliseMediaName(name)).
		First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// ListByDeck lists a deck's media names ordered by name.
func (s *MediaNameStore) ListByDeck(ctx context.Context, deckID uint64) ([]MediaName, error) {
	var rows []MediaName
	if err := s.db.WithContext(ctx).Where("deck_id = ?", deckID).
		Order("name ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list media names for deck %d: %w", deckID, err)
	}
	return rows, nil
}

// MediaNoteTypeStore wraps GORM access to the media_note_types table.
type MediaNoteTypeStore struct {
	db *gorm.DB
}

// NewMediaNoteTypeStore builds the note type media reference store.
func NewMediaNoteTypeStore(db *gorm.DB) *MediaNoteTypeStore { return &MediaNoteTypeStore{db: db} }

// Replace sets the media names a note type's templates and CSS refer to, replacing the previous set as a whole.
//
// The reference set is derived data: a caller recomputes it from the templates instead of diffing, so replace is the only
// write. Names are NFC-normalised, de-duplicated and sorted, which makes the stored order and the returned order the same.
// An empty set is legal and clears the rows.
func (s *MediaNoteTypeStore) Replace(ctx context.Context, noteTypeID uint64, names []string) error {
	if noteTypeID == 0 {
		return errors.New("replace note type media: note type is required")
	}
	clean := make([]string, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		n := normaliseMediaName(name)
		if n == "" {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		clean = append(clean, n)
	}
	sort.Strings(clean)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("note_type_id = ?", noteTypeID).Delete(&MediaNoteType{}).Error; err != nil {
			return fmt.Errorf("clear media of note type %d: %w", noteTypeID, err)
		}
		if len(clean) == 0 {
			return nil
		}
		rows := make([]MediaNoteType, 0, len(clean))
		for _, name := range clean {
			rows = append(rows, MediaNoteType{NoteTypeID: noteTypeID, MediaName: name})
		}
		if err := tx.Create(&rows).Error; err != nil {
			return fmt.Errorf("write media of note type %d: %w", noteTypeID, err)
		}
		return nil
	})
}

// List returns a note type's media names ordered by name.
func (s *MediaNoteTypeStore) List(ctx context.Context, noteTypeID uint64) ([]string, error) {
	var names []string
	if err := s.db.WithContext(ctx).Model(&MediaNoteType{}).
		Where("note_type_id = ?", noteTypeID).
		Order("media_name ASC").Pluck("media_name", &names).Error; err != nil {
		return nil, fmt.Errorf("list media of note type %d: %w", noteTypeID, err)
	}
	return names, nil
}

// deckReferencedMediaHashes uses both reference indexes so the estimate and
// preload use the same set of local blobs.
const deckReferencedMediaHashes = `
	SELECT refs.media_sha AS sha256
	FROM media_notes AS refs
	JOIN notes ON notes.id = refs.note_id
	WHERE notes.deck_id = ? AND notes.deleted_at IS NULL
	UNION
	SELECT names.sha256
	FROM media_note_types AS refs
	JOIN note_types AS types ON types.id = refs.note_type_id
	JOIN media_names AS names ON names.deck_id = types.deck_id AND names.name = refs.media_name
	WHERE types.deck_id = ?
`

// DeckReferencedMediaBytes counts each referenced blob once, regardless of aliases.
func (s *MediaNameStore) DeckReferencedMediaBytes(ctx context.Context, deckID uint64) (int64, error) {
	var size int64
	err := s.db.WithContext(ctx).Raw(`
		SELECT COALESCE(SUM(media.bytes), 0)
		FROM media
		JOIN (`+deckReferencedMediaHashes+`) AS blobs ON blobs.sha256 = media.sha256
	`, deckID, deckID).Scan(&size).Error
	if err != nil {
		return 0, fmt.Errorf("sum referenced media for deck %d: %w", deckID, err)
	}
	return size, nil
}

// DeckReferencesMedia checks the deck's live note and type indexes without enumerating the whole manifest.
func (s *MediaNameStore) DeckReferencesMedia(ctx context.Context, deckID uint64, sha string) (bool, error) {
	var count int64
	err := s.db.WithContext(ctx).Raw(`SELECT COUNT(*) FROM (`+deckReferencedMediaHashes+`) AS blobs WHERE blobs.sha256 = ?`, deckID, deckID, sha).Scan(&count).Error
	return count > 0, err
}

// DeckReferencedMediaVersions lists every referenced alias with its current content hash.
// An alias can keep its name after a file is replaced, so names alone cannot validate the cache.
func (s *MediaNameStore) DeckReferencedMediaVersions(ctx context.Context, deckID uint64) ([]MediaName, error) {
	files := []MediaName{}
	err := s.db.WithContext(ctx).Raw(`
		SELECT names.name, names.sha256
		FROM media_names AS names
		JOIN media ON media.sha256 = names.sha256
		JOIN (`+deckReferencedMediaHashes+`) AS blobs ON blobs.sha256 = names.sha256
		WHERE names.deck_id = ?
		ORDER BY names.name
	`, deckID, deckID, deckID).Scan(&files).Error
	if err != nil {
		return nil, fmt.Errorf("list referenced media versions for deck %d: %w", deckID, err)
	}
	return files, nil
}
