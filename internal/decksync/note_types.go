package decksync

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"git.nite07.com/nite/engram/internal/notetype"
	"git.nite07.com/nite/engram/internal/store"
	"gorm.io/gorm"
)

// APKG imports assign fresh local IDs. Translate current fields and templates
// through the previous names and keep IDs stable across renames/reordering.
func remapTypeConfig(current, source, target notetype.Config) notetype.Config {
	fields := map[string]string{}
	for _, s := range source.Fields {
		for _, t := range target.Fields {
			if s.Name == t.Name {
				fields[s.ID] = t.ID
				break
			}
		}
	}
	templates := map[string]string{}
	for _, s := range source.Templates {
		for _, t := range target.Templates {
			if s.Name == t.Name {
				templates[s.ID] = t.ID
				break
			}
		}
	}
	for i := range current.Fields {
		if id := fields[current.Fields[i].ID]; id != "" {
			current.Fields[i].ID = id
		}
	}
	if id := fields[current.SortFieldID]; id != "" {
		current.SortFieldID = id
	}
	for i := range current.Templates {
		if id := templates[current.Templates[i].ID]; id != "" {
			current.Templates[i].ID = id
		}
		if answer := current.Templates[i].Answer; answer != nil {
			for role, old := range answer.Bindings {
				if id := fields[old]; id != "" {
					answer.Bindings[role] = id
				}
			}
		}
	}
	return current
}

func (c Client) pushNewNoteTypes(ctx context.Context, r remote, db *gorm.DB, userID uint64, remoteDeckID string, link *binding, out *Result) error {
	if !r.typeSync {
		return nil
	}
	var deck store.Deck
	if err := db.Take(&deck, "public_id = ? AND owner_user_id = ?", link.LocalID, userID).Error; err != nil {
		return err
	}
	_, mapped, err := loadSyncTypeMaps(db, link.Key)
	if err != nil {
		return err
	}
	conflicts, err := loadSyncConflicts(db, link.Key)
	if err != nil {
		return err
	}
	types, err := store.NewNoteTypeStore(db).ListByDeck(ctx, deck.ID)
	if err != nil {
		return err
	}
	var remoteTypes map[string]remoteNoteType
	for _, nt := range types {
		row, exists := mapped[nt.ID]
		remoteID, version := nt.PublicID, ""
		cfg, err := nt.Config()
		if err != nil {
			return err
		}
		if exists && !row.LocalOnly {
			if row.Deleted {
				continue
			}
			remoteID, version = row.RemoteID, row.RemoteVersion
			if _, blocked := conflicts[conflictKey(store.SyncEntityNoteType, remoteID)]; blocked {
				continue
			}
			if row.LocalConfigJSON == "" {
				// Previous builds retained the remote config but not the local version.
				// Establish a baseline only when the server still matches that config
				// and the local definition is unchanged or provably equivalent.
				if remoteTypes == nil {
					var response struct {
						Types []struct {
							ID      string
							Name    string
							Version int
							Config  notetype.Config
						} `json:"note_types"`
					}
					if _, err := r.get("/decks/"+remoteDeckID+"/note-types", &response); err != nil {
						return err
					}
					remoteTypes = map[string]remoteNoteType{}
					for _, item := range response.Types {
						remoteTypes[item.ID] = remoteNoteType{Name: item.Name, Version: item.Version, Config: item.Config}
					}
				}
				oldRemote, err := decodeTypeMapConfig(row)
				if err != nil {
					return err
				}
				info, ok := remoteTypes[row.RemoteID]
				localCopy, err := nt.Config()
				if err != nil {
					return err
				}
				equivalent := nt.Name == info.Name && digest(remapTypeConfig(localCopy, cfg, oldRemote)) == digest(oldRemote)
				if ok && digest(info.Config) == digest(oldRemote) && (nt.Version == 0 || equivalent) {
					row.LocalConfigJSON = nt.ConfigJSON
					row.LocalName = nt.Name
					row.LocalVersion = nt.Version
					row.RemoteVersion = strconv.Itoa(info.Version)
					if err := db.Save(&row).Error; err != nil {
						return err
					}
				} else if nt.Version > 0 {
					out.Skipped++
					out.Pending++
				}
				continue
			}
			if row.LocalVersion == nt.Version && row.LocalName == nt.Name && row.LocalConfigJSON == nt.ConfigJSON {
				continue
			}
			if version == "" {
				out.Skipped++
				out.Pending++
				continue
			}
			var oldLocal notetype.Config
			if err := json.Unmarshal([]byte(row.LocalConfigJSON), &oldLocal); err != nil {
				return err
			}
			oldRemote, err := decodeTypeMapConfig(row)
			if err != nil {
				return err
			}
			cfg = remapTypeConfig(cfg, oldLocal, oldRemote)
		} else {
			// A previously deleted remote type may be unmapped in older replicas.
			// Only create an unmapped type when a live local note depends on it.
			var live int64
			if err := db.Model(&store.Note{}).Where("deck_id = ? AND note_type_id = ?", deck.ID, nt.ID).Count(&live).Error; err != nil {
				return err
			}
			if live == 0 && (!link.TypeInventoryReady || exists && row.LocalOnly && row.LocalVersion == nt.Version) {
				if !exists {
					row = syncTypeMap{BindingKey: link.Key, RemoteID: nt.PublicID, LocalID: nt.ID, LocalOnly: true, LocalConfigJSON: nt.ConfigJSON, LocalName: nt.Name, LocalVersion: nt.Version}
					if err := db.Create(&row).Error; err != nil {
						return err
					}
				}
				continue
			}
		}
		payload, err := json.Marshal(syncTypePayload{Name: nt.Name, Config: cfg})
		if err != nil {
			return err
		}
		op := syncPushOperation{OperationID: deterministicOperationID(link.Key, remoteID, version, digest(json.RawMessage(payload))), Entity: store.SyncEntityNoteType, EntityID: remoteID, Version: version, Operation: store.SyncOpUpsert, Payload: payload}
		results, err := r.pushChanges("/decks/"+remoteDeckID, []syncPushOperation{op})
		if err != nil {
			return err
		}
		if len(results) != 1 || results[0].OperationID != op.OperationID {
			return errors.New("invalid type sync response")
		}
		switch results[0].Status {
		case "applied", "duplicate":
			remoteCfg, err := json.Marshal(cfg)
			if err != nil {
				return err
			}
			row = syncTypeMap{BindingKey: link.Key, RemoteID: remoteID, LocalID: nt.ID, ConfigJSON: string(remoteCfg), LocalConfigJSON: nt.ConfigJSON, LocalName: nt.Name, LocalVersion: nt.Version, RemoteVersion: results[0].Version}
			if err := db.Save(&row).Error; err != nil {
				return err
			}
			out.Pushed++
		case "conflict":
			if err := saveLocalConflict(db, syncConflict{BindingKey: link.Key, Entity: store.SyncEntityNoteType, EntityID: remoteID, LocalID: nt.PublicID, BaseVersion: version, LocalVersion: strconv.Itoa(nt.Version), LocalPayload: string(payload), RemoteVersion: results[0].Version}); err != nil {
				return err
			}
		default:
			out.Skipped++
			out.Pending++
		}
	}
	if !link.TypeInventoryReady {
		if err := db.Model(&binding{}).Where("key = ?", link.Key).Update("type_inventory_ready", true).Error; err != nil {
			return err
		}
		link.TypeInventoryReady = true
	}
	return nil
}

