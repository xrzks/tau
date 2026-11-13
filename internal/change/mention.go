package change

import (
	"strings"
	"unicode"
)

// Mentions returns the @paths in text: an @ at the start of a word, followed by
// the rest of the word. Punctuation that ends a sentence is not part of the
// path.
func Mentions(text string) []string {
	var out []string
	for _, word := range strings.FieldsFunc(text, unicode.IsSpace) {
		path, ok := strings.CutPrefix(word, "@")
		if !ok {
			continue
		}
		path = strings.TrimRight(path, ".,;:!?)]}\"'`")
		if path != "" {
			out = append(out, path)
		}
	}

	return out
}
