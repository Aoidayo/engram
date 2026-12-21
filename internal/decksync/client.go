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
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"git.nite07.com/nite/engram/internal/store"
	"gorm.io/gorm"
)

type Request struct {
	Address, Key, Deck string
	AllowHTTP          bool
}
type Deck struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Downloaded bool   `json:"downloaded"`
}
type Result struct {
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
type remote struct {
	base, key string
	ctx       context.Context
}

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)
var transport = &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (r remote) call(path string, body any, rev string) (*http.Response, error) {
	method := "GET"
	var b bytes.Buffer
	if body != nil {
		method = "PUT"
		if err := json.NewEncoder(&b).Encode(body); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(r.ctx, method, r.base+path, &b)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.key)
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
		res.Body.Close()
		return nil, fmt.Errorf("remote status %d", res.StatusCode)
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

// Only the private client database contains bindings. No server migration is required.
type binding struct {
	Native   bool
	Key      string `gorm:"primaryKey"`
	LocalID  string
	Baseline string
}

func (binding) TableName() string { return "client_deck_bindings" }
func digest(v any) string         { b, _ := json.Marshal(v); return fmt.Sprintf("%x", sha256.Sum256(b)) }
func (c Client) Run(ctx context.Context, q Request) (out Result, err error) {
	u, e := url.Parse(q.Address)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !(u.Scheme == "https" || u.Scheme == "http" && q.AllowHTTP) || q.Key == "" {
		return out, errors.New("invalid connection")
	}
	r := remote{strings.TrimRight(u.String(), "/") + "/api/v1", q.Key, ctx}
	db := c.DB.WithContext(ctx)
	var users []store.User
	if e = db.Where("status = ?", "active").Limit(2).Find(&users).Error; e != nil || len(users) != 1 {
		out.Status = "account"
		return out, errors.New("one active local account required")
	}
	user := users[0]
	if err = db.AutoMigrate(&binding{}); err != nil {
		return
	}
	var list struct{ Decks []Deck }
	account, e := r.get("/decks", &list)
	if e != nil {
		return out, e
	}
	out.Legacy = account == ""
	// Legacy deployments have no account identifier. Never reuse a replica across keys.
	if out.Legacy {
		account = "legacy:" + digest(q.Key)
	}
	var link binding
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
			if e == nil && d.ID == q.Deck {
				if err = db.Model(&binding{}).Where("key = ?", legacy).Update("key", key).Error; err != nil {
					return
				}
			}
			if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
				return out, e
			}
		}
		d.Downloaded = e == nil
		out.Decks = append(out.Decks, d)
		if d.ID == q.Deck {
			found = true
			link = row
			link.Key = key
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
		return out, errors.New("deck unavailable")
	}
	path := "/decks/" + q.Deck
	if out.Legacy && link.LocalID != "" {
		out.Status = "legacy"
		return
	}
	notes, types, err := r.snapshot(path, out.Legacy)
	if err != nil {
		return
	}
	if link.LocalID == "" {
		link.Native = !out.Legacy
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
				}
			}
			if e = bind(ctx, tx, report.DeckID, notes, types, &link, user.ID); e != nil {
				return e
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
