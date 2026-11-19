package web

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"git.nite07.com/nite/engram/internal/notetype"
	"git.nite07.com/nite/engram/internal/store"
)

func TestMarkdownNotePreviewMatchesSavedHTML(t *testing.T) {
	srv, db, ownerID, cookies, csrf := newNotesServer(t)
	deck := seedDeck(t, db, ownerID, "Markdown notes")
	note := seedBasic(t, db, deck.ID, "Question", "Answer")
	typeID := stockNoteTypePublicID(t, db, deck.ID, "basic")
	previewPath := "/api/v1/decks/" + deck.PublicID + "/notes/preview"
	editPath := "/api/v1/notes/" + note.PublicID
	const source = "**bold**  \nnext\n"
	const frontHTML = "<p><strong>bold</strong><br>\nnext</p>\n"
	const backHTML = "<div><i>old back</i></div>"
	wantFields := map[string]string{"front": frontHTML, "back": backHTML}
	wantSources := map[string]string{"front": source}

	assertNote := func(method, body string, fields, sources map[string]string) {
		t.Helper()
		rec := jsonRequest(t, srv, method, editPath, body, cookies, csrf)
		var got struct {
			Fields   map[string]string `json:"fields"`
			Markdown map[string]string `json:"markdown_fields"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("%s note status = %d, error = %v: %s", method, rec.Code, err, rec.Body)
		}
		if !reflect.DeepEqual(got.Fields, fields) || !reflect.DeepEqual(got.Markdown, sources) {
			t.Errorf("%s note fields = %#v, Markdown = %#v; want %#v / %#v", method, got.Fields, got.Markdown, fields, sources)
		}
	}
	assertNote(http.MethodGet, "", map[string]string{"front": "Question", "back": "Answer"}, nil)

	payload, err := json.Marshal(notePreviewRequest{NoteType: typeID, Fields: map[string]any{
		"front": map[string]any{"markdown": source},
		"back":  backHTML,
	}})
	if err != nil {
		t.Fatal(err)
	}
	rec := jsonRequest(t, srv, http.MethodPost, previewPath, string(payload), cookies, csrf)
	var preview struct {
		Cards []struct {
			Front CardFace `json:"front"`
			Back  CardFace `json:"back"`
		} `json:"cards"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); rec.Code != http.StatusOK || err != nil || len(preview.Cards) != 1 {
		t.Fatalf("invalid preview (status %d, error %v): %s", rec.Code, err, rec.Body)
	}
	if !strings.Contains(preview.Cards[0].Front.HTML, frontHTML) || !strings.Contains(preview.Cards[0].Back.HTML, backHTML) {
		t.Errorf("preview did not render expected HTML: %+v", preview.Cards[0])
	}

	assertNote(http.MethodPatch, string(payload), wantFields, wantSources)
	assertNote(http.MethodGet, "", wantFields, wantSources)
	legacy, _ := json.Marshal(notePreviewRequest{NoteType: typeID, Fields: map[string]any{"front": frontHTML, "back": backHTML}})
	assertNote(http.MethodPatch, string(legacy), wantFields, wantSources)
	rich, _ := json.Marshal(notePreviewRequest{NoteType: typeID, Fields: map[string]any{"front": map[string]any{"html": frontHTML}, "back": backHTML}})
	assertNote(http.MethodPatch, string(rich), wantFields, nil)
	assertNote(http.MethodGet, "", wantFields, nil)
}

func TestMarkdownNoteRejectsMalformedPayload(t *testing.T) {
	srv, db, ownerID, cookies, csrf := newNotesServer(t)
	deck := seedDeck(t, db, ownerID, "Malformed Markdown")
	note := seedBasic(t, db, deck.ID, "Question", "Answer")
	typeID := stockNoteTypePublicID(t, db, deck.ID, "basic")
	payload := `{"note_type":"` + typeID + `","fields":{"front":{"markdown":7},"back":"Answer"}}`
	for _, tt := range []struct {
		method, path string
	}{
		{http.MethodPost, "/api/v1/decks/" + deck.PublicID + "/notes/preview"},
		{http.MethodPatch, "/api/v1/notes/" + note.PublicID},
	} {
		rec := jsonRequest(t, srv, tt.method, tt.path, payload, cookies, csrf)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"invalid_request"`) {
			t.Errorf("%s status = %d, want 400 invalid_request: %s", tt.method, rec.Code, rec.Body)
		}
	}
}

func TestMarkdownNotePreviewRequiresEditorRole(t *testing.T) {
	srv, db, ownerID, _, _ := newNotesServer(t)
	deck := seedDeck(t, db, ownerID, "Editor preview")
	reader, cookies, csrf := createUserAndLogin(t, srv, db, "markdown-reader")
	if err := store.NewGrantStore(db).Grant(t.Context(), deck.ID, reader, store.RoleReader, &ownerID); err != nil {
		t.Fatalf("grant reader role: %v", err)
	}
	rec := postPreview(t, srv, deck.PublicID, cookies, csrf, notePreviewRequest{
		NoteType: stockNoteTypePublicID(t, db, deck.ID, "basic"),
		Fields:   map[string]any{"front": map[string]any{"markdown": "**bold**"}, "back": "answer"},
	})
	if rec.Code != http.StatusForbidden {
		t.Errorf("preview status = %d, want 403: %s", rec.Code, rec.Body)
	}
}

func TestNameOnlyImageOcclusionMaskDoesNotAcceptMarkdown(t *testing.T) {
	srv, db, ownerID, cookies, csrf := newNotesServer(t)
	deck := seedDeck(t, db, ownerID, "Name-only image occlusion")
	for _, tt := range []struct {
		name       string
		wantIDs    []string
		wantStatus int
	}{
		{"iMaGe OcClUsIoN", []string{"header", "back"}, http.StatusBadRequest},
		{"Image Occlusion Notes", []string{"header", "shapes", "back"}, http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := notetype.Config{
				Kind:      notetype.KindNormal,
				Fields:    []notetype.Field{{ID: "header", Name: "Header"}, {ID: "shapes", Name: "Mask Shapes"}, {ID: "back", Name: "Back"}},
				Templates: []notetype.Template{{ID: "one", Name: "Card", QFormat: "{{Header}} {{Mask Shapes}}", AFormat: "{{Back}}"}},
			}
			nt := store.NoteType{DeckID: deck.ID, Name: tt.name}
			if err := store.NewNoteTypeStore(db).Create(t.Context(), &nt, cfg); err != nil {
				t.Fatalf("create note type: %v", err)
			}
			rec := getWithCookies(t, srv, "/api/v1/decks/"+deck.PublicID+"/note-types/"+nt.PublicID, cookies)
			var got struct {
				IDs []string `json:"markdown_field_ids"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil {
				t.Fatalf("note type status = %d, error = %v: %s", rec.Code, err, rec.Body)
			}
			if !reflect.DeepEqual(got.IDs, tt.wantIDs) {
				t.Errorf("Markdown field IDs = %v, want %v", got.IDs, tt.wantIDs)
			}
			fields := map[string]any{"header": map[string]any{"markdown": "**ordinary prose**"}, "shapes": map[string]any{"markdown": "**mask**"}, "back": "Answer"}
			rec = postPreview(t, srv, deck.PublicID, cookies, csrf, notePreviewRequest{NoteType: nt.PublicID, Fields: fields})
			if rec.Code != tt.wantStatus {
				t.Errorf("preview status = %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body)
			}
			payload, _ := json.Marshal(map[string]any{"notes": []any{map[string]any{"note_type": nt.PublicID, "fields": fields}}})
			rec = jsonRequest(t, srv, http.MethodPost, "/api/v1/decks/"+deck.PublicID+"/notes", string(payload), cookies, csrf)
			if rec.Code != http.StatusOK {
				t.Fatalf("bulk write status = %d: %s", rec.Code, rec.Body)
			}
			var saved struct {
				Created int `json:"created"`
				Errors  []struct {
					Reason string `json:"reason"`
				} `json:"errors"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
				t.Fatal(err)
			}
			if tt.wantStatus == http.StatusOK {
				if saved.Created != 1 || len(saved.Errors) != 0 {
					t.Errorf("ordinary Markdown not saved: %s", rec.Body)
				}
			} else if saved.Created != 0 || len(saved.Errors) != 1 || !strings.Contains(saved.Errors[0].Reason, "Mask Shapes") {
				t.Errorf("write did not reject the mask field: %s", rec.Body)
			}
		})
	}
}

func TestNotePreviewClozeDraftReturnsCanonicalHTML(t *testing.T) {
	srv, db, ownerID, cookies, csrf := newNotesServer(t)
	deck := seedDeck(t, db, ownerID, "Markdown cloze draft")
	path := "/api/v1/decks/" + deck.PublicID + "/notes/preview"
	cloze := stockNoteTypePublicID(t, db, deck.ID, "cloze")
	basic := stockNoteTypePublicID(t, db, deck.ID, "basic")
	for _, tc := range []struct {
		name, noteType string
		source         any
		status         int
	}{
		{"draft", cloze, "{{c1::**bye**}}", http.StatusOK},
		{"invalid Markdown payload", cloze, 17, http.StatusBadRequest},
		{"not a cloze type", basic, "Text", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			field := "text"
			if tc.noteType == basic {
				field = "front"
			}
			rec := postJSONWithCSRF(t, srv, path, map[string]any{
				"note_type": tc.noteType, "cloze_only": true,
				"fields": map[string]any{field: map[string]any{"markdown": tc.source}},
			}, cookies, csrf)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
			if tc.status == http.StatusOK {
				var out struct {
					HTML string `json:"cloze_html"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.HTML != "<p>{{c1::<strong>bye</strong>}}</p>\n" {
					t.Fatalf("cloze_html = %q, err = %v", out.HTML, err)
				}
			}
		})
	}
}

