package decksync

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"git.nite07.com/nite/engram/internal/store"
	"gorm.io/gorm"
)

func syncDeckTagOrder(ctx context.Context, r remote, db *gorm.DB, user uint64, remoteID, localID string, out *Result) error {
	deck, err := localReplica(db, localID, user)
	if err != nil {
		return err
	}
	path := "/decks/" + remoteID + "/tag-order"
	var server store.DeckTagOrder
	if _, err := r.get(path, &server); err != nil {
		var remoteErr *RemoteError
		if errors.As(err, &remoteErr) && remoteErr.Status == http.StatusNotFound {
			return nil
		}
		return err
	}
	local := deck.TagOrder()
	dirty := local.Version != deck.TagOrderSyncedVersion
	remoteChanged := server.Version != deck.TagOrderRemoteVersion
	update := func(values map[string]any) error {
		err := store.UpdateDeckTagOrder(ctx, db, &deck, values)
		if errors.Is(err, store.ErrTagOrderChanged) {
			out.Pending++
			return nil
		}
		return err
	}
	if slices.Equal(local.Tags, server.Tags) && (local.Version == 0) == (server.Version == 0) {
		if !dirty && !remoteChanged && deck.TagOrderConflictJSON == "" {
			return nil
		}
		return update(map[string]any{
			"tag_order_synced_version": local.Version, "tag_order_remote_version": server.Version, "tag_order_conflict_json": "",
		})
	}
	if !dirty && remoteChanged {
		raw, _ := json.Marshal(server.Tags)
		version := local.Version + 1
		out.Pulled++
		return update(map[string]any{
			"tag_order_json": string(raw), "tag_order_version": version,
			"tag_order_synced_version": version, "tag_order_remote_version": server.Version, "tag_order_conflict_json": "",
		})
	}
	if dirty && remoteChanged {
		raw, _ := json.Marshal(server)
		out.Conflicts++
		return update(map[string]any{"tag_order_conflict_json": string(raw)})
	}
	if !dirty {
		return nil
	}
	response, err := r.call(path, map[string]any{"tags": local.Tags, "expected_version": server.Version}, "")
	if err != nil {
		var remoteErr *RemoteError
		if errors.As(err, &remoteErr) && (remoteErr.Status == http.StatusForbidden || remoteErr.Status == http.StatusConflict) {
			out.Pending++
			return nil
		}
		return err
	}
	defer response.Body.Close()
	var saved store.DeckTagOrder
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&saved); err != nil {
		return err
	}
	out.Pushed++
	return update(map[string]any{
		"tag_order_synced_version": local.Version, "tag_order_remote_version": saved.Version, "tag_order_conflict_json": "",
	})
}
