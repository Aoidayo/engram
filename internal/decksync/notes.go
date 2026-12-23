package decksync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/notetype"
	"git.nite07.com/nite/engram/internal/store"
)

type note struct {
	ID, Revision string
	Type         string `json:"note_type"`
	Ref          string `json:"external_ref"`
	Fields       map[string]string
	Markdown     map[string]string `json:"markdown_fields"`
	Tags         []string
	SourceURL    *string         `json:"source_url"`
	Extra        json.RawMessage `json:"extra"`
}
type remoteNoteType struct {
	Name    string
	Version int
	Config  notetype.Config
}
type base struct {
	Local, Schema, Type, Hash, Revision string
	Deleted                             bool `json:"deleted,omitempty"`
}
type content struct {
	Fields map[string]any `json:"fields"`
	Tags   []string       `json:"tags"`
}

func (r remote) snapshot(path string, legacy bool) ([]note, map[string]remoteNoteType, error) {
	var ts struct {
		Types []struct {
			ID      string
			Name    string
			Version int
			Config  notetype.Config
		} `json:"note_types"`
	}
	if _, e := r.get(path+"/note-types", &ts); e != nil {
		return nil, nil, e
	}
	types := map[string]remoteNoteType{}
	for _, t := range ts.Types {
		types[t.ID] = remoteNoteType{Name: t.Name, Version: t.Version, Config: t.Config}
	}
	var notes []note
	seen := map[string]bool{}
	after := ""
	for page := 1; ; page++ {
		var p struct {
			Notes []note
			Total int
			Next  string
		}
		endpoint := fmt.Sprintf("%s/notes?sync=1&per_page=%d&page=%d", path, store.MaxNotePageSize, page)
		if r.snapshotSync {
			endpoint = "/sync" + path + "/snapshot?after=" + url.QueryEscape(after)
		}
		if _, e := r.get(endpoint, &p); e != nil {
			return nil, nil, e
		}
		for _, n := range p.Notes {
			if seen[n.ID] || !idPattern.MatchString(n.ID) || (!legacy && len(n.Revision) != 64) || len(types[n.Type].Config.Fields) == 0 {
				return nil, nil, errors.New("invalid snapshot")
			}
			seen[n.ID] = true
			notes = append(notes, n)
		}
		if r.snapshotSync {
			if p.Next == "" {
				break
			}
			if len(p.Notes) == 0 || p.Next != p.Notes[len(p.Notes)-1].ID || p.Next <= after {
				return nil, nil, errors.New("invalid snapshot cursor")
			}
			after = p.Next
			continue
		}
		if len(notes) == p.Total {
			break
		}
		if len(p.Notes) == 0 || len(notes) > p.Total {
			return nil, nil, errors.New("inconsistent snapshot")
		}
	}
	return notes, types, nil
}

// Package imports assign fresh field IDs. Match by unique names and never by position.
func convert(cfg, target notetype.Config, fields, md map[string]string, tags []string) (content, error) {
	dst := content{map[string]any{}, append([]string{}, tags...)}
	ids := map[string]string{}
	for _, f := range target.Fields {
		if ids[f.Name] != "" {
			return dst, errors.New("ambiguous field")
		}
		ids[f.Name] = f.ID
	}
	for _, f := range cfg.Fields {
		id := ids[f.Name]
		if id == "" {
			return dst, errors.New("missing field")
		}
		dst.Fields[id] = fields[f.ID]
		if v, ok := md[f.ID]; ok {
			dst.Fields[id] = map[string]any{"markdown": v}
		}
	}
	if len(dst.Fields) != len(ids) {
		return dst, errors.New("schema mismatch")
	}
	return dst, nil
}

func (n note) values(cfg, target notetype.Config) (content, error) {
	return convert(cfg, target, n.Fields, n.Markdown, n.Tags)
}

func local(ctx context.Context, db *gorm.DB, deck uint64) (map[string]store.Note, error) {
	var rows []store.Note
	if err := db.Where("deck_id = ?", deck).Find(&rows).Error; err != nil {
		return nil, err
	}
	m := map[string]store.Note{}
	for _, n := range rows {
		m[n.PublicID] = n
	}
	return m, nil
}

