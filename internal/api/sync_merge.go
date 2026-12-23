package api

import (
	"encoding/json"
	"sort"
)

// mergeStringFields performs a three-way merge. A field changed on one side is
// accepted. A field changed on both sides to different values remains a conflict.
func mergeStringFields(base, local, remote map[string]string) (map[string]string, []string) {
	result := make(map[string]string, len(remote))
	keys := map[string]bool{}
	for k := range base {
		keys[k] = true
	}
	for k := range local {
		keys[k] = true
	}
	for k := range remote {
		keys[k] = true
	}
	conflicts := []string{}
	for key := range keys {
		b, bok := base[key]
		l, lok := local[key]
		r, rok := remote[key]
		if lok == bok && (!lok || l == b) {
			if rok {
				result[key] = r
			}
			continue
		}
		if rok == bok && (!rok || r == b) {
			if lok {
				result[key] = l
			}
			continue
		}
		if lok == rok && lok && l == r {
			result[key] = l
			continue
		}
		conflicts = append(conflicts, key)
		if rok {
			result[key] = r
		} else if lok {
			result[key] = l
		}
	}
	sort.Strings(conflicts)
	return result, conflicts
}

func mergeNotePayload(base, local, remote syncNotePayload) (syncNotePayload, []string) {
	fields, fieldConflicts := mergeStringFields(base.Fields, local.Fields, remote.Fields)
	markdown, markdownConflicts := mergeStringFields(base.MarkdownFields, local.MarkdownFields, remote.MarkdownFields)
	conflicts := append(fieldConflicts, markdownConflicts...)
	if len(conflicts) > 0 {
		seen := make(map[string]bool, len(conflicts))
		unique := make([]string, 0, len(conflicts))
		for _, field := range conflicts {
			if !seen[field] {
				seen[field] = true
				unique = append(unique, field)
			}
		}
		sort.Strings(unique)
		return syncNotePayload{}, unique
	}
	for id := range markdown {
		if _, ok := fields[id]; !ok {
			delete(markdown, id)
		}
	}
	tags := map[string]bool{}
	for _, v := range base.Tags {
		tags[v] = true
	}
	for _, v := range remote.Tags {
		tags[v] = true
	}
	for _, v := range local.Tags {
		tags[v] = true
	}
	mergedTags := make([]string, 0, len(tags))
	for v := range tags {
		mergedTags = append(mergedTags, v)
	}
	sort.Strings(mergedTags)
	remote.Fields = fields
	if len(markdown) == 0 {
		remote.MarkdownFields = nil
	} else {
		remote.MarkdownFields = markdown
	}
	remote.Tags = mergedTags
	return remote, nil
}

func decodeMergePayload(raw string) (syncNotePayload, error) {
	var p syncNotePayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return p, err
	}
	return p, nil
}
