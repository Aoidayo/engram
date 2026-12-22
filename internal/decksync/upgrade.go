package decksync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/notetype"
	"git.nite07.com/nite/engram/internal/store"
)

// upgradeLegacyReplica converts an existing protocol-1 snapshot replica into a
// protocol-2 replica in place. Local ids, media and review history stay intact.
// Existing local edits and deletions are compared against the last legacy
// baseline; remote additions made while the replica was offline are imported.
func (c Client) upgradeLegacyReplica(ctx context.Context, r remote, db *gorm.DB, userID uint64,
	remoteDeckID, targetKey string, link *binding, out *Result) error {
	path := "/decks/" + remoteDeckID
	if err := c.syncMedia(ctx, r, db, userID, remoteDeckID, link, false); err != nil {
		return err
	}
	notes, types, err := r.snapshot(path, false)
	if err != nil {
		return err
	}
	page, err := r.pullChanges(path, "", 1)
	if err != nil {
		return err
	}
	initialCursor := page.Highwater
	after, afterTypes, err := r.snapshot(path, false)
	if err != nil || digest(after) != digest(notes) || digest(afterTypes) != digest(types) {
		return errors.New("deck changed during upgrade")
	}
	var deck store.Deck
	if err := db.Take(&deck, "public_id = ? AND owner_user_id = ?", link.LocalID, userID).Error; err != nil {
		return err
	}
	var bases map[string]base
	if err := json.Unmarshal([]byte(link.Baseline), &bases); err != nil {
		return fmt.Errorf("decode legacy baseline: %w", err)
	}
	remoteIDs := make(map[string]bool, len(notes))
	for i := range notes {
		remoteIDs[notes[i].ID] = true
	}
	ctx = store.WithActor(ctx, userID)
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ns := store.NewNoteStore(tx)
		// Notes deleted on the server while the replica was still legacy:
		// remove unchanged local copies, but keep locally edited copies as new
		// local notes so offline work is never discarded.
		for entityID, b := range bases {
			if remoteIDs[entityID] {
				continue
			}
			if b.Local == "" {
				delete(bases, entityID)
				continue
			}
			var live store.Note
			err := tx.Where("public_id = ? AND deck_id = ?", b.Local, deck.ID).Take(&live).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				delete(bases, entityID)
				continue
			}
			if err != nil {
				return err
			}
			unchanged := false
			if live.NoteTypeID != nil {
				localType, err := store.NewNoteTypeStore(tx).ByID(ctx, *live.NoteTypeID)
				if err != nil {
					return err
				}
				localCfg, err := localType.Config()
				if err != nil {
					return err
				}
				if remoteType, ok := types[b.Type]; ok {
					value, err := convert(localCfg, remoteType.Config,
						store.NoteFieldValues(live.FieldsJSON), store.MarkdownFieldSources(live.MarkdownFieldsJSON),
						store.TagsOrEmpty(live.TagsJSON))
					if err == nil && digest(value) == b.Hash {
						unchanged = true
					}
				}
			}
			if unchanged {
				if err := ns.Delete(ctx, live.ID); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			}
			delete(bases, entityID)
		}
		if err := tx.Where("binding_key = ?", link.Key).Delete(&syncTypeMap{}).Error; err != nil {
			return err
		}
		if err := tx.Where("binding_key = ?", link.Key).Delete(&syncCursor{}).Error; err != nil {
			return err
		}
		if err := bindIncrementalNoteTypeMaps(ctx, tx, link.Key, deck.ID, bases, types); err != nil {
			return err
		}
		byRemoteType, byLocalType, err := loadSyncTypeMaps(tx, link.Key)
		if err != nil {
			return err
		}

		newBases := make(map[string]base, len(notes))
		// Reconcile each note against the last legacy baseline. A legacy
		// baseline stores a content hash, not a revision, so compare both
		// sides to that hash before deciding whether to pull, push or keep a
		// conflict. This avoids silently overwriting edits made on either side
		// while the replica was still using the old protocol.
		for i := range notes {
			n := notes[i]
			remoteCfg := types[n.Type].Config
			remoteCurrentHash := incrementalPayloadHash(payloadFromSnapshot(n))
			remoteOldHash, err := legacyRemoteHash(n, remoteCfg)
			if err != nil {
				return err
			}
			b, existed := bases[n.ID]
			if !existed {
				// A note added on the server after the legacy download.
				payload := payloadFromSnapshot(n)
				payloadRaw, err := json.Marshal(payload)
				if err != nil {
					return err
				}
				change := syncChange{
					Entity: store.SyncEntityNote, EntityID: n.ID, Version: n.Revision,
					Operation: store.SyncOpUpsert, Payload: payloadRaw,
				}
				if err := c.applyRemoteNoteUpsert(ctx, tx, &deck, change, uuid.NewString(), newBases, byRemoteType); err != nil {
					return err
				}
				out.Pulled++
				continue
			}

			var live store.Note
			localErr := tx.Where("public_id = ? AND deck_id = ?", b.Local, deck.ID).Take(&live).Error
			localExists := localErr == nil
			if localErr != nil && !errors.Is(localErr, gorm.ErrRecordNotFound) {
				return localErr
			}
			localOldHash := ""
			localConvertible := false
			if localExists {
				localOldHash, localConvertible, err = legacyLocalHash(ctx, tx, &live, remoteCfg)
				if err != nil {
					return err
				}
			}
			localUnchanged := localExists && localConvertible && localOldHash == b.Hash
			remoteUnchanged := remoteOldHash == b.Hash

			switch {
			case localUnchanged && remoteUnchanged:
				newBases[n.ID] = base{
					Local: b.Local, Schema: b.Schema, Type: n.Type,
					Hash: remoteCurrentHash, Revision: n.Revision,
				}
			case localUnchanged:
				payloadRaw, err := json.Marshal(payloadFromSnapshot(n))
				if err != nil {
					return err
				}
				change := syncChange{
					Entity: store.SyncEntityNote, EntityID: n.ID, Version: n.Revision,
					Operation: store.SyncOpUpsert, Payload: payloadRaw,
				}
				if err := c.applyRemoteNoteUpsert(ctx, tx, &deck, change, b.Local, newBases, byRemoteType); err != nil {
					return err
				}
				out.Pulled++
			case remoteUnchanged:
				// Keep the local edit or local deletion. pushIncremental will
				// send it using the current remote revision as its base.
				newBases[n.ID] = base{
					Local: b.Local, Schema: b.Schema, Type: n.Type,
					Hash: remoteCurrentHash, Revision: n.Revision,
				}
			default:
				// Both sides changed. If they converged on the same content,
				// adopt the remote baseline; otherwise preserve both sides.
				localCurrentHash := ""
				localPayload := `{"deleted":true}`
				if localExists {
					if live.NoteTypeID != nil {
						if row, ok := byLocalType[*live.NoteTypeID]; ok {
							payload, payloadErr := localIncrementalPayload(ctx, tx, &live, row)
							if payloadErr == nil {
								localCurrentHash = incrementalPayloadHash(payload)
								if raw, encodeErr := json.Marshal(payload); encodeErr == nil {
									localPayload = string(raw)
								}
							}
						}
					}
					if localCurrentHash == "" {
						if raw, encodeErr := json.Marshal(map[string]any{
							"note_type_id": live.NoteTypeID,
							"fields":       store.NoteFieldValues(live.FieldsJSON),
							"tags":         store.TagsOrEmpty(live.TagsJSON),
						}); encodeErr == nil {
							localPayload = string(raw)
						}
					}
				}
				newBases[n.ID] = base{
					Local: b.Local, Schema: b.Schema, Type: n.Type,
					Hash: remoteCurrentHash, Revision: n.Revision,
				}
				if localCurrentHash == remoteCurrentHash {
					break
				}
				remotePayload, err := json.Marshal(payloadFromSnapshot(n))
				if err != nil {
					return err
				}
				now := time.Now().UTC()
				if err := saveLocalConflict(tx, syncConflict{
					BindingKey: link.Key, Entity: store.SyncEntityNote, EntityID: n.ID,
					LocalID: b.Local, BaseVersion: b.Revision, LocalVersion: b.Revision,
					LocalPayload: localPayload, RemoteVersion: n.Revision,
					RemotePayload: string(remotePayload), CreatedAt: now, UpdatedAt: now,
				}); err != nil {
					return err
				}
			}
		}
		if err := saveBaseline(tx, link, newBases); err != nil {
			return err
		}
		if err := tx.Model(&binding{}).Where("key = ?", link.Key).
			Updates(map[string]any{"protocol": 2, "native": true}).Error; err != nil {
			return err
		}
		if err := tx.Create(&syncCursor{
			BindingKey: link.Key, Stream: store.SyncStreamContent, Cursor: initialCursor,
		}).Error; err != nil {
			return err
		}
		// A pre-account-header replica is found only with the same saved API key.
		// Move its binding and dependent rows together, after a successful reconciliation.
		if link.Key != targetKey {
			for _, model := range []any{&syncCursor{}, &syncTypeMap{}, &syncConflict{}} {
				if err := tx.Model(model).Where("binding_key = ?", link.Key).Update("binding_key", targetKey).Error; err != nil {
					return err
				}
			}
			return tx.Model(&binding{}).Where("key = ?", link.Key).Update("key", targetKey).Error
		}
		return nil
	})
	if err != nil {
		return err
	}
	link.Key = targetKey
	link.Protocol = 2
	link.Native = true
	return nil
}

func legacyRemoteHash(n note, cfg notetype.Config) (string, error) {
	value, err := n.values(cfg, cfg)
	if err != nil {
		return "", err
	}
	return digest(value), nil
}

// legacyLocalHash converts the local row into the current remote schema and
// hashes it exactly like the protocol-1 reconciliation baseline. The boolean is
// false when the local schema cannot be mapped, which is treated as a local
// change so the data is preserved instead of deleted or overwritten.
func legacyLocalHash(ctx context.Context, tx *gorm.DB, live *store.Note, remoteCfg notetype.Config) (string, bool, error) {
	if live.NoteTypeID == nil {
		return "", false, nil
	}
	_, localCfg, err := store.NewNoteStore(tx).NoteTypeFor(ctx, live)
	if err != nil {
		return "", false, err
	}
	value, err := convert(localCfg, remoteCfg,
		store.NoteFieldValues(live.FieldsJSON), store.MarkdownFieldSources(live.MarkdownFieldsJSON),
		store.TagsOrEmpty(live.TagsJSON))
	if err != nil {
		return "", false, nil
	}
	return digest(value), true, nil
}
