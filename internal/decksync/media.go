package decksync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	"git.nite07.com/nite/engram/internal/media"
	"git.nite07.com/nite/engram/internal/store"
	"gorm.io/gorm"
)

var mediaHashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Archive imports allow larger media than an interactive upload. Bound every download independently.
const maxSyncedMediaBytes = 512 << 20

func (c Client) syncMedia(ctx context.Context, r remote, db *gorm.DB, userID uint64, remoteDeckID string, link *binding, upload bool) error {
	if !r.mediaSync {
		return nil
	}
	var deck store.Deck
	if err := db.Take(&deck, "public_id = ? AND owner_user_id = ?", link.LocalID, userID).Error; err != nil {
		return err
	}
	path := "/sync/decks/" + remoteDeckID + "/media"
	var manifest struct {
		Files []store.MediaName `json:"files"`
	}
	if _, err := r.get(path, &manifest); err != nil {
		return err
	}
	remoteNames := make(map[string]string, len(manifest.Files))
	names := store.NewMediaNameStore(db)
	for _, alias := range manifest.Files {
		if !store.ValidSyncMediaAlias(alias.Name, alias.Sha256) || !mediaHashPattern.MatchString(alias.Sha256) {
			return errors.New("invalid remote media alias")
		}
		if previous, ok := remoteNames[alias.Name]; ok && previous != alias.Sha256 {
			return store.ErrMediaNameConflict
		}
		remoteNames[alias.Name] = alias.Sha256
		local, err := names.ByName(ctx, deck.ID, alias.Name)
		if err == nil && local.Sha256 != alias.Sha256 {
			return store.ErrMediaNameConflict
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	ms, err := media.New(c.Media, db)
	if err != nil {
		return err
	}
	for _, alias := range manifest.Files {
		row, err := store.NewMediaStore(db).BySha256(ctx, alias.Sha256)
		if err != nil {
			return err
		}
		if row == nil {
			response, err := r.call(path+"/"+alias.Sha256, nil, "")
			if err != nil {
				return err
			}
			_, err = ms.Save(ctx, response.Body, media.SaveOptions{Limit: maxSyncedMediaBytes, Name: alias.Name, ExpectedSHA256: alias.Sha256, CreatedBy: &userID})
			response.Body.Close()
			if err != nil {
				return err
			}
		} else {
			// An existing alias can use a blob already downloaded by another local deck.
			// Verify it before attaching a new reference; never replace an existing original.
			if _, err := names.ByName(ctx, deck.ID, alias.Name); errors.Is(err, gorm.ErrRecordNotFound) {
				_, f, err := ms.Open(ctx, alias.Sha256)
				if err != nil {
					return err
				}
				h := sha256.New()
				_, err = io.Copy(h, f)
				f.Close()
				if err != nil {
					return err
				}
				if hex.EncodeToString(h.Sum(nil)) != alias.Sha256 {
					return errors.New("local media checksum mismatch")
				}
				// This download is authorized for this user even when the bytes were
				// previously stored by another local replica. Retain uploader access.
				if _, _, err := store.NewMediaStore(db).Put(ctx, c.Media, store.MediaPut{Sha256: alias.Sha256, CreatedBy: &userID}); err != nil {
					return err
				}
			}
		}
		if err := names.RegisterSyncAlias(ctx, deck.ID, alias.Name, alias.Sha256); err != nil {
			return err
		}
	}
	if !upload {
		return nil
	}
	local, err := names.DeckReferencedMediaVersions(ctx, deck.ID)
	if err != nil {
		return err
	}
	for _, alias := range local {
		if remoteNames[alias.Name] == alias.Sha256 {
			continue
		}
		if !store.ValidSyncMediaAlias(alias.Name, alias.Sha256) || !mediaHashPattern.MatchString(alias.Sha256) {
			return errors.New("invalid local media alias")
		}
		target := r.base + path + "/" + alias.Sha256 + "?name=" + url.QueryEscape(alias.Name)
		probe, err := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
		if err != nil {
			return err
		}
		probe.Header.Set("Authorization", "Bearer "+r.key)
		response, err := transport.Do(probe)
		if err != nil {
			return err
		}
		response.Body.Close()
		if response.StatusCode == http.StatusOK {
			continue
		}
		if response.StatusCode == http.StatusConflict {
			return store.ErrMediaNameConflict
		}
		if response.StatusCode != http.StatusNotFound {
			return &RemoteError{Status: response.StatusCode, RetryAfter: 60}
		}
		row, f, err := ms.Open(ctx, alias.Sha256)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, f)
		if err != nil {
			f.Close()
			return err
		}
		req.Header.Set("Authorization", "Bearer "+r.key)
		req.Header.Set("Content-Type", "application/octet-stream")
		req.ContentLength = row.Bytes
		resp, err := transport.Do(req)
		f.Close()
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusConflict {
			return store.ErrMediaNameConflict
		}
		if resp.StatusCode != http.StatusOK {
			seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
			if seconds < 1 {
				seconds = 60
			}
			return &RemoteError{Status: resp.StatusCode, RetryAfter: min(seconds, 86400)}
		}
	}
	return nil
}
