package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type syncChangesKey struct{}

type syncWriteOptions struct {
	deviceID    string
	operationID string
	baseVersion string
}

// WithSyncChanges enables incremental change recording for content and progress
// writes made with ctx. The central server opts in at its authenticated write
// boundary. Local replicas deliberately do not opt in because their writes are
// not changes to the central stream.
func WithSyncChanges(ctx context.Context, deviceID string) context.Context {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		deviceID = SyncServerDeviceID
	}
	return context.WithValue(ctx, syncChangesKey{}, syncWriteOptions{deviceID: deviceID})
}

// WithSyncOperation makes the next change recorded in this context reuse the
// authenticated client's operation identity. The push handler calls this only
// after checking that the operation has not already been applied.
func WithSyncOperation(ctx context.Context, deviceID, operationID, baseVersion string) context.Context {
	return context.WithValue(ctx, syncChangesKey{}, syncWriteOptions{
		deviceID: deviceID, operationID: operationID, baseVersion: baseVersion,
	})
}

// SyncDeviceForKey derives a non-secret device identifier from an API key's
// public id. The plaintext key is never accepted or retained by sync storage.
func SyncDeviceForKey(publicID string) string {
	sum := sha256.Sum256([]byte("engram-sync-key\x00" + strings.TrimSpace(publicID)))
	return "api-key:" + hex.EncodeToString(sum[:16])
}

func syncDeviceFromContext(ctx context.Context) (string, bool) {
	options, ok := ctx.Value(syncChangesKey{}).(syncWriteOptions)
	return options.deviceID, ok && options.deviceID != ""
}

// appendSyncChange records one business change when incremental recording is
// enabled for the context. A server write gets a fresh operation id; client
// retry identity is supplied by the incremental push path once it is exposed.
func appendSyncChange(ctx context.Context, tx *gorm.DB, in SyncChangeInput) error {
	options, ok := ctx.Value(syncChangesKey{}).(syncWriteOptions)
	if !ok || options.deviceID == "" {
		return nil
	}
	in.DeviceID = options.deviceID
	if options.operationID != "" {
		in.OperationID = options.operationID
		in.BaseVersion = options.baseVersion
	} else {
		in.OperationID = uuid.NewString()
	}
	if _, _, err := NewSyncStore(tx).RecordChange(ctx, tx, in); err != nil {
		return fmt.Errorf("record sync change: %w", err)
	}
	return nil
}

func syncDeleteVersion(publicID, previousVersion string) string {
	sum := sha256.Sum256([]byte("engram-sync-delete\x00" + publicID + "\x00" + previousVersion))
	return hex.EncodeToString(sum[:])
}

