package notetype

import "slices"

// ClozeFilteredFields returns the field names rendered through a cloze filter.
// Use the renderer's lexer so alternate delimiters and filter chains identify the
// same field in an imported template as they do on the card face.
func ClozeFilteredFields(format string) []string {
	var fields []string
	for _, token := range lexTemplate(format) {
		if token.kind != tokenReplacement {
			continue
		}
		name, filters := splitReplacement(token.body)
		if slices.Contains(filters, "cloze") || slices.Contains(filters, "cloze-only") {
			fields = append(fields, name)
		}
	}
	return fields
}
