package store

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"git.nite07.com/nite/engram/internal/apkg"
	"git.nite07.com/nite/engram/internal/notetype"
	"git.nite07.com/nite/engram/internal/pgtest"
)

func TestNoteMarkdownRoundTrip(t *testing.T) {
	const source = "# Title\n\n**bold**\n"
	const rendered = "<h1>Title</h1>\n<p><strong>bold</strong></p>\n"
	const legacy = "<em>existing HTML</em>"
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deckID, notes := setupMarkdownNotes(t, db)
			note := noteOfKind(t, db, deckID, "basic")
			fields := map[string]any{"front": map[string]any{"markdown": source}, "back": legacy}
			cards, err := notes.Create(ctx, note, fields)
			if err != nil {
				t.Fatalf("create Markdown note: %v", err)
			}
			if len(cards) != 1 {
				t.Fatalf("created %d cards; want 1", len(cards))
			}
			got := reloadMarkdownNote(t, ctx, notes, note.ID)
			if values := NoteFieldValues(got.FieldsJSON); values["front"] != rendered || values["back"] != legacy {
				t.Errorf("stored values = %q", values)
			}
			if !strings.Contains(got.SearchText, "title bold") {
				t.Errorf("search text = %q", got.SearchText)
			}
			assertStoredMarkdown(t, db, note.ID, `{"front":"# Title\n\n**bold**\n"}`)
			_, cfg, err := notes.NoteTypeFor(ctx, got)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := PayloadFieldValues(cfg, fields)
			if err != nil || !maps.Equal(preview, NoteFieldValues(got.FieldsJSON)) {
				t.Fatalf("preview values = %v, err = %v; want %s", preview, err, got.FieldsJSON)
			}
		})
	}
}

func TestNoteMarkdownHTMLUpdates(t *testing.T) {
	cases := []struct {
		name       string
		front      any
		wantSource string
	}{
		{"untouched legacy HTML", "<p><strong>question</strong></p>\n", `{"front":"**question**"}`},
		{"replacement legacy HTML", "<p>replacement</p>", ""},
		{"explicit conversion with identical HTML", map[string]any{"html": "<p><strong>question</strong></p>\n"}, ""},
		{"omitted field", nil, ""},
	}
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deckID, notes := setupMarkdownNotes(t, db)
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					note := noteOfKind(t, db, deckID, "basic")
					if _, err := notes.Create(ctx, note, map[string]any{"front": map[string]any{"markdown": "**question**"}, "back": "old answer"}); err != nil {
						t.Fatalf("create Markdown note: %v", err)
					}
					fields := map[string]any{"back": "new answer"}
					if tc.front != nil {
						fields["front"] = tc.front
					}
					if _, err := notes.Update(ctx, &Note{ID: note.ID}, fields); err != nil {
						t.Fatalf("update with HTML: %v", err)
					}
					assertStoredMarkdown(t, db, note.ID, tc.wantSource)
				})
			}
		})
	}
}

func TestNoteMarkdownRejectsNonStringOrMixedObjects(t *testing.T) {
	cases := []struct {
		name  string
		field any
	}{
		{"missing key", map[string]any{}},
		{"wrong key", map[string]any{"other": "x"}},
		{"mixed keys", map[string]any{"markdown": "x", "html": "y"}},
		{"null Markdown", map[string]any{"markdown": nil}},
		{"non-string HTML", map[string]any{"html": 1}},
		{"nested Markdown", []any{map[string]any{"markdown": "x"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stock, _ := notetype.EngramStockByKind("basic")
			if _, err := PayloadFieldValues(stock.Config, map[string]any{"front": tc.field}); err == nil {
				t.Fatal("malformed field object was accepted")
			}
		})
	}
}

func TestNoteMarkdownRejectsFieldsOwnedBySpecialEditors(t *testing.T) {
	cases := []struct {
		kind string
		key  string
	}{
		{"cloze", "engram_meta"},
		{"typed", "regex"},
		{"typed", "ignore_case"},
		{"list", "items"},
		{"numeric", "value"},
	}
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deckID, notes := setupMarkdownNotes(t, db)
			for _, tc := range cases {
				t.Run(tc.kind+"/"+tc.key, func(t *testing.T) {
					note := noteOfKind(t, db, deckID, tc.kind)
					assertMarkdownFieldRejected(t, ctx, notes, note, tc.key)
				})
			}
			t.Run("image occlusion mask", func(t *testing.T) {
				var cfg notetype.Config
				for _, candidate := range notetype.StockConfigs() {
					if *candidate.OriginalStockKind == notetype.StockImageOcclusion {
						cfg = candidate
					}
				}
				nt := &NoteType{DeckID: deckID, Name: "Image Occlusion"}
				if err := NewNoteTypeStore(db).Create(ctx, nt, cfg); err != nil {
					t.Fatal(err)
				}
				assertMarkdownFieldRejected(t, ctx, notes, &Note{DeckID: deckID, NoteTypeID: &nt.ID}, "Occlusion")
			})
		})
	}
}

