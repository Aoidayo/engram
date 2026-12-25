// Package decksync keeps local replicas separate from ordinary decks.
package decksync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"time"

	"git.nite07.com/nite/engram/internal/store"
	"gorm.io/gorm"
)

type Request struct {
	Address, Key, Deck string
	AllowHTTP          bool
	BoundOnly          bool   `json:"-"`
	LocalUser          string `json:"-"`
}
type Deck struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Downloaded bool   `json:"downloaded"`
	LocalID    string `json:"local_id,omitempty"`
	Native     bool   `json:"native"`
}
type DeckReport struct {
	Mode            string            `json:"mode,omitempty"`
	LocalID         string            `json:"local_id,omitempty"`
	LastSuccess     *time.Time        `json:"last_success,omitempty"`
	FinishedAt      *time.Time        `json:"finished_at,omitempty"`
	LocalCheckpoint *LocalSyncVersion `json:"local_checkpoint,omitempty"`
	ID              string            `json:"id"`
	Status          string            `json:"status"`
	Reason          string            `json:"reason,omitempty"`
	Pulled          int               `json:"pulled"`
	Pushed          int               `json:"pushed"`
	Conflicts       int               `json:"conflicts"`
	Pending         int               `json:"pending"`
	Skipped         int               `json:"skipped"`
}

var ErrDeckUnavailable = errors.New("deck unavailable")
var ErrReplicaUnavailable = errors.New("local replica unavailable")

type Result struct {
	Reports                   []DeckReport `json:"reports,omitempty"`
	MediaConflict             bool
	Pending, Skipped          int
	Decks                     []Deck `json:"decks"`
	Status                    string `json:"status"`
	Pulled, Pushed, Conflicts int
	Legacy                    bool
	ContentOnly               bool
}
type Client struct {
	DB    *gorm.DB
	Media string
}

// LocalSyncVersion tracks committed client edits without comparing sequence numbers
// generated independently by the remote server.
type LocalSyncVersion struct {
	Content  uint64
	Progress uint64
}

func (c Client) LocalSyncVersions(ctx context.Context, user string) (map[string]LocalSyncVersion, error) {
	var rows []struct {
		LocalID string
		LocalSyncVersion
	}
	err := c.DB.WithContext(ctx).Table("decks").
		Select("decks.public_id AS local_id, (COALESCE(content.seq, 0) + COALESCE(decks.tag_order_version, 0)) AS content, COALESCE(progress.seq, 0) AS progress").
		Joins("JOIN users ON users.id = decks.owner_user_id AND users.public_id = ?", user).
		Joins("LEFT JOIN sync_streams AS content ON content.deck_id = decks.id AND content.stream = ? AND content.user_id = 0", store.SyncStreamContent).
		Joins("LEFT JOIN sync_streams AS progress ON progress.deck_id = decks.id AND progress.stream = ? AND progress.user_id = users.id", store.SyncStreamProgress).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	versions := make(map[string]LocalSyncVersion, len(rows))
	for _, row := range rows {
		versions[row.LocalID] = row.LocalSyncVersion
	}
	return versions, nil
}

type RemoteError struct {
	Status, RetryAfter int
	Code               string
}

func (e *RemoteError) Error() string { return fmt.Sprintf("remote status %d", e.Status) }
func stopBatch(err error) bool {
	var remote *RemoteError
	return !errors.As(err, &remote) || remote.Status == 401 || remote.Status == 403 || remote.Status == 429 || remote.Status >= 500
}

type remote struct {
	base, key    string
	ctx          context.Context
	mediaSync    bool
	typeSync     bool
	progressSync bool
	snapshotSync bool
}

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)
var transport = &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (r remote) call(path string, body any, rev string) (*http.Response, error) {
	method := "GET"
	if body != nil {
		method = "PUT"
	}
	return r.callMethod(method, path, body, rev)
}

