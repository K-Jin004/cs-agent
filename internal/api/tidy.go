package api

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// tidySentences is a deterministic last pass on polished text: it expands chat shorthand the model left in
// and capitalizes the first letter of each sentence. It never touches numbers, so the number checks still hold.

var shorthand = []struct {
	re  *regexp.Regexp
	out string
}{
	{regexp.MustCompile(`(?i)\b(?:pls|plz)\b`), "please"},
	{regexp.MustCompile(`(?i)\basap\b`), "as soon as possible"},
	{regexp.MustCompile(`(?i)\bthx\b`), "thanks"},
	{regexp.MustCompile(`(?i)\bqty\b`), "quantity"},
	{regexp.MustCompile(`\bur\b`), "your"},
	{regexp.MustCompile(`(\d)\s*wks\b`), "$1 weeks"},
	{regexp.MustCompile(`\bwks\b`), "weeks"},
}

// A sentence starts at the beginning of a line (after an optional list marker) or after ". ", "! ", "? ".
var sentenceStartRe = regexp.MustCompile(`(?m)(^\s*(?:[-*•]\s+|\d+[.)]\s+)?|[.!?]\s+)(\p{Ll})`)

func tidySentences(s string) string {
	// Leave any remaining placeholder untouched.
	var b strings.Builder
	last := 0
	for _, loc := range placeholderRe.FindAllStringIndex(s, -1) {
		b.WriteString(tidyPart(s[last:loc[0]]))
		b.WriteString(s[loc[0]:loc[1]])
		last = loc[1]
	}
	b.WriteString(tidyPart(s[last:]))
	return b.String()
}

func tidyPart(s string) string {
	for _, r := range shorthand {
		s = r.re.ReplaceAllString(s, r.out)
	}
	return sentenceStartRe.ReplaceAllStringFunc(s, func(m string) string {
		r, size := utf8.DecodeLastRuneInString(m)
		return m[:len(m)-size] + string(unicode.ToUpper(r))
	})
}
