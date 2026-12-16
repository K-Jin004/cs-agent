package api

import (
	"regexp"
	"sort"
	"strings"
)

// ---------- Polishing must not bring in new commercial terms ----------
// Polishing consults "my past replies" (including memories from other customers) to learn tone and answering style.
// The conditions in those replies (warranty, free service, MOQ...) may have been meant only for that customer and must never be carried into this email.
// Numbers are guarded by diffNumbers; terms without numbers are guarded here: if the polished text contains a term word the original lacks, that version is rejected.

var termRe = regexp.MustCompile(`(?i)\b(?:warrant(?:y|ies)|guarantee[ds]?|free(?:\s+of\s+charge)?|moq|minimum\s+order|lead\s*time|delivery\s+time|production\s+time|payment|t/t|deposit|l/c|discounts?|samples?|freight|shipping\s+cost)\b`)

// "free" in common courtesy phrases is not a term.
var feelFreeRe = regexp.MustCompile(`(?i)\b(?:feel|feeling)\s+free\b|\bfree\s+to\b`)

func normTerm(t string) string {
	t = strings.ToLower(strings.Join(strings.Fields(t), " "))
	return strings.TrimSuffix(strings.TrimSuffix(t, "ies"), "s") // warranties→warrant, samples→sample
}

// "10% off" is a discount written as shorthand, so polishing it into "a 10% discount" adds no new term.
var percentOffRe = regexp.MustCompile(`(?i)\d+(?:\.\d+)?\s*%\s*off\b`)

func termSet(s string) map[string]bool {
	out := map[string]bool{}
	if percentOffRe.MatchString(s) {
		out["discount"] = true
	}
	for _, t := range termRe.FindAllString(feelFreeRe.ReplaceAllString(s, ""), -1) {
		out[normTerm(t)] = true
	}
	return out
}

// addedTerms returns the commercial-term words the polished text has and the original lacks.
func addedTerms(before, after string) []string {
	b := termSet(before)
	var out []string
	for t := range termSet(after) {
		if !b[t] {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

// ---------- Polishing must not change what a condition means ----------
// "more than 60" (61 and up) and "60 or more" (60 and up) differ by one piece; "up to" and "at least" are opposites.
// Each comparison phrase is mapped to what it means; polishing may change the wording but not that meaning.

var conditionClasses = []struct {
	name string
	re   *regexp.Regexp
}{
	{"greater than", regexp.MustCompile(`(?i)\b(?:more than|over|above|greater than|exceeds?|exceeding|exceeded|in excess of|beyond)\s+\d|>\s*\d`)},
	{"at least", regexp.MustCompile(`(?i)\b(?:at least|minimum(?: of)?|min\.?|not less than|no less than|starting (?:at|from))\s+\d|\d[\d,.]*\s*(?:pcs|pieces|units|sets)?\s*(?:or more|and above|and up|\+)|>=\s*\d|≥\s*\d`)},
	{"less than", regexp.MustCompile(`(?i)\b(?:less than|fewer than|under|below)\s+\d|<\s*\d`)},
	{"at most", regexp.MustCompile(`(?i)\b(?:up to|at most|maximum(?: of)?|max\.?|not more than|no more than)\s+\d|\d[\d,.]*\s*(?:pcs|pieces|units|sets)?\s*(?:or less|or fewer|and below)|<=\s*\d|≤\s*\d`)},
}

func conditionSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, c := range conditionClasses {
		if c.re.MatchString(s) {
			out[c.name] = true
		}
	}
	return out
}

// changedConditions lists condition meanings that appear in only one of the two texts (e.g. "greater than" lost, "at least" added).
func changedConditions(before, after string) []string {
	b, a := conditionSet(before), conditionSet(after)
	var out []string
	for _, c := range conditionClasses {
		switch {
		case b[c.name] && !a[c.name]:
			out = append(out, "lost: "+c.name)
		case a[c.name] && !b[c.name]:
			out = append(out, "added: "+c.name)
		}
	}
	return out
}