func TestNoteMarkdownRejectsRenamedImageOcclusionMask(t *testing.T) {
	for _, tc := range []struct {
		name         string
		oppositeSide bool
	}{
		{"canvas on mask side", false},
		{"canvas on opposite side", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := renamedImageOcclusionConfig()
			if tc.oppositeSide {
				const canvas = `<div id="image-occlusion-container"></div>`
				cfg.Templates[0].QFormat = strings.TrimSuffix(cfg.Templates[0].QFormat, canvas)
				cfg.Templates[0].AFormat += canvas
			}
			if _, err := PayloadFieldValues(cfg, map[string]any{"Shapes": map[string]any{"markdown": "prose"}}); err == nil {
				t.Fatal("preview accepted Markdown in the referenced mask")
			}
			header, err := PayloadFieldValues(cfg, map[string]any{"Header": map[string]any{"markdown": "**header**"}})
			if err != nil || header["header"] != "<p><strong>header</strong></p>\n" {
				t.Fatalf("header = %q, err = %v", header["header"], err)
			}
		})
	}
}

func TestNoteMarkdownCannotReplaceAnExistingMaskWithProse(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deckID, notes := setupMarkdownNotes(t, db)
			for _, tc := range []struct {
				name     string
				typeName string
				nameOnly bool
			}{
				{"canvas marker", "Custom masks", false},
				{"type name only", "  IMAGE Occlusion  ", true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					cfg := renamedImageOcclusionConfig()
					if tc.nameOnly {
						cfg.Templates[0].QFormat = "{{cloze:Shapes}}"
					}
					nt := &NoteType{DeckID: deckID, Name: tc.typeName}
					if err := NewNoteTypeStore(db).Create(ctx, nt, cfg); err != nil {
						t.Fatal(err)
					}
					note := &Note{DeckID: deckID, NoteTypeID: &nt.ID}
					// Existing mask markup takes precedence over the template's intended field.
					const mask = "{{c1::image-occlusion:rect:left=.1:top=.1:width=.2:height=.2}}"
					if _, err := notes.Create(ctx, note, map[string]any{"Labels": mask}); err != nil {
						t.Fatal(err)
					}
					_, err := notes.Update(ctx, &Note{ID: note.ID}, map[string]any{"Labels": map[string]any{"markdown": "prose"}})
					var payloadError *NotePayloadError
					if !errors.As(err, &payloadError) || !strings.Contains(err.Error(), "does not accept Markdown") {
						t.Fatalf("update existing mask = %v; want reserved field payload error", err)
					}
					if got := NoteFieldValues(reloadMarkdownNote(t, ctx, notes, note.ID).FieldsJSON)["labels"]; got != mask {
						t.Errorf("stored mask = %q; want %q", got, mask)
					}
				})
			}
		})
	}
}

