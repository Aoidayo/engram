package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"git.nite07.com/nite/engram/internal/answer"
	"git.nite07.com/nite/engram/internal/notetype"
)

// Keep the safe renderer defaults: Markdown must not pass through raw HTML or unsafe URLs.
var noteMarkdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

// MarkdownFieldSources returns an editable source map keyed by field ID. A missing or
// malformed column has no sources. A present key with an empty string is still a source.
func MarkdownFieldSources(raw *string) map[string]string {
	sources := make(map[string]string)
	if raw == nil {
		return sources
	}
	var decoded map[string]*string
	if err := json.Unmarshal([]byte(*raw), &decoded); err != nil {
		return sources
	}
	for id, source := range decoded {
		if source == nil {
			return map[string]string{}
		}
		sources[id] = *source
	}
	return sources
}

func encodeMarkdownFieldSources(sources map[string]string) *string {
	if len(sources) == 0 {
		return nil
	}
	// A map of string keys and values is always JSON-encodable.
	raw, _ := json.Marshal(sources)
	return Ptr(string(raw))
}

// unchangedMarkdownSources carries source only with the canonical HTML it belongs to.
// A non-nil retain set limits inheritance to fields sent as legacy HTML strings.
func unchangedMarkdownSources(cfg notetype.Config, old *Note, values map[string]string, retain map[string]bool, typeName string) map[string]string {
	sources := MarkdownFieldSources(old.MarkdownFieldsJSON)
	if len(sources) == 0 {
		return sources
	}
	previous := NoteFieldValues(old.FieldsJSON)
	reserved := reservedMarkdownFields(cfg, typeName)
	imageOcclusion := occlusionMaskFieldID(cfg, typeName) != ""
	for id := range sources {
		before, existed := previous[id]
		after, exists := values[id]
		if !existed || !exists || before != after || (imageOcclusion && isImageOcclusionMarkup(before)) || reserved[id] || (retain != nil && !retain[id]) {
			delete(sources, id)
		}
	}
	return sources
}

// storeNoteMarkdown keeps the source paired with the current canonical values. The
// prior note may be nil for a new note or when its field IDs now describe a different type.
func storeNoteMarkdown(n *Note, cfg notetype.Config, typeName string, payload noteFieldPayload, previous *Note) error {
	if previous != nil {
		if len(payload.markdown) > 0 && occlusionMaskFieldID(cfg, typeName) != "" {
			priorValues := NoteFieldValues(previous.FieldsJSON)
			for _, field := range cfg.Fields {
				if _, submitted := payload.markdown[field.ID]; submitted && isImageOcclusionMarkup(priorValues[field.ID]) {
					return &NotePayloadError{Detail: fmt.Sprintf("field %q: field does not accept Markdown", field.Name)}
				}
			}
		}
		// Inheritance is for legacy HTML, never an omitted field or an explicit
		// HTML object, even if those submissions would render identically.
		for id, source := range unchangedMarkdownSources(cfg, previous, payload.html, payload.legacyHTML, typeName) {
			payload.markdown[id] = source
		}
	}
	n.MarkdownFieldsJSON = encodeMarkdownFieldSources(payload.markdown)
	return nil
}

func isImageOcclusionMarkup(html string) bool {
	// Existing custom notes can use a different field from the template's
	// intended mask, but the mask editor still finds the serialized shapes.
	return strings.Contains(html, "::image-occlusion:")
}

// MarkdownFieldIDs lists eligible fields in configuration order. Editors use these IDs
// so their selection rule cannot drift from the writer and preview validator.
func MarkdownFieldIDs(cfg notetype.Config, typeName ...string) []string {
	reserved := reservedMarkdownFields(cfg, typeName...)
	ids := make([]string, 0, len(cfg.Fields))
	for _, field := range cfg.Fields {
		if !reserved[field.ID] {
			ids = append(ids, field.ID)
		}
	}
	return ids
}

func reservedMarkdownFields(cfg notetype.Config, typeName ...string) map[string]bool {
	reserved := make(map[string]bool)
	for _, field := range cfg.Fields {
		if field.PlainText || field.Name == notetype.MetadataFieldName {
			reserved[field.ID] = true
		}
	}
	if id := occlusionMaskFieldID(cfg, typeName...); id != "" {
		reserved[id] = true
	}
	for _, tmpl := range cfg.Templates {
		if tmpl.Answer == nil {
			continue
		}
		control, _ := answer.Lookup(tmpl.Answer.Control)
		roleSet, ok := control.(answer.Roles)
		if !ok {
			continue
		}
		for _, role := range roleSet.Roles() {
			// Structured roles depend on the literal syntax or line boundaries.
			// Plain text roles (including cloze text) read the rendered content.
			if role.Kind != answer.KindText || (tmpl.Answer.Control == "text" && role.Name == "regex") {
				if id := tmpl.Answer.Bindings[role.Name]; id != "" {
					reserved[id] = true
				}
			}
		}
	}
	return reserved
}

// An image-occlusion mask is cloze syntax consumed by the shape editor, not prose.
// A hand-made type can have no structural marker; the editor also recognizes
// the exact type name so it can pick a mask field before any shapes are stored.
func occlusionMaskFieldID(cfg notetype.Config, typeName ...string) string {
	isOcclusion := cfg.OriginalStockKind != nil && *cfg.OriginalStockKind == notetype.StockImageOcclusion
	isOcclusion = isOcclusion || (len(typeName) > 0 && strings.EqualFold(strings.TrimSpace(typeName[0]), "Image Occlusion"))
	hasOcclusion, hasImage := false, false
	for _, field := range cfg.Fields {
		hasOcclusion = hasOcclusion || field.Name == "Occlusion"
		hasImage = hasImage || field.Name == "Image"
	}
	isOcclusion = isOcclusion || (hasOcclusion && hasImage)
	for _, tmpl := range cfg.Templates {
		isOcclusion = isOcclusion || strings.Contains(tmpl.QFormat, "image-occlusion-container") || strings.Contains(tmpl.AFormat, "image-occlusion-container")
	}
	if !isOcclusion || len(cfg.Fields) == 0 {
		return ""
	}
	// A template can put a renamed mask after an ordinary prose field. Prefer
	// the cloze substitution on its canvas side to the editor's name fallback.
	for _, tmpl := range cfg.Templates {
		formats := [...]string{tmpl.QFormat, tmpl.AFormat}
		if !strings.Contains(formats[0], "image-occlusion-container") {
			if !strings.Contains(formats[1], "image-occlusion-container") {
				continue
			}
			formats[0], formats[1] = formats[1], formats[0]
		}
		for _, format := range formats {
			for _, name := range notetype.ClozeFilteredFields(format) {
				for _, field := range cfg.Fields {
					if field.Name == name {
						return field.ID
					}
				}
			}
		}
	}
	for _, field := range cfg.Fields {
		name := strings.ToLower(field.Name)
		if strings.Contains(name, "occlusion") || strings.Contains(name, "mask") {
			return field.ID
		}
	}
	return cfg.Fields[0].ID
}

// RenderNoteMarkdown converts GFM to HTML without passing through raw HTML or unsafe links.
func RenderNoteMarkdown(source string) (string, error) {
	var html bytes.Buffer
	if err := noteMarkdown.Convert([]byte(source), &html); err != nil {
		return "", fmt.Errorf("render Markdown: %w", err)
	}
	return html.String(), nil
}
