// Package rag handles knowledge-base chunking and retrieval fusion.
package rag

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// Split cuts a document into overlapping chunks (same idea as the nexus-agent splitter):
//  1. first split by markdown headings, so a chunk never spans a heading;
//  2. within a section split recursively on "\n\n" -> "\n" -> period -> space until each piece is at most size characters;
//  3. neighboring chunks keep about overlap characters of overlap, to keep the meaning continuous.
//
// Each chunk is prefixed with its heading, so a retrieval hit also shows what the passage is about.
func Split(content string, size, overlap int) []string {
	if size <= 0 {
		size = 800
	}
	if overlap < 0 || overlap >= size {
		overlap = size / 8
	}
	var out []string
	for _, sec := range splitByHeading(content) {
		body := strings.TrimSpace(sec.body)
		if body == "" {
			continue
		}
		budget := size - utf8.RuneCountInString(sec.heading) - 1
		if budget < size/2 {
			budget = size / 2
		}
		for _, p := range merge(pieces(body, budget), budget, overlap) {
			if sec.heading != "" {
				p = sec.heading + "\n" + p
			}
			out = append(out, p)
		}
	}
	return out
}

type section struct{ heading, body string }

func splitByHeading(content string) []section {
	var secs []section
	cur := section{}
	var b strings.Builder
	flush := func() {
		cur.body = b.String()
		if strings.TrimSpace(cur.body) != "" || cur.heading != "" {
			secs = append(secs, cur)
		}
		b.Reset()
	}
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			flush()
			cur = section{heading: strings.TrimSpace(line)}
			continue
		}
		b.WriteString(line + "\n")
	}
	flush()
	return secs
}

var separators = []string{"\n\n", "\n", ". ", "; ", " "}

// pieces splits recursively so that no piece exceeds size characters (hard-cutting by character when nothing else works).
func pieces(text string, size int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if utf8.RuneCountInString(text) <= size {
		return []string{text}
	}
	for _, sep := range separators {
		if !strings.Contains(text, sep) {
			continue
		}
		parts := strings.SplitAfter(text, sep)
		var out []string
		for _, p := range parts {
			out = append(out, pieces(p, size)...)
		}
		return out
	}
	r := []rune(text)
	var out []string
	for i := 0; i < len(r); i += size {
		j := min(i+size, len(r))
		out = append(out, string(r[i:j]))
	}
	return out
}

// merge joins small pieces back into chunks close to size, keeping an overlap-character tail overlap between chunks.
func merge(ps []string, size, overlap int) []string {
	var out []string
	var cur []string
	curLen := 0
	join := func(xs []string) string { return strings.TrimSpace(strings.Join(xs, " ")) }
	for _, p := range ps {
		n := utf8.RuneCountInString(p)
		if curLen > 0 && curLen+n+1 > size {
			out = append(out, join(cur))
			// keep a tail of at most overlap characters as the start of the next chunk
			var keep []string
			kl := 0
			for i := len(cur) - 1; i >= 0; i-- {
				l := utf8.RuneCountInString(cur[i])
				if kl+l > overlap {
					break
				}
				keep = append([]string{cur[i]}, keep...)
				kl += l + 1
			}
			cur, curLen = keep, kl
		}
		cur = append(cur, p)
		curLen += n + 1
	}
	if len(cur) > 0 {
		out = append(out, join(cur))
	}
	return out
}

// Fuse merges several retrieval result lists with RRF: score(d) = sum 1/(k + rank_i(d)), ranks starting at 1.
// It looks only at ranks, not raw scores, because cosine distance and keyword scores are not on comparable scales.
func Fuse(k float64, lists ...[]int64) []Scored {
	score := map[int64]float64{}
	for _, l := range lists {
		for i, id := range l {
			score[id] += 1 / (k + float64(i+1))
		}
	}
	out := make([]Scored, 0, len(score))
	for id, s := range score {
		out = append(out, Scored{ID: id, Score: s})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ID < out[j].ID
	})
	return out
}

type Scored struct {
	ID    int64
	Score float64
}