func TestNoteMarkdownAllowsLiteralOcclusionMarkerInBasicProse(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deckID, notes := setupMarkdownNotes(t, db)
			note := noteOfKind(t, db, deckID, "basic")
			const source = "**Literal syntax**: `::image-occlusion:`"
			const rendered = "<p><strong>Literal syntax</strong>: <code>::image-occlusion:</code></p>\n"
			if _, err := notes.Create(ctx, note, map[string]any{"front": rendered}); err != nil {
				t.Fatal(err)
			}
			if _, err := notes.Update(ctx, &Note{ID: note.ID}, map[string]any{"front": map[string]any{"markdown": source}}); err != nil {
				t.Fatalf("convert literal marker to Markdown: %v", err)
			}
			if _, err := notes.Update(ctx, &Note{ID: note.ID}, map[string]any{"front": rendered, "back": "new answer"}); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"front": source}
			if got := MarkdownFieldSources(reloadMarkdownNote(t, ctx, notes, note.ID).MarkdownFieldsJSON); !maps.Equal(got, want) {
				t.Errorf("stored source = %q; want %q", got, want)
			}
		})
	}
}

func renamedImageOcclusionConfig() notetype.Config {
	return notetype.Config{
		Kind: notetype.KindCloze,
		Fields: []notetype.Field{
			{ID: "header", Name: "Header"},
			{ID: "shapes", Name: "Shapes"},
			{ID: "labels", Name: "Labels"},
		},
		SortFieldID: "header",
		Templates: []notetype.Template{{
			ID: "card", Name: "Card 1",
			QFormat: `{{=<% %>=}}<div><%Header%></div><%text:cloze:Shapes%><div id="image-occlusion-container"></div>`,
			AFormat: `{{Shapes}}`,
		}},
	}
}

func TestNoteMarkdownRendersGFMWithoutRawHTML(t *testing.T) {
	stock, _ := notetype.EngramStockByKind("cloze")
	const source = "~~deleted~~ {{c1::answer}}\n\n<img src=x onerror=alert(1)>\n\n<script>alert(1)</script>"
	values, err := PayloadFieldValues(stock.Config, map[string]any{"text": map[string]any{"markdown": source}})
	if err != nil {
		t.Fatal(err)
	}
	rendered := values["text"]
	if !strings.Contains(rendered, "<del>deleted</del> {{c1::answer}}") || strings.Contains(rendered, "<img") || strings.Contains(rendered, "<script") {
		t.Errorf("unexpected rendered Markdown: %s", rendered)
	}
}

func TestNoteMarkdownCloneKeepsSourceAndCanonicalHTML(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deckID, notes := setupMarkdownNotes(t, db)
			note := createMarkdownNote(t, ctx, db, notes, deckID)
			var deck Deck
			if err := db.First(&deck, deckID).Error; err != nil {
				t.Fatal(err)
			}
			clone, err := NewDeckStore(db).Clone(ctx, &deck, deck.OwnerUserID, "Cloned deck", deck.PresetID)
			if err != nil {
				t.Fatal(err)
			}
			var clonedNote Note
			if err := db.Where("deck_id = ?", clone.ID).First(&clonedNote).Error; err != nil {
				t.Fatal(err)
			}
			if clonedNote.FieldsJSON != note.FieldsJSON {
				t.Errorf("cloned fields = %q; want %q", clonedNote.FieldsJSON, note.FieldsJSON)
			}
			assertStoredMarkdown(t, db, clonedNote.ID, `{"back":"**answer**","front":"**question**"}`)
		})
	}
}