func bind(ctx context.Context, tx *gorm.DB, deck uint64, notes []note, types map[string]remoteNoteType, b *binding, user uint64) error {
	rows, e := local(ctx, tx, deck)
	if e != nil {
		return e
	}
	refs := map[string]store.Note{}
	for _, n := range rows {
		if n.ExternalRef != nil {
			refs[*n.ExternalRef] = n
		}
	}
	bases := map[string]base{}
	if len(rows) != len(notes) {
		return errors.New("package count mismatch")
	}
	for _, n := range notes {
		ref := n.Ref
		if !strings.HasPrefix(ref, "anki:") || ref == "anki:" {
			ref = "anki:engram-" + n.ID
		}
		l, ok := refs[ref]
		if !ok {
			return errors.New("package identity mismatch")
		}
		delete(refs, ref)
		ns := store.NewNoteStore(tx)
		nt, cfg, e := ns.NoteTypeFor(ctx, &l)
		if e != nil {
			return e
		}
		rc := types[n.Type].Config
		v, e := n.values(rc, cfg)
		if e != nil {
			return e
		}
		l.TagsJSON = store.TagsJSON(v.Tags)
		if _, e = ns.UpdateInTx(store.WithActor(ctx, user), tx, &l, v.Fields); e != nil {
			return e
		}
		canonical, e := n.values(rc, rc)
		if e != nil {
			return e
		}
		bases[n.ID] = base{Local: l.PublicID, Schema: digest([]any{nt.PublicID, cfg, rc}), Type: n.Type, Hash: digest(canonical), Revision: n.Revision}
	}
	raw, e := json.Marshal(bases)
	b.Baseline = string(raw)
	return e
}

func reconcile(r remote, db *gorm.DB, user, deck uint64, b *binding, notes []note, types map[string]remoteNoteType, out *Result) error {
	var bases map[string]base
	if e := json.Unmarshal([]byte(b.Baseline), &bases); e != nil {
		return e
	}
	ctx := store.WithActor(r.ctx, user)
	rows, e := local(ctx, db, deck)
	if e != nil {
		return e
	}
	ns := store.NewNoteStore(db)
	seen := map[string]bool{}
	for _, n := range notes {
		x, ok := bases[n.ID]
		if !ok {
			out.Conflicts++
			continue
		}
		seen[n.ID] = true
		l, ok := rows[x.Local]
		if !ok {
			out.Conflicts++
			continue
		}
		delete(rows, x.Local)
		nt, cfg, e := ns.NoteTypeFor(ctx, &l)
		if e != nil {
			return e
		}
		rc := types[n.Type].Config
		if n.Type != x.Type || x.Schema != digest([]any{nt.PublicID, cfg, rc}) {
			out.Conflicts++
			continue
		}
		lv, e := convert(cfg, rc, store.NoteFieldValues(l.FieldsJSON), store.MarkdownFieldSources(l.MarkdownFieldsJSON), store.TagsOrEmpty(l.TagsJSON))
		if e != nil {
			return e
		}
		rv, e := n.values(rc, rc)
		if e != nil {
			return e
		}
		lh, rh := digest(lv), digest(rv)
		switch {
		case lh == rh:
			x.Hash = lh
		case lh == x.Hash:
			v, e := n.values(rc, cfg)
			if e != nil {
				return e
			}
			guard := store.WithNoteRevision(ctx, store.NoteRevision(&l, nt))
			l.TagsJSON = store.TagsJSON(v.Tags)
			if _, e = ns.Update(guard, &l, v.Fields); e != nil {
				out.Conflicts++
				continue
			}
			out.Pulled++
			x.Hash = rh
		case rh == x.Hash:
			res, e := r.call("/sync/notes/"+n.ID, map[string]any{"note_type": n.Type, "fields": lv.Fields, "tags": lv.Tags}, n.Revision)
			if e != nil {
				if stopBatch(e) {
					return e
				}
				out.Conflicts++
				continue
			}
			var saved note
			e = json.NewDecoder(res.Body).Decode(&saved)
			res.Body.Close()
			if e != nil || saved.ID != n.ID {
				return errors.New("invalid response")
			}
			v, e := saved.values(rc, rc)
			if e != nil || digest(v) != lh {
				out.Conflicts++
				continue
			}
			out.Pushed++
			x.Hash = lh
		default:
			out.Conflicts++
			continue
		}
		bases[n.ID] = x
	}
	out.Conflicts += len(rows) + len(bases) - len(seen)
	raw, e := json.Marshal(bases)
	if e != nil {
		return e
	}
	out.Status = "synced"
	return db.Model(b).Update("baseline", string(raw)).Error
}
