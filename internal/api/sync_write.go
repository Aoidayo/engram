package api

import (
	"context"

	"git.nite07.com/nite/engram/internal/store"
)

// withSyncWrite opts central-server writes into incremental recording. API keys
// contribute only a one-way public-id derived device id; browser sessions use
// the server source and still receive a fresh operation id per change.
func (a *API) withSyncWrite(ctx context.Context, apiKeyID *uint64) context.Context {
	deviceID := store.SyncServerDeviceID
	if apiKeyID != nil {
		if key, err := a.keys.ByID(ctx, *apiKeyID); err == nil && key != nil {
			deviceID = store.SyncDeviceForKey(key.PublicID)
		}
	}
	return store.WithSyncChanges(ctx, deviceID)
}