func TestNoteMarkdownMovesSourceWithItsFieldMapping(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deckID, notes := setupMarkdownNotes(t, db)
			note := createMarkdownNote(t, ctx, db, notes, deckID)
			_, cfg, err := notes.NoteTypeFor(ctx, note)
			if err != nil {
				t.Fatal(err)
			}
			cfg.Fields[0].ID = "new-front"
			cfg.Fields[1].ID = "new-back"
			cfg.SortFieldID = "new-front"
			cfg.Fields[1].PlainText = true
			target := NoteType{DeckID: deckID, Name: "Target"}
			if err := NewNoteTypeStore(db).Create(ctx, &target, cfg); err != nil {
				t.Fatal(err)
			}
			_, err = notes.ChangeNoteType(ctx, deckID, *note.NoteTypeID, target.ID, NoteTypeChangeOptions{
				FieldMapping: map[string]string{"front": "new-front", "back": "new-back"},
			})
			if err != nil {
				t.Fatal(err)
			}
			got := reloadMarkdownNote(t, ctx, notes, note.ID)
			values := NoteFieldValues(got.FieldsJSON)
			if values["new-front"] != "<p><strong>question</strong></p>\n" || values["new-back"] != "<p><strong>answer</strong></p>\n" {
				t.Errorf("moved fields = %q", values)
			}
			assertStoredMarkdown(t, db, note.ID, `{"new-front":"**question**"}`)
		})
	}
}

func TestNoteMarkdownPackageUpdateDiscardsReplacedSource(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deckID, notes := setupMarkdownNotes(t, db)
			note := createMarkdownNote(t, ctx, db, notes, deckID)
			_, cfg, err := notes.NoteTypeFor(ctx, note)
			if err != nil {
				t.Fatal(err)
			}
			changed := &apkg.Note{Fields: []string{"<p>Changed outside engram</p>", "<p><strong>answer</strong></p>\n"}}
			target := &typeTarget{ID: *note.NoteTypeID, Config: cfg, FieldIDs: []string{"front", "back"}}
			if err := db.Transaction(func(tx *gorm.DB) error {
				_, _, err := writeDeckNote(ctx, tx, 0, deckID, changed, target, note, time.Now().UTC())
				return err
			}); err != nil {
				t.Fatal(err)
			}
			got := reloadMarkdownNote(t, ctx, notes, note.ID)
			if NoteFieldValues(got.FieldsJSON)["front"] != "<p>Changed outside engram</p>" {
				t.Errorf("imported fields = %s", got.FieldsJSON)
			}
			assertStoredMarkdown(t, db, note.ID, `{"back":"**answer**"}`)
		})
	}
}

func TestNoteMarkdownPackageUpdateDoesNotRestoreStaleSource(t *testing.T) {
	for driver, db := range testDatabases(t) {
		t.Run(driver, func(t *testing.T) {
			ctx, deckID, notes := setupMarkdownNotes(t, db)
			note := createMarkdownNote(t, ctx, db, notes, deckID)
			_, cfg, err := notes.NoteTypeFor(ctx, note)
			if err != nil {
				t.Fatal(err)
			}
			fields := NoteFieldValues(note.FieldsJSON)
			if _, err := notes.Update(ctx, &Note{ID: note.ID}, map[string]any{
				"front": map[string]any{"html": fields["front"]}, "back": fields["back"],
			}); err != nil {
				t.Fatal(err)
			}
			target := &typeTarget{ID: *note.NoteTypeID, Config: cfg, FieldIDs: []string{"front", "back"}}
			if err := db.Transaction(func(tx *gorm.DB) error {
				_, _, err := writeDeckNote(ctx, tx, 0, deckID, &apkg.Note{Fields: []string{fields["front"], fields["back"]}}, target, note, time.Now().UTC())
				return err
			}); err != nil {
				t.Fatal(err)
			}
			assertStoredMarkdown(t, db, note.ID, `{"back":"**answer**"}`)
		})
	}
}

