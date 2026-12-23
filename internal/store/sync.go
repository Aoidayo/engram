package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Sync streams separate shared deck content from each account's private progress.
const (
	SyncStreamContent  = "content"
	SyncStreamProgress = "progress"

	SyncOpUpsert = "upsert"
	SyncOpDelete = "delete"

	SyncEntityNote     = "note"
	SyncEntityNoteType = "note_type"
	SyncEntityMedia    = "media"
	SyncEntityReview   = "review"

	// SyncServerDeviceID identifies changes that did not originate from a paired client.
	SyncServerDeviceID = "server"
	// SyncResolutionDeviceID identifies the stream event that publishes a completed resolution.
	SyncResolutionDeviceID = "server:conflict-resolution"

	SyncChangeDefaultPageSize = 100
	SyncChangeMaxPageSize     = 200
)

var (
	// ErrSyncInputInvalid reports a malformed scope, entity, operation or payload.
	ErrSyncInputInvalid = errors.New("invalid sync input")
	// ErrSyncOperationConflict reports reuse of an operation id with different content.
	ErrSyncOperationConflict = errors.New("sync operation id reused with different content")
	// ErrSyncCursorInvalid reports a cursor outside the committed range of its stream.
	ErrSyncCursorInvalid = errors.New("sync cursor is invalid for this stream")
)

// SyncStream holds the latest committed sequence number of one sync stream.
// Incrementing it in the same transaction as the change serializes writers and prevents
// a reader from observing a later sequence before an earlier one commits.
type SyncStream struct {
	DeckID    uint64    `gorm:"primaryKey;autoIncrement:false" json:"deck_id"`
	Stream    string    `gorm:"primaryKey;size:16" json:"stream"`
	UserID    uint64    `gorm:"primaryKey;autoIncrement:false" json:"user_id"`
	Seq       uint64    `gorm:"not null;default:0" json:"seq"`
	UpdatedAt time.Time `gorm:"not null" json:"updated_at"`
}

func (SyncStream) TableName() string { return "sync_streams" }

// SyncChange is one durable change in a deck or personal progress stream.
// (DeviceID, OperationID) makes client retries idempotent within the source device.
type SyncChange struct {
	ID       uint64 `gorm:"primaryKey" json:"-"`
	DeckID   uint64 `gorm:"not null;uniqueIndex:idx_sync_changes_cursor,priority:1" json:"deck_id"`
	Stream   string `gorm:"not null;size:16;uniqueIndex:idx_sync_changes_cursor,priority:2" json:"stream"`
	UserID   uint64 `gorm:"not null;default:0;uniqueIndex:idx_sync_changes_cursor,priority:3" json:"user_id"`
	Seq      uint64 `gorm:"not null;uniqueIndex:idx_sync_changes_cursor,priority:4" json:"seq"`
	Entity   string `gorm:"not null;size:32;index:idx_sync_changes_entity,priority:1" json:"entity"`
	EntityID string `gorm:"not null;size:128;index:idx_sync_changes_entity,priority:2" json:"entity_id"`
	Version  string `gorm:"not null;size:128" json:"version"`
	// BaseVersion is the version the writer expected before applying this change.
	// Creates and server-originated writes leave it empty.
	BaseVersion string    `gorm:"not null;default:'';size:128" json:"base_version"`
	Op          string    `gorm:"not null;size:16" json:"op"`
	PayloadJSON string    `gorm:"column:payload_json;type:text;not null" json:"payload_json"`
	DeviceID    string    `gorm:"not null;size:128;uniqueIndex:idx_sync_changes_operation,priority:1" json:"device_id"`
	OperationID string    `gorm:"not null;size:36;uniqueIndex:idx_sync_changes_operation,priority:2" json:"operation_id"`
	CreatedAt   time.Time `gorm:"not null;index:idx_sync_changes_created_at" json:"created_at"`
}

func (SyncChange) TableName() string { return "sync_changes" }