func syncContentVersion(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

type noteSyncPayload struct {
	NoteTypeID     string            `json:"note_type_id"`
	Fields         json.RawMessage   `json:"fields"`
	MarkdownFields map[string]string `json:"markdown_fields,omitempty"`
	Tags           []string          `json:"tags"`
	SourceURL      *string           `json:"source_url,omitempty"`
	Extra          json.RawMessage   `json:"extra,omitempty"`
}

func noteSyncPayloadJSON(n *Note, nt *NoteType) (string, error) {
	if !json.Valid([]byte(n.FieldsJSON)) {
		return "", fmt.Errorf("note %s has invalid fields JSON", n.PublicID)
	}
	payload := noteSyncPayload{
		NoteTypeID:     nt.PublicID,
		Fields:         json.RawMessage(n.FieldsJSON),
		MarkdownFields: MarkdownFieldSources(n.MarkdownFieldsJSON),
		Tags:           TagsOrEmpty(n.TagsJSON),
		SourceURL:      n.SourceURL,
	}
	if len(payload.MarkdownFields) == 0 {
		payload.MarkdownFields = nil
	}
	if n.ExtraJSON != nil {
		extra := strings.TrimSpace(*n.ExtraJSON)
		if extra != "" && extra != "null" {
			if !json.Valid([]byte(extra)) {
				return "", fmt.Errorf("note %s has invalid extra JSON", n.PublicID)
			}
			payload.Extra = json.RawMessage(extra)
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode note sync payload: %w", err)
	}
	return string(raw), nil
}

// NoteSyncSnapshot returns the canonical content payload and revision for a
// note. Sync handlers use the same representation for changes and conflicts.
func NoteSyncSnapshot(n *Note, nt *NoteType) (payload, version string, err error) {
	payload, err = noteSyncPayloadJSON(n, nt)
	if err != nil {
		return "", "", err
	}
	return payload, NoteRevision(n, nt), nil
}

func recordNoteUpsertTx(ctx context.Context, tx *gorm.DB, noteID uint64) error {
	if _, ok := syncDeviceFromContext(ctx); !ok {
		return nil
	}
	var n Note
	if err := tx.WithContext(ctx).First(&n, "id = ?", noteID).Error; err != nil {
		return fmt.Errorf("load note %d for sync: %w", noteID, err)
	}
	if n.NoteTypeID == nil {
		return fmt.Errorf("note %d has no note type for sync", noteID)
	}
	var nt NoteType
	if err := tx.WithContext(ctx).First(&nt, "id = ?", *n.NoteTypeID).Error; err != nil {
		return fmt.Errorf("load note type for note %d sync: %w", noteID, err)
	}
	payload, err := noteSyncPayloadJSON(&n, &nt)
	if err != nil {
		return err
	}
	return appendSyncChange(ctx, tx, SyncChangeInput{
		DeckID: n.DeckID, Stream: SyncStreamContent, UserID: 0,
		Entity: SyncEntityNote, EntityID: n.PublicID,
		Version: NoteRevision(&n, &nt), Op: SyncOpUpsert, PayloadJSON: payload,
	})
}

type noteSyncTombstone struct {
	deckID   uint64
	publicID string
	version  string
}

func prepareNoteTombstones(ctx context.Context, tx *gorm.DB, noteIDs []uint64) ([]noteSyncTombstone, error) {
	if _, ok := syncDeviceFromContext(ctx); !ok || len(noteIDs) == 0 {
		return nil, nil
	}
	var notes []Note
	if err := tx.WithContext(ctx).Where("id IN ?", noteIDs).Find(&notes).Error; err != nil {
		return nil, fmt.Errorf("load notes for sync deletion: %w", err)
	}
	out := make([]noteSyncTombstone, 0, len(notes))
	for i := range notes {
		n := &notes[i]
		if n.NoteTypeID == nil {
			return nil, fmt.Errorf("note %s has no note type for sync deletion", n.PublicID)
		}
		var nt NoteType
		if err := tx.WithContext(ctx).First(&nt, "id = ?", *n.NoteTypeID).Error; err != nil {
			return nil, fmt.Errorf("load note type for note %s sync deletion: %w", n.PublicID, err)
		}
		previous := NoteRevision(n, &nt)
		out = append(out, noteSyncTombstone{
			deckID: n.DeckID, publicID: n.PublicID,
			version: syncDeleteVersion(n.PublicID, previous),
		})
	}
	return out, nil
}

func recordNoteTombstones(ctx context.Context, tx *gorm.DB, tombstones []noteSyncTombstone) error {
	for _, tombstone := range tombstones {
		if err := appendSyncChange(ctx, tx, SyncChangeInput{
			DeckID: tombstone.deckID, Stream: SyncStreamContent, UserID: 0,
			Entity: SyncEntityNote, EntityID: tombstone.publicID,
			Version: tombstone.version, Op: SyncOpDelete, PayloadJSON: `{"deleted":true}`,
		}); err != nil {
			return err
		}
	}
	return nil
}

type noteTypeSyncPayload struct {
	Name   string          `json:"name"`
	Config json.RawMessage `json:"config"`
}

func noteTypeSyncPayloadJSON(nt *NoteType) (string, error) {
	if !json.Valid([]byte(nt.ConfigJSON)) {
		return "", fmt.Errorf("note type %s has invalid config JSON", nt.PublicID)
	}
	raw, err := json.Marshal(noteTypeSyncPayload{Name: nt.Name, Config: json.RawMessage(nt.ConfigJSON)})
	if err != nil {
		return "", fmt.Errorf("encode note type sync payload: %w", err)
	}
	return string(raw), nil
}

func recordNoteTypeUpsertTx(ctx context.Context, tx *gorm.DB, noteTypeID uint64) error {
	if _, ok := syncDeviceFromContext(ctx); !ok {
		return nil
	}
	var nt NoteType
	if err := tx.WithContext(ctx).First(&nt, "id = ?", noteTypeID).Error; err != nil {
		return fmt.Errorf("load note type %d for sync: %w", noteTypeID, err)
	}
	payload, err := noteTypeSyncPayloadJSON(&nt)
	if err != nil {
		return err
	}
	return appendSyncChange(ctx, tx, SyncChangeInput{
		DeckID: nt.DeckID, Stream: SyncStreamContent, UserID: 0,
		Entity: SyncEntityNoteType, EntityID: nt.PublicID,
		Version: strconv.Itoa(nt.Version), Op: SyncOpUpsert, PayloadJSON: payload,
	})
}

func recordNoteTypeDeleteTx(ctx context.Context, tx *gorm.DB, nt *NoteType) error {
	if nt == nil {
		return errors.New("record note type deletion: note type is required")
	}
	return appendSyncChange(ctx, tx, SyncChangeInput{
		DeckID: nt.DeckID, Stream: SyncStreamContent, UserID: 0,
		Entity: SyncEntityNoteType, EntityID: nt.PublicID,
		Version: syncDeleteVersion(nt.PublicID, strconv.Itoa(nt.Version)),
		Op:      SyncOpDelete, PayloadJSON: `{"deleted":true}`,
	})
}

type reviewSyncPayload struct {
	Action          string          `json:"action"`
	CardID          string          `json:"card_id"`
	ReviewID        string          `json:"review_id"`
	Rating          int             `json:"rating"`
	GradeSource     string          `json:"grade_source"`
	GradeDetail     json.RawMessage `json:"grade_detail,omitempty"`
	ReviewedAt      time.Time       `json:"reviewed_at"`
	ReviewDay       string          `json:"review_day"`
	ElapsedMS       *int            `json:"elapsed_ms,omitempty"`
	DurationDays    *float64        `json:"duration_days,omitempty"`
	StateBefore     int             `json:"state_before"`
	StepIndexBefore *int            `json:"step_index_before,omitempty"`
	DueBefore       *time.Time      `json:"due_before,omitempty"`
	ScheduledDays   *int            `json:"scheduled_days,omitempty"`
	IntervalDays    *float64        `json:"interval_days,omitempty"`
	Stability       *float64        `json:"stability,omitempty"`
	Difficulty      *float64        `json:"difficulty,omitempty"`
}

func reviewPayload(review *Review, cardPublicID, action string) (reviewSyncPayload, error) {
	payload := reviewSyncPayload{
		Action: action, CardID: cardPublicID, ReviewID: review.PublicID,
		Rating: review.Rating, GradeSource: review.GradeSource,
		ReviewedAt: review.ReviewedAt.UTC(), ReviewDay: review.ReviewDay,
		ElapsedMS: review.ElapsedMS, DurationDays: review.DurationDays,
		StateBefore: review.StateBefore, StepIndexBefore: review.StepIndexBefore,
		DueBefore: review.DueBefore, ScheduledDays: review.ScheduledDays,
		IntervalDays: review.IntervalDays, Stability: review.Stability,
		Difficulty: review.Difficulty,
	}
	if review.DueBefore != nil {
		due := review.DueBefore.UTC()
		payload.DueBefore = &due
	}
	if review.GradeDetailJSON != nil && strings.TrimSpace(*review.GradeDetailJSON) != "" {
		raw := strings.TrimSpace(*review.GradeDetailJSON)
		if !json.Valid([]byte(raw)) {
			return reviewSyncPayload{}, fmt.Errorf("review %s has invalid grade detail JSON", review.PublicID)
		}
		payload.GradeDetail = json.RawMessage(raw)
	}
	return payload, nil
}

// recordReviewChangeTx appends one submitted review to its owner's personal
// progress stream. The review row and this change commit in the same tx.
func recordReviewChangeTx(ctx context.Context, tx *gorm.DB, review *Review, action string) error {
	if _, ok := syncDeviceFromContext(ctx); !ok {
		return nil
	}
	var card Card
	if err := tx.WithContext(ctx).Unscoped().First(&card, "id = ?", review.CardID).Error; err != nil {
		return fmt.Errorf("load card %d for review sync: %w", review.CardID, err)
	}
	var note Note
	if err := tx.WithContext(ctx).Unscoped().First(&note, "id = ?", card.NoteID).Error; err != nil {
		return fmt.Errorf("load note %d for review sync: %w", card.NoteID, err)
	}
	payload, err := reviewPayload(review, card.PublicID, action)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode review sync payload: %w", err)
	}
	return appendSyncChange(ctx, tx, SyncChangeInput{
		DeckID: note.DeckID, Stream: SyncStreamProgress, UserID: review.UserID,
		Entity: SyncEntityReview, EntityID: review.PublicID,
		Version: syncContentVersion(raw), Op: SyncOpUpsert, PayloadJSON: string(raw),
	})
}

// RecordReviewChange records a submitted review in the authenticated write's
// personal progress stream. It is a no-op when incremental recording is off.
func RecordReviewChange(ctx context.Context, tx *gorm.DB, review *Review) error {
	return recordReviewChangeTx(ctx, tx, review, "submit")
}

// RecordReviewUndo records an undo as a compensating progress event. Progress
// streams never use delete tombstones because review history is reconstructable
// and an undo must remain ordered with submissions from other devices.
func RecordReviewUndo(ctx context.Context, tx *gorm.DB, review *Review) error {
	return recordReviewChangeTx(ctx, tx, review, "undo")
}