func (c Client) pushDeletedNoteTypes(ctx context.Context, r remote, db *gorm.DB, userID uint64, remoteDeckID string, link *binding, out *Result) error {
	if !r.typeSync {
		return nil
	}
	_, mapped, err := loadSyncTypeMaps(db, link.Key)
	if err != nil {
		return err
	}
	conflicts, err := loadSyncConflicts(db, link.Key)
	if err != nil {
		return err
	}
	for _, row := range mapped {
		if row.Deleted || row.LocalOnly || row.RemoteVersion == "" {
			continue
		}
		if _, blocked := conflicts[conflictKey(store.SyncEntityNoteType, row.RemoteID)]; blocked {
			continue
		}
		var count int64
		if err := db.Model(&store.NoteType{}).Where("id = ?", row.LocalID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		if _, err := localReplica(db, link.LocalID, userID); err != nil {
			return err
		}
		op := syncPushOperation{OperationID: deterministicOperationID(link.Key, row.RemoteID, row.RemoteVersion, "type-delete"), Entity: store.SyncEntityNoteType, EntityID: row.RemoteID, Version: row.RemoteVersion, Operation: store.SyncOpDelete, Payload: json.RawMessage(`{"deleted":true}`)}
		results, err := r.pushChanges("/decks/"+remoteDeckID, []syncPushOperation{op})
		if err != nil {
			return err
		}
		if len(results) != 1 || results[0].OperationID != op.OperationID {
			return errors.New("invalid type delete response")
		}
		switch results[0].Status {
		case "applied", "duplicate":
			row.Deleted = true
			if err := db.Save(&row).Error; err != nil {
				return err
			}
			out.Pushed++
		case "conflict":
			if err := saveLocalConflict(db, syncConflict{BindingKey: link.Key, Entity: store.SyncEntityNoteType, EntityID: row.RemoteID, BaseVersion: row.RemoteVersion, LocalPayload: `{"deleted":true}`, RemoteVersion: results[0].Version}); err != nil {
				return err
			}
		default:
			out.Skipped++
			out.Pending++
		}
	}
	return nil
}