func TestNoteMarkdownLegacyUpdateDoesNotRestoreConcurrentConversion(t *testing.T) {
	db, ok := pgtest.Open(t)
	if !ok {
		t.Skip("the interleaving needs two PostgreSQL connections")
	}
	setupCtx, deckID, notes := setupMarkdownNotes(t, db)
	note := createMarkdownNote(t, setupCtx, db, notes, deckID)
	fields := NoteFieldValues(note.FieldsJSON)
	ctx, cancel := context.WithTimeout(setupCtx, 15*time.Second)
	defer cancel()

	converter := db.WithContext(ctx).Begin()
	if converter.Error != nil {
		t.Fatal(converter.Error)
	}
	defer converter.Rollback()
	if _, err := notes.UpdateInTx(ctx, converter, &Note{ID: note.ID}, map[string]any{
		"front": map[string]any{"html": fields["front"]}, "back": fields["back"],
	}); err != nil {
		t.Fatal(err)
	}
	var converterPID int
	if err := converter.Raw("SELECT pg_backend_pid()").Scan(&converterPID).Error; err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := notes.Update(ctx, &Note{ID: note.ID}, map[string]any{"front": fields["front"], "back": fields["back"]})
		done <- err
	}()
	for {
		var waiting int
		if err := db.WithContext(ctx).Raw("SELECT count(*) FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))", converterPID).Scan(&waiting).Error; err != nil {
			t.Fatalf("wait for legacy writer: %v", err)
		}
		if waiting > 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("legacy writer finished without waiting: %v", err)
		case <-ctx.Done():
			t.Fatal("legacy writer did not reach the note lock")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := converter.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	assertStoredMarkdown(t, db, note.ID, `{"back":"**answer**"}`)
}

func TestNoteMarkdownSourceMapWithMalformedData(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  *string
		want map[string]string
	}{
		{"nil", nil, map[string]string{}},
		{"empty source", Ptr(`{"f0":""}`), map[string]string{"f0": ""}},
		{"null source", Ptr(`{"f0":null}`), map[string]string{}},
		{"broken JSON", Ptr(`{"f0"`), map[string]string{}},
		{"array", Ptr(`["text"]`), map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := MarkdownFieldSources(tc.raw)
			if got == nil || !maps.Equal(got, tc.want) {
				t.Errorf("sources = %q; want %q", got, tc.want)
			}
		})
	}
}

func createMarkdownNote(t *testing.T, ctx context.Context, db *gorm.DB, notes *NoteStore, deckID uint64) *Note {
	t.Helper()
	note := noteOfKind(t, db, deckID, "basic")
	fields := map[string]any{
		"front": map[string]any{"markdown": "**question**"},
		"back":  map[string]any{"markdown": "**answer**"},
	}
	if _, err := notes.Create(ctx, note, fields); err != nil {
		t.Fatal(err)
	}
	return note
}

func setupMarkdownNotes(t *testing.T, db *gorm.DB) (context.Context, uint64, *NoteStore) {
	t.Helper()
	if err := db.AutoMigrate(AllModels()...); err != nil {
		t.Fatal(err)
	}
	owner := seedUsers(t, db, "markdown_owner")[0]
	return context.Background(), seedDeck(t, db, owner), NewNoteStore(db)
}

func reloadMarkdownNote(t *testing.T, ctx context.Context, notes *NoteStore, id uint64) *Note {
	t.Helper()
	note, err := notes.ByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return note
}

func assertStoredMarkdown(t *testing.T, db *gorm.DB, id uint64, want string) {
	t.Helper()
	var row struct{ MarkdownFieldsJSON *string }
	if err := db.Table("notes").Select("markdown_fields_json").Where("id = ?", id).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	if want == "" {
		if row.MarkdownFieldsJSON != nil {
			t.Errorf("source JSON = %q; want SQL NULL", *row.MarkdownFieldsJSON)
		}
		return
	}
	if row.MarkdownFieldsJSON == nil || *row.MarkdownFieldsJSON != want {
		actual := "(SQL NULL)"
		if row.MarkdownFieldsJSON != nil {
			actual = *row.MarkdownFieldsJSON
		}
		t.Errorf("source JSON = %q; want %q", actual, want)
	}
}

func assertMarkdownFieldRejected(t *testing.T, ctx context.Context, notes *NoteStore, note *Note, key string) {
	t.Helper()
	_, err := notes.Create(ctx, note, map[string]any{key: map[string]any{"markdown": "value"}})
	var payloadError *NotePayloadError
	if !errors.As(err, &payloadError) || !strings.Contains(err.Error(), "does not accept Markdown") {
		t.Fatalf("save reserved field %q = %v; want reserved field payload error", key, err)
	}
}
