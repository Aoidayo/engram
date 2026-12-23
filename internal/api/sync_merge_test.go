package api

import "testing"

func TestMergeStringFieldsDisjointChanges(t *testing.T) {
	merged, conflicts := mergeStringFields(map[string]string{"front": "a", "back": "b"}, map[string]string{"front": "local", "back": "b"}, map[string]string{"front": "a", "back": "remote"})
	if len(conflicts) != 0 || merged["front"] != "local" || merged["back"] != "remote" {
		t.Fatalf("merged=%v conflicts=%v", merged, conflicts)
	}
}

func TestMergeStringFieldsConflict(t *testing.T) {
	_, conflicts := mergeStringFields(map[string]string{"front": "a"}, map[string]string{"front": "local"}, map[string]string{"front": "remote"})
	if len(conflicts) != 1 || conflicts[0] != "front" {
		t.Fatalf("conflicts=%v", conflicts)
	}
}

func TestMergeNotePayloadMergesMarkdownWithHTML(t *testing.T) {
	base := syncNotePayload{Fields: map[string]string{"front": "<p>base</p>", "back": "<p>back</p>"}, MarkdownFields: map[string]string{"front": "base"}, Tags: []string{"base"}}
	local := syncNotePayload{Fields: map[string]string{"front": "<p>local</p>", "back": "<p>back</p>"}, MarkdownFields: map[string]string{"front": "local"}, Tags: []string{"local"}}
	remote := syncNotePayload{Fields: map[string]string{"front": "<p>base</p>", "back": "<p>remote</p>"}, MarkdownFields: map[string]string{"front": "base"}, Tags: []string{"remote"}}
	merged, conflicts := mergeNotePayload(base, local, remote)
	if len(conflicts) != 0 {
		t.Fatalf("conflicts=%v", conflicts)
	}
	if merged.Fields["front"] != "<p>local</p>" || merged.Fields["back"] != "<p>remote</p>" || merged.MarkdownFields["front"] != "local" {
		t.Fatalf("merged payload=%+v", merged)
	}
	if len(merged.Tags) != 3 || merged.Tags[0] != "base" || merged.Tags[1] != "local" || merged.Tags[2] != "remote" {
		t.Fatalf("merged tags=%v", merged.Tags)
	}
}

func TestMergeNotePayloadReportsMarkdownConflict(t *testing.T) {
	base := syncNotePayload{Fields: map[string]string{"front": "<p>base</p>"}, MarkdownFields: map[string]string{"front": "base"}}
	local := syncNotePayload{Fields: map[string]string{"front": "<p>local</p>"}, MarkdownFields: map[string]string{"front": "local"}}
	remote := syncNotePayload{Fields: map[string]string{"front": "<p>remote</p>"}, MarkdownFields: map[string]string{"front": "remote"}}
	_, conflicts := mergeNotePayload(base, local, remote)
	if len(conflicts) != 1 || conflicts[0] != "front" {
		t.Fatalf("conflicts=%v", conflicts)
	}
}