// SyncState is the last stream position acknowledged for one account and authenticated device.
type SyncState struct {
	UserID        uint64     `gorm:"primaryKey;autoIncrement:false" json:"user_id"`
	DeviceID      string     `gorm:"primaryKey;size:128" json:"device_id"`
	DeckID        uint64     `gorm:"primaryKey;autoIncrement:false" json:"deck_id"`
	Stream        string     `gorm:"primaryKey;size:16" json:"stream"`
	AckSeq        uint64     `gorm:"not null;default:0" json:"ack_seq"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	UpdatedAt     time.Time  `gorm:"not null" json:"updated_at"`
}

func (SyncState) TableName() string { return "sync_state" }

// SyncConflict preserves both sides when a conditional client update cannot be applied.
type SyncConflict struct {
	ID             uint64     `gorm:"primaryKey" json:"id"`
	UserID         uint64     `gorm:"not null;index:idx_sync_conflicts_lookup,priority:1" json:"user_id"`
	DeckID         uint64     `gorm:"not null;index:idx_sync_conflicts_lookup,priority:2" json:"deck_id"`
	Stream         string     `gorm:"not null;size:16;index:idx_sync_conflicts_lookup,priority:3" json:"stream"`
	Entity         string     `gorm:"not null;size:32;index:idx_sync_conflicts_lookup,priority:4" json:"entity"`
	EntityID       string     `gorm:"not null;size:128;index:idx_sync_conflicts_lookup,priority:5" json:"entity_id"`
	BaseVersion    string     `gorm:"not null;default:'';size:128" json:"base_version"`
	LocalVersion   string     `gorm:"not null;size:128" json:"local_version"`
	LocalPayload   string     `gorm:"type:text;not null" json:"local_payload"`
	BasePayload    string     `gorm:"type:text;not null;default:''" json:"base_payload,omitempty"`
	RemoteVersion  string     `gorm:"not null;size:128" json:"remote_version"`
	RemotePayload  string     `gorm:"type:text;not null" json:"remote_payload"`
	ResolvedAt     *time.Time `gorm:"index:idx_sync_conflicts_resolved_at" json:"resolved_at,omitempty"`
	ResolutionJSON string     `gorm:"type:text" json:"-"`
	DeviceID       string     `gorm:"not null;default:'';size:128;index:idx_sync_conflicts_operation,priority:1" json:"device_id"`
	OperationID    string     `gorm:"not null;default:'';size:36;index:idx_sync_conflicts_operation,priority:2" json:"operation_id"`
	CreatedAt      time.Time  `gorm:"not null" json:"created_at"`
	UpdatedAt      time.Time  `gorm:"not null" json:"updated_at"`
}

func (SyncConflict) TableName() string { return "sync_conflicts" }

// SyncChangeInput is the validated content of one append request.
type SyncChangeInput struct {
	DeckID      uint64
	Stream      string
	UserID      uint64
	Entity      string
	EntityID    string
	Version     string
	BaseVersion string
	Op          string
	PayloadJSON string
	DeviceID    string
	OperationID string
}

// SyncChangePage is a bounded read from one committed stream range.
type SyncChangePage struct {
	Changes   []SyncChange
	NextSeq   uint64
	Highwater uint64
	HasMore   bool
}

// SyncAck advances one device's acknowledged position in a stream.
type SyncAck struct {
	// UserID identifies the stream owner for validation: zero for content,
	// account id for progress.
	UserID uint64
	// AccountUserID is the authenticated account whose device acknowledgement is stored.
	// When zero it defaults to UserID for compatibility with storage-level callers.
	AccountUserID uint64
	DeviceID      string
	DeckID        uint64
	Stream        string
	Seq           uint64
	At            time.Time
}

// SyncStore contains the transactional primitives used by the incremental sync service.
type SyncStore struct {
	db *gorm.DB
}

func NewSyncStore(db *gorm.DB) *SyncStore { return &SyncStore{db: db} }

func validateSyncScope(deckID uint64, stream string, userID uint64) error {
	if deckID == 0 {
		return fmt.Errorf("%w: deck is required", ErrSyncInputInvalid)
	}
	switch stream {
	case SyncStreamContent:
		if userID != 0 {
			return fmt.Errorf("%w: content stream cannot belong to a user", ErrSyncInputInvalid)
		}
	case SyncStreamProgress:
		if userID == 0 {
			return fmt.Errorf("%w: progress stream requires a user", ErrSyncInputInvalid)
		}
	default:
		return fmt.Errorf("%w: unknown stream", ErrSyncInputInvalid)
	}
	return nil
}

func validateSyncEntity(stream, entity string) error {
	ok := false
	switch stream {
	case SyncStreamContent:
		ok = entity == SyncEntityNote || entity == SyncEntityNoteType || entity == SyncEntityMedia
	case SyncStreamProgress:
		ok = entity == SyncEntityReview
	}
	if !ok {
		return fmt.Errorf("%w: entity does not belong to stream", ErrSyncInputInvalid)
	}
	return nil
}

func normalizeSyncPayload(op, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("%w: payload is required", ErrSyncInputInvalid)
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var object map[string]any
	if err := dec.Decode(&object); err != nil || object == nil {
		return "", fmt.Errorf("%w: payload must be a JSON object", ErrSyncInputInvalid)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("%w: payload has trailing content", ErrSyncInputInvalid)
	}
	if op == SyncOpDelete {
		deleted, ok := object["deleted"].(bool)
		if len(object) != 1 || !ok || !deleted {
			return "", fmt.Errorf("%w: delete payload must be {\"deleted\":true}", ErrSyncInputInvalid)
		}
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		return "", fmt.Errorf("%w: payload cannot be encoded", ErrSyncInputInvalid)
	}
	return string(encoded), nil
}

func normalizeSyncChange(in SyncChangeInput) (SyncChangeInput, error) {
	if err := validateSyncScope(in.DeckID, in.Stream, in.UserID); err != nil {
		return SyncChangeInput{}, err
	}
	in.Entity = strings.TrimSpace(in.Entity)
	if err := validateSyncEntity(in.Stream, in.Entity); err != nil {
		return SyncChangeInput{}, err
	}
	in.EntityID = strings.TrimSpace(in.EntityID)
	if in.EntityID == "" || len(in.EntityID) > 128 {
		return SyncChangeInput{}, fmt.Errorf("%w: invalid entity id", ErrSyncInputInvalid)
	}
	in.Version = strings.TrimSpace(in.Version)
	if in.Version == "" || len(in.Version) > 128 {
		return SyncChangeInput{}, fmt.Errorf("%w: invalid version", ErrSyncInputInvalid)
	}
	in.BaseVersion = strings.TrimSpace(in.BaseVersion)
	if len(in.BaseVersion) > 128 {
		return SyncChangeInput{}, fmt.Errorf("%w: invalid base version", ErrSyncInputInvalid)
	}
	if in.Op != SyncOpUpsert && in.Op != SyncOpDelete {
		return SyncChangeInput{}, fmt.Errorf("%w: unknown operation", ErrSyncInputInvalid)
	}
	if in.Op == SyncOpDelete && in.Stream == SyncStreamProgress {
		return SyncChangeInput{}, fmt.Errorf("%w: progress events are append-only", ErrSyncInputInvalid)
	}
	payload, err := normalizeSyncPayload(in.Op, in.PayloadJSON)
	if err != nil {
		return SyncChangeInput{}, err
	}
	in.PayloadJSON = payload
	in.DeviceID = strings.TrimSpace(in.DeviceID)
	if in.DeviceID == "" || len(in.DeviceID) > 128 {
		return SyncChangeInput{}, fmt.Errorf("%w: invalid device id", ErrSyncInputInvalid)
	}
	in.OperationID = strings.TrimSpace(in.OperationID)
	parsed, err := uuid.Parse(in.OperationID)
	if err != nil {
		return SyncChangeInput{}, fmt.Errorf("%w: operation id must be a UUID", ErrSyncInputInvalid)
	}
	in.OperationID = parsed.String()
	return in, nil
}

func sameSyncOperation(row SyncChange, in SyncChangeInput) bool {
	return row.DeckID == in.DeckID && row.Stream == in.Stream && row.UserID == in.UserID &&
		row.Entity == in.Entity && row.EntityID == in.EntityID && row.Version == in.Version &&
		row.BaseVersion == in.BaseVersion &&
		row.Op == in.Op && row.PayloadJSON == in.PayloadJSON &&
		row.DeviceID == in.DeviceID && row.OperationID == in.OperationID
}

// RecordChange appends one change and advances its stream in the caller's transaction.
// Passing a nil transaction creates a transaction for this append alone.
// The duplicate result is true only when the same device resends an identical operation.
func (s *SyncStore) RecordChange(ctx context.Context, tx *gorm.DB, in SyncChangeInput) (SyncChange, bool, error) {
	in, err := normalizeSyncChange(in)
	if err != nil {
		return SyncChange{}, false, err
	}
	if tx == nil {
		var out SyncChange
		var duplicate bool
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var e error
			out, duplicate, e = s.RecordChange(ctx, tx, in)
			return e
		})
		return out, duplicate, err
	}
	var existing SyncChange
	err = tx.WithContext(ctx).Where("device_id = ? AND operation_id = ?", in.DeviceID, in.OperationID).Take(&existing).Error
	if err == nil {
		if !sameSyncOperation(existing, in) {
			return SyncChange{}, false, ErrSyncOperationConflict
		}
		return existing, true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return SyncChange{}, false, fmt.Errorf("load sync operation: %w", err)
	}
	now := time.Now().UTC()
	counter := SyncStream{DeckID: in.DeckID, Stream: in.Stream, UserID: in.UserID, UpdatedAt: now}
	if err := tx.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&counter).Error; err != nil {
		return SyncChange{}, false, fmt.Errorf("create sync stream: %w", err)
	}
	query := tx.WithContext(ctx).Where("deck_id = ? AND stream = ? AND user_id = ?", in.DeckID, in.Stream, in.UserID)
	if tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.Take(&counter).Error; err != nil {
		return SyncChange{}, false, fmt.Errorf("lock sync stream: %w", err)
	}
	next := counter.Seq + 1
	if err := tx.WithContext(ctx).Model(&SyncStream{}).
		Where("deck_id = ? AND stream = ? AND user_id = ?", in.DeckID, in.Stream, in.UserID).
		Updates(map[string]any{"seq": next, "updated_at": now}).Error; err != nil {
		return SyncChange{}, false, fmt.Errorf("advance sync stream: %w", err)
	}
	change := SyncChange{
		DeckID: in.DeckID, Stream: in.Stream, UserID: in.UserID, Seq: next,
		Entity: in.Entity, EntityID: in.EntityID, Version: in.Version, BaseVersion: in.BaseVersion, Op: in.Op,
		PayloadJSON: in.PayloadJSON, DeviceID: in.DeviceID, OperationID: in.OperationID,
		CreatedAt: now,
	}
	if err := tx.WithContext(ctx).Create(&change).Error; err != nil {
		return SyncChange{}, false, fmt.Errorf("create sync change: %w", err)
	}
	return change, false, nil
}

// FindOperation returns the already committed change for a device operation.
// Callers must check it before applying business writes so a response-loss retry
// cannot mutate the entity a second time.
func (s *SyncStore) FindOperation(ctx context.Context, tx *gorm.DB, deviceID, operationID string) (*SyncChange, error) {
	query := s.db
	if tx != nil {
		query = tx
	}
	var change SyncChange
	if err := query.WithContext(ctx).Where("device_id = ? AND operation_id = ?", deviceID, operationID).
		Take(&change).Error; err != nil {
		return nil, err
	}
	return &change, nil
}

// SyncOperationMatches reports whether a retried request describes the same
// logical operation as a committed change. Version is the resulting entity
// version and is deliberately excluded: the request carries the base version
// that was expected before the successful write.
func SyncOperationMatches(existing SyncChange, requested SyncChangeInput) (bool, error) {
	requested, err := normalizeSyncChange(requested)
	if err != nil {
		return false, err
	}
	return existing.DeckID == requested.DeckID && existing.Stream == requested.Stream &&
		existing.UserID == requested.UserID && existing.Entity == requested.Entity &&
		existing.EntityID == requested.EntityID && existing.BaseVersion == requested.BaseVersion &&
		existing.Op == requested.Op && existing.PayloadJSON == requested.PayloadJSON &&
		existing.DeviceID == requested.DeviceID && existing.OperationID == requested.OperationID, nil
}

// SyncConflictInput preserves both sides of a conditional push that could not
// be applied. DeviceID and OperationID make repeated conflict responses
// idempotent for the same client operation.
type SyncConflictInput struct {
	UserID        uint64
	DeckID        uint64
	Stream        string
	Entity        string
	EntityID      string
	BaseVersion   string
	LocalVersion  string
	LocalPayload  string
	BasePayload   string
	RemoteVersion string
	RemotePayload string
	DeviceID      string
	OperationID   string
}

// FindOperationConflict returns the conflict previously recorded for a device operation.
func (s *SyncStore) FindOperationConflict(ctx context.Context, tx *gorm.DB, deviceID, operationID string) (*SyncConflict, error) {
	if strings.TrimSpace(operationID) == "" {
		return nil, gorm.ErrRecordNotFound
	}
	query := s.db
	if tx != nil {
		query = tx
	}
	var conflict SyncConflict
	if err := query.WithContext(ctx).Where("device_id = ? AND operation_id = ?", deviceID, operationID).
		Take(&conflict).Error; err != nil {
		return nil, err
	}
	return &conflict, nil
}

// PayloadAtVersion returns the last durable payload for one entity revision.
func (s *SyncStore) PayloadAtVersion(ctx context.Context, tx *gorm.DB, deckID uint64, stream string, userID uint64, entity, entityID, version string) (string, error) {
	var row SyncChange
	err := tx.WithContext(ctx).Where("deck_id = ? AND stream = ? AND user_id = ? AND entity = ? AND entity_id = ? AND version = ?", deckID, stream, userID, entity, entityID, version).Order("seq DESC").First(&row).Error
	if err != nil {
		return "", err
	}
	return row.PayloadJSON, nil
}

// SyncConflictMatches reports whether a retry describes the same rejected operation
// that produced the stored conflict.
func SyncConflictMatches(existing SyncConflict, requested SyncChangeInput) (bool, error) {
	requested, err := normalizeSyncChange(requested)
	if err != nil {
		return false, err
	}
	return existing.DeckID == requested.DeckID &&
		existing.Stream == requested.Stream && existing.Entity == requested.Entity &&
		existing.EntityID == requested.EntityID && existing.BaseVersion == requested.BaseVersion &&
		existing.LocalPayload == requested.PayloadJSON && existing.DeviceID == requested.DeviceID &&
		existing.OperationID == requested.OperationID, nil
}

// SaveConflict stores one unresolved conflict inside the caller's transaction.
func (s *SyncStore) SaveConflict(ctx context.Context, tx *gorm.DB, in SyncConflictInput) (*SyncConflict, error) {
	if tx == nil {
		return nil, fmt.Errorf("%w: conflict transaction is required", ErrSyncInputInvalid)
	}
	if in.DeckID == 0 || (in.Stream != SyncStreamContent && in.Stream != SyncStreamProgress) {
		return nil, fmt.Errorf("%w: invalid conflict scope", ErrSyncInputInvalid)
	}
	if in.UserID == 0 || in.EntityID == "" {
		return nil, fmt.Errorf("%w: conflict identity is incomplete", ErrSyncInputInvalid)
	}
	localPayload, err := normalizeSyncPayload(SyncOpUpsert, in.LocalPayload)
	if err != nil {
		return nil, err
	}
	basePayload := ""
	if strings.TrimSpace(in.BasePayload) != "" {
		basePayload, err = normalizeSyncPayload(SyncOpUpsert, in.BasePayload)
		if err != nil {
			return nil, err
		}
	}
	remotePayload, err := normalizeSyncPayload(SyncOpUpsert, in.RemotePayload)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	conflict := &SyncConflict{
		UserID: in.UserID, DeckID: in.DeckID, Stream: in.Stream,
		Entity: in.Entity, EntityID: in.EntityID, BaseVersion: in.BaseVersion,
		LocalVersion: in.LocalVersion, LocalPayload: localPayload,
		BasePayload:   basePayload,
		RemoteVersion: in.RemoteVersion, RemotePayload: remotePayload,
		DeviceID: strings.TrimSpace(in.DeviceID), OperationID: strings.TrimSpace(in.OperationID),
		CreatedAt: now, UpdatedAt: now,
	}
	if err := tx.WithContext(ctx).Create(conflict).Error; err != nil {
		return nil, fmt.Errorf("create sync conflict: %w", err)
	}
	return conflict, nil
}

func normalizeSyncLimit(limit int) int {
	if limit <= 0 {
		return SyncChangeDefaultPageSize
	}
	if limit > SyncChangeMaxPageSize {
		return SyncChangeMaxPageSize
	}
	return limit
}

func (s *SyncStore) changesAfter(ctx context.Context, tx *gorm.DB, deckID uint64, stream string, userID uint64, after uint64, limit int) (SyncChangePage, error) {
	if err := validateSyncScope(deckID, stream, userID); err != nil {
		return SyncChangePage{}, err
	}
	limit = normalizeSyncLimit(limit)
	var counter SyncStream
	err := tx.WithContext(ctx).Where("deck_id = ? AND stream = ? AND user_id = ?", deckID, stream, userID).Take(&counter).Error
	var highwater uint64
	if err == nil {
		highwater = counter.Seq
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return SyncChangePage{}, fmt.Errorf("load sync highwater: %w", err)
	}
	if after > highwater {
		return SyncChangePage{}, ErrSyncCursorInvalid
	}
	page := SyncChangePage{Changes: []SyncChange{}, NextSeq: after, Highwater: highwater}
	if after == highwater {
		return page, nil
	}
	if err := tx.WithContext(ctx).
		Where("deck_id = ? AND stream = ? AND user_id = ? AND seq > ? AND seq <= ?", deckID, stream, userID, after, highwater).
		Order("seq ASC").Limit(limit).Find(&page.Changes).Error; err != nil {
		return SyncChangePage{}, fmt.Errorf("load sync changes: %w", err)
	}
	if len(page.Changes) > 0 {
		page.NextSeq = page.Changes[len(page.Changes)-1].Seq
	}
	page.HasMore = page.NextSeq < highwater
	return page, nil
}

// ChangesAfter reads changes in one stream up to a fixed highwater snapshot.
// Passing a nil transaction wraps both reads in one read transaction so the
// highwater and the returned page always describe the same committed range.
func (s *SyncStore) ChangesAfter(ctx context.Context, tx *gorm.DB, deckID uint64, stream string, userID uint64, after uint64, limit int) (SyncChangePage, error) {
	if tx != nil {
		return s.changesAfter(ctx, tx, deckID, stream, userID, after, limit)
	}
	var page SyncChangePage
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var e error
		page, e = s.changesAfter(ctx, tx, deckID, stream, userID, after, limit)
		return e
	})
	return page, err
}

func (s *SyncStore) acknowledge(ctx context.Context, tx *gorm.DB, in SyncAck) (SyncState, error) {
	if err := validateSyncScope(in.DeckID, in.Stream, in.UserID); err != nil {
		return SyncState{}, err
	}
	accountUserID := in.AccountUserID
	if accountUserID == 0 {
		accountUserID = in.UserID
	}
	in.DeviceID = strings.TrimSpace(in.DeviceID)
	if in.DeviceID == "" || len(in.DeviceID) > 128 {
		return SyncState{}, fmt.Errorf("%w: invalid device id", ErrSyncInputInvalid)
	}
	if in.At.IsZero() {
		in.At = time.Now().UTC()
	} else {
		in.At = in.At.UTC()
	}
	var counter SyncStream
	err := tx.WithContext(ctx).Where("deck_id = ? AND stream = ? AND user_id = ?", in.DeckID, in.Stream, in.UserID).Take(&counter).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if in.Seq != 0 {
			return SyncState{}, ErrSyncCursorInvalid
		}
	} else if err != nil {
		return SyncState{}, fmt.Errorf("load sync highwater for ack: %w", err)
	} else if in.Seq > counter.Seq {
		return SyncState{}, ErrSyncCursorInvalid
	}
	query := tx.WithContext(ctx).Where("user_id = ? AND device_id = ? AND deck_id = ? AND stream = ?", accountUserID, in.DeviceID, in.DeckID, in.Stream)
	if tx.Dialector.Name() == "postgres" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var state SyncState
	err = query.Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		at := in.At
		state = SyncState{
			UserID: accountUserID, DeviceID: in.DeviceID, DeckID: in.DeckID, Stream: in.Stream,
			AckSeq: in.Seq, LastSuccessAt: &at, UpdatedAt: in.At,
		}
		if err := tx.WithContext(ctx).Create(&state).Error; err != nil {
			return SyncState{}, fmt.Errorf("create sync state: %w", err)
		}
		return state, nil
	}
	if err != nil {
		return SyncState{}, fmt.Errorf("load sync state: %w", err)
	}
	ack := state.AckSeq
	if in.Seq > ack {
		ack = in.Seq
	}
	at := in.At
	if err := tx.WithContext(ctx).Model(&SyncState{}).
		Where("user_id = ? AND device_id = ? AND deck_id = ? AND stream = ?", accountUserID, in.DeviceID, in.DeckID, in.Stream).
		Updates(map[string]any{"ack_seq": ack, "last_success_at": at, "updated_at": at}).Error; err != nil {
		return SyncState{}, fmt.Errorf("update sync state: %w", err)
	}
	state.AckSeq = ack
	state.LastSuccessAt = &at
	state.UpdatedAt = at
	return state, nil
}

// Acknowledge records a successful pull or push for one device.
// A lower repeated acknowledgement succeeds without moving AckSeq backwards.
func (s *SyncStore) Acknowledge(ctx context.Context, tx *gorm.DB, in SyncAck) (SyncState, error) {
	if tx != nil {
		return s.acknowledge(ctx, tx, in)
	}
	var state SyncState
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var e error
		state, e = s.acknowledge(ctx, tx, in)
		return e
	})
	return state, err
}
