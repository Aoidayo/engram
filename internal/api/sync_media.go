package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"regexp"

	"git.nite07.com/nite/engram/internal/media"
	"git.nite07.com/nite/engram/internal/store"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var syncMediaSHA = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (a *API) syncMediaManifest(c *gin.Context) {
	d, _, ok := a.syncDeckAndStream(c, store.SyncStreamContent)
	if !ok {
		return
	}
	files, err := store.NewMediaNameStore(a.db).DeckReferencedMediaVersions(c.Request.Context(), d.ID)
	if err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	c.JSON(http.StatusOK, gin.H{"files": files})
}

func (a *API) syncMediaDownload(c *gin.Context) {
	d, _, ok := a.syncDeckAndStream(c, store.SyncStreamContent)
	if !ok {
		return
	}
	sha := c.Param("sha")
	if !syncMediaSHA.MatchString(sha) {
		abortNotFound(c)
		return
	}
	allowed, err := store.NewMediaNameStore(a.db).DeckReferencesMedia(c.Request.Context(), d.ID, sha)
	if err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	if !allowed {
		abortNotFound(c)
		return
	}
	ms, err := media.New(a.mediaRoot, a.db)
	if err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	m, f, err := ms.Open(c.Request.Context(), sha)
	if err != nil {
		abortNotFound(c)
		return
	}
	defer f.Close()
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.DataFromReader(http.StatusOK, m.Bytes, "application/octet-stream", f, nil)
}

func (a *API) syncMediaUpload(c *gin.Context) {
	key, ok := CurrentAPIKey(c)
	if !ok {
		abortError(c, http.StatusForbidden, CodeForbidden, "")
		return
	}
	d, u, ok := a.syncDeckAndStream(c, store.SyncStreamContent)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := a.RequireDeckRole(ctx, u.ID, d.ID, store.RoleEditor); err != nil {
		writeServiceError(c, err)
		return
	}
	sha, name := c.Param("sha"), c.Query("name")
	if !syncMediaSHA.MatchString(sha) || !store.ValidSyncMediaAlias(name, sha) {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	names := store.NewMediaNameStore(a.db)
	if current, err := names.ByName(ctx, d.ID, name); err == nil && current.Sha256 != sha {
		abortError(c, http.StatusConflict, CodeVersionConflict, "")
		return
	} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	limit := media.ResolveMaxBytes(ctx, a.db)
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, limit+1))
	if err != nil {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	if int64(len(raw)) > limit {
		abortError(c, http.StatusRequestEntityTooLarge, media.CodeTooLarge, "")
		return
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != sha {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	if quota := media.UserQuotaBytes(ctx, a.db, u); quota > 0 {
		usage, err := store.UserMediaUsage(ctx, a.db, u.ID)
		if err != nil {
			abortError(c, http.StatusInternalServerError, CodeInternal, "")
			return
		}
		if !usage.Sha256[sha] && int64(len(raw)) > quota-usage.Bytes {
			abortError(c, http.StatusRequestEntityTooLarge, media.CodeQuotaExceeded, "")
			return
		}
	}
	ms, err := media.New(a.mediaRoot, a.db)
	if err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	if _, err = ms.Save(ctx, bytes.NewReader(raw), media.SaveOptions{Limit: limit, Name: name, ExpectedSHA256: sha, CreatedBy: &u.ID}); err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	if err = names.RegisterSyncAlias(a.withSyncWrite(ctx, &key.ID), d.ID, name, sha); err != nil {
		if errors.Is(err, store.ErrMediaNameConflict) {
			abortError(c, http.StatusConflict, CodeVersionConflict, "")
			return
		}
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	c.JSON(http.StatusOK, gin.H{"sha256": sha, "name": name})
}

// syncMediaExists avoids resending a blob if the preceding upload succeeded
// but its dependent note has not yet committed (for example, a lost response).
func (a *API) syncMediaExists(c *gin.Context) {
	d, u, ok := a.syncDeckAndStream(c, store.SyncStreamContent)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	if _, err := a.RequireDeckRole(ctx, u.ID, d.ID, store.RoleEditor); err != nil {
		writeServiceError(c, err)
		return
	}
	sha, name := c.Param("sha"), c.Query("name")
	if !syncMediaSHA.MatchString(sha) || !store.ValidSyncMediaAlias(name, sha) {
		abortError(c, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	alias, err := store.NewMediaNameStore(a.db).ByName(ctx, d.ID, name)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		abortNotFound(c)
		return
	}
	if err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	if alias.Sha256 != sha {
		abortError(c, http.StatusConflict, CodeVersionConflict, "")
		return
	}
	ms, err := media.New(a.mediaRoot, a.db)
	if err != nil {
		abortError(c, http.StatusInternalServerError, CodeInternal, "")
		return
	}
	_, f, err := ms.Open(ctx, sha)
	if err != nil {
		abortNotFound(c)
		return
	}
	f.Close()
	c.Status(http.StatusOK)
}