func TestMarkdownBlockPreviewRendersWithoutNoteTypeAndRequiresEditor(t *testing.T) {
	srv, db, ownerID, cookies, csrf := newNotesServer(t)
	deck := seedDeck(t, db, ownerID, "Markdown fragments")
	path := "/api/v1/decks/" + deck.PublicID + "/notes/markdown-preview"
	const source = "# Heading\n\n**Bold**\n\n[Unsafe](javascript:example)\n\n<script>ignored</script>"
	body, err := json.Marshal(map[string]string{"markdown": source})
	if err != nil {
		t.Fatal(err)
	}
	rec := jsonRequest(t, srv, http.MethodPost, path, string(body), cookies, csrf)
	var result struct {
		HTML string `json:"html"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("preview status = %d, error = %v: %s", rec.Code, err, rec.Body)
	}
	if !strings.Contains(result.HTML, "<h1>Heading</h1>") || !strings.Contains(result.HTML, "<strong>Bold</strong>") ||
		strings.Contains(result.HTML, "<script>") || strings.Contains(result.HTML, "javascript:") {
		t.Errorf("unexpected preview: %s", result.HTML)
	}

	reader, readerCookies, readerCSRF := createUserAndLogin(t, srv, db, "fragment-reader")
	if err := store.NewGrantStore(db).Grant(t.Context(), deck.ID, reader, store.RoleReader, &ownerID); err != nil {
		t.Fatalf("grant reader role: %v", err)
	}
	for _, tc := range []struct {
		name    string
		body    string
		cookies []*http.Cookie
		csrf    string
		status  int
	}{
		{"without CSRF", string(body), cookies, "", http.StatusForbidden},
		{"reader", string(body), readerCookies, readerCSRF, http.StatusForbidden},
		{"no Markdown", `{"markdown":""}`, cookies, csrf, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := jsonRequest(t, srv, http.MethodPost, path, tc.body, tc.cookies, tc.csrf)
			if rec.Code != tc.status {
				t.Errorf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
		})
	}
}