func (r remote) callMethod(method, path string, body any, rev string) (*http.Response, error) {
	var b bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&b).Encode(body); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(r.ctx, method, r.base+path, &b)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.key)
	if r.mediaSync {
		req.Header.Set("Engram-Sync-Media", "1")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		if rev != "" {
			req.Header.Set("If-Match", `"`+rev+`"`)
		}
	}
	res, err := transport.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		var body struct {
			Error struct{ Code string } `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body)
		res.Body.Close()
		seconds, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		if seconds < 1 {
			seconds = 60
		}
		return nil, &RemoteError{Status: res.StatusCode, RetryAfter: min(seconds, 86400), Code: body.Error.Code}
	}
	return res, nil
}
func (r remote) get(path string, out any) (string, error) {
	res, err := r.call(path, nil, "")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	return res.Header.Get("Engram-Sync-User"), json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(out)
}
func (r remote) getWithProtocol(path string, out any) (string, int, bool, bool, bool, bool, error) {
	res, err := r.call(path, nil, "")
	if err != nil {
		return "", 0, false, false, false, false, err
	}
	defer res.Body.Close()
	protocol := 0
	if res.Header.Get("Engram-Sync-Protocol") == "2" {
		protocol = 2
	}
	return res.Header.Get("Engram-Sync-User"), protocol, res.Header.Get("Engram-Sync-Media") == "1", res.Header.Get("Engram-Sync-Types") == "1", res.Header.Get("Engram-Sync-Progress") == "1", res.Header.Get("Engram-Sync-Snapshot") == "1", json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(out)
}

// Only the private client database contains bindings. No server migration is required.
type binding struct {
	Native             bool
	Key                string `gorm:"primaryKey"`
	LocalID            string
	Baseline           string
	Protocol           int
	TypeInventoryReady bool
}

func (binding) TableName() string { return "client_deck_bindings" }
func digest(v any) string         { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }
func localReplica(db *gorm.DB, publicID string, ownerID uint64) (store.Deck, error) {
	var deck store.Deck
	err := db.Take(&deck, "public_id = ? AND owner_user_id = ?", publicID, ownerID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return deck, ErrReplicaUnavailable
	}
	return deck, err
}

func (c Client) Run(ctx context.Context, q Request) (out Result, err error) {
	base, e := serverBase(q.Address, q.AllowHTTP)
	if e != nil || q.Key == "" {
		return out, errors.New("invalid connection")
	}
	r := remote{base: base, key: q.Key, ctx: ctx}
	db := c.DB.WithContext(ctx)
	var users []store.User
	if e = db.Where("status = ?", "active").Limit(2).Find(&users).Error; e != nil || len(users) != 1 {
		out.Status = "account"
		return out, errors.New("one active local account required")
	}
	user := users[0]
	if q.LocalUser != "" && q.LocalUser != user.PublicID {
		return out, errors.New("local account changed")
	}
	if err = db.AutoMigrate(&binding{}, &syncCursor{}, &syncTypeMap{}, &syncConflict{}, &reviewAck{}, &Answer{}); err != nil {
		return
	}
	var list struct{ Decks []Deck }
	account, protocol, mediaAvailable, typeAvailable, progressAvailable, snapshotAvailable, e := r.getWithProtocol("/decks", &list)
	r.mediaSync = mediaAvailable && protocol >= 2
	r.typeSync = typeAvailable && protocol >= 2
	r.progressSync = progressAvailable && protocol >= 2
	r.snapshotSync = snapshotAvailable && protocol >= 2
	if e != nil {
		return out, e
	}
	out.Legacy = account == ""
	// Legacy deployments have no account identifier. Never reuse a replica across keys.
	if out.Legacy {
		account = "legacy:" + digest(q.Key)
	}
	var link binding
	var targetKey, staleKey string
	found := false
	for _, d := range list.Decks {
		if !idPattern.MatchString(d.ID) {
			continue
		}
		key := digest([]string{r.base, account, user.PublicID, d.ID})
		var row binding
		e = db.Take(&row, "key = ?", key).Error
		if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
			return out, e
		}
		if !out.Legacy && errors.Is(e, gorm.ErrRecordNotFound) {
			legacy := digest([]string{r.base, "legacy:" + digest(q.Key), user.PublicID, d.ID})
			e = db.Take(&row, "key = ?", legacy).Error

			if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
				return out, e
			}
		}
		var missingKey string
		if e == nil {
			_, lookupErr := localReplica(db, row.LocalID, user.ID)
			if errors.Is(lookupErr, ErrReplicaUnavailable) {
				missingKey = row.Key
				row = binding{}
			} else if lookupErr != nil {
				return out, lookupErr
			}
		}
		d.LocalID = row.LocalID
		d.Downloaded = d.LocalID != ""
		d.Native = d.Downloaded && row.Native && !out.Legacy
		out.Decks = append(out.Decks, d)
		if d.ID == q.Deck {
			found = true
			link = row
			targetKey = key
			staleKey = missingKey
			if link.Key == "" {
				link.Key = key
			}
		}
	}
	if q.Deck == "" {
		out.Status = "ready"
		if out.Legacy {
			out.Status = "readonly"
		}
		return
	}
	if !found {
		return out, ErrDeckUnavailable
	}
	if q.BoundOnly && link.LocalID == "" {
		return out, ErrReplicaUnavailable
	}
	// Tag order is shared deck metadata and uses its own version check. Older servers can
	// continue to sync card content without knowing about the metadata endpoint.
	defer func() {
		if err == nil && !out.Legacy && link.LocalID != "" && (out.Status == "downloaded" || out.Status == "synced") {
			err = syncDeckTagOrder(ctx, r, db, user.ID, q.Deck, link.LocalID, &out)
		}
	}()
	path := "/decks/" + q.Deck
	if link.LocalID != "" && (out.Legacy || (!link.Native && protocol < 2)) {
		out.Status = "legacy"
		return
	}
	if link.LocalID != "" && !out.Legacy {
		if link.Protocol >= 2 {
			if protocol < 2 {
				return out, errors.New("server no longer supports incremental sync")
			}
			out.Status = "synced"
			if e = c.runIncremental(ctx, r, user.ID, q.Deck, &link, &out); e != nil {
				return out, e
			}
			return out, nil
		}
		if protocol >= 2 {
			out.Status = "synced"
			if e = c.upgradeLegacyReplica(ctx, r, db, user.ID, q.Deck, targetKey, &link, &out); e != nil {
				return out, e
			}
			if e = c.runIncremental(ctx, r, user.ID, q.Deck, &link, &out); e != nil {
				return out, e
			}
			return out, nil
		}
	}
	notes, types, err := r.snapshot(path, out.Legacy)
	if err != nil {
		return
	}
	initialCursor := ""
	if protocol >= 2 && link.LocalID == "" && !out.Legacy {
		// Capture the high-water mark after the first snapshot. The second
		// snapshot below must match before a protocol-2 baseline is accepted,
		// so the stored cursor and the snapshot describe the same state.
		page, e := r.pullChanges(path, "", 1)
		if e != nil {
			return out, e
		}
		initialCursor = page.Highwater
	}
	if link.LocalID == "" {
		link.Native = !out.Legacy
		if protocol >= 2 && !out.Legacy {
			link.Protocol = 2
			link.TypeInventoryReady = true
		}
	}
	var states []Progress
	if link.Native {
		if _, err = r.get("/sync"+path+"/progress", &states); err != nil {
			return
		}
	}
	if link.LocalID == "" {
		archive := path + "/package?include_media=1"
		if !link.Native {
			archive += "&include_progress=1&include_reviews=1"
		}
		res, e := r.call(archive, nil, "")
		if e != nil {
			return out, e
		}
		defer res.Body.Close()
		f, e := os.CreateTemp("", "engram-download-*")
		if e != nil {
			return out, e
		}
		defer os.Remove(f.Name())
		defer f.Close()
		limit := store.ResolvePackageLimits(ctx, db)
		n, e := io.Copy(f, io.LimitReader(res.Body, limit.MaxPackageBytes+1))
		if e != nil || n > limit.MaxPackageBytes {
			return out, errors.New("download failed or too large")
		}
		if _, e = f.Seek(0, 0); e != nil {
			return out, e
		}
		{
			after, t, e := r.snapshot(path, out.Legacy)
			if e != nil || digest(after) != digest(notes) || digest(t) != digest(types) {
				return out, errors.New("deck changed during download")
			}
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			// Replace a deleted replica's metadata only if the new download commits.
			if staleKey != "" {
				removed := tx.Where("key = ? AND NOT EXISTS (SELECT 1 FROM decks WHERE decks.public_id = client_deck_bindings.local_id AND decks.owner_user_id = ?)", staleKey, user.ID).Delete(&binding{})
				if removed.Error != nil {
					return removed.Error
				}
				if removed.RowsAffected != 1 {
					return errors.New("replica binding changed during download")
				}
				for _, row := range []any{&syncCursor{}, &syncTypeMap{}, &syncConflict{}, &reviewAck{}} {
					if e := tx.Where("binding_key = ?", staleKey).Delete(row).Error; e != nil {
						return e
					}
				}
			}
			report, e := store.NewDeckStore(tx).ImportPackage(ctx, user.ID, f, store.PackageImportOptions{Target: store.PackageTargetNewDeck, OnConflict: "fail", IncludeProgress: !link.Native, MediaRoot: c.Media, Limits: limit})
			if e != nil {
				return e
			}
			if report.ProgressDiscarded || report.StatesDiscarded > 0 || report.ReviewsDiscarded > 0 || report.StatesSkipped+report.CardsSkipped+report.NotesSkipped+report.MediaMissing+report.ProgressSkipped+report.ReviewsSkipped > 0 {
				return errors.New("incomplete package")
			}
			link.LocalID = report.DeckPublicID
			out.Pulled = report.NotesCreated
			for i := range out.Decks {
				if out.Decks[i].ID == q.Deck {
					out.Decks[i].Downloaded = true
					out.Decks[i].LocalID = report.DeckPublicID
					out.Decks[i].Native = link.Native
				}
			}
			if e = bind(ctx, tx, report.DeckID, notes, types, &link, user.ID); e != nil {
				return e
			}
			if link.Protocol >= 2 {
				if e = bindIncrementalBaseline(ctx, tx, &link, report.DeckID, notes, types); e != nil {
					return e
				}
				if e = tx.Create(&syncCursor{BindingKey: link.Key, Stream: store.SyncStreamContent, Cursor: initialCursor}).Error; e != nil {
					return e
				}
			}
			if link.Native {
				if e = progress(r, tx, user.ID, report.DeckID, &link, states, &out, true); e != nil {
					return e
				}
			}
			return tx.Create(&link).Error
		})
		out.Status = "downloaded"
		if out.Legacy {
			out.Status = "legacy"
		}
		return
	}
	var deck store.Deck
	if err = db.Take(&deck, "public_id = ? AND owner_user_id = ?", link.LocalID, user.ID).Error; err != nil {
		return
	}
	out.ContentOnly = !link.Native
	err = reconcile(r, db, user.ID, deck.ID, &link, notes, types, &out)
	if err == nil && link.Native && out.Conflicts == 0 {
		err = progress(r, db, user.ID, deck.ID, &link, states, &out, false)
	}
	return
}
