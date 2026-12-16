package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"cs-agent/internal/llm"
	"cs-agent/internal/store"
)

// Once the salesperson has filled in the placeholders, "polish" rewrites the itemized draft into a fluent, complete reply.
// Safety does not rely on the model behaving:
//   1. placeholders still unfilled -> refuse to polish;
//   2. compare the number sets before and after in code; if any is missing, changed or added -> retry once automatically, and if it still differs, refuse and return the difference.

const polishPrompt = `You are an email polishing assistant for a B2B salesperson. The ## Draft to polish is a reply whose content the salesperson has already confirmed.
It often contains the salesperson's own shorthand notes typed in a hurry: fragments, abbreviations and missing words (for example "10% off if more than 60pcs", "lead time 4wks after deposit", "pls send PO").
Turn it into the body of a fluent, natural email in two steps:

Step 1. Make every line a complete sentence addressed to the customer. Expand shorthand into normal words (pls -> please, wks -> weeks, w/ -> with, asap -> as soon as possible, qty -> quantity),
add the missing subject and verb, and keep exactly the same meaning: the same numbers, the same units, the same conditions.
Step 2. Make it sound like this salesperson. The user message may contain ## My past replies: replies the salesperson actually sent before.
Copy their greeting and closing habits, sentence length, tone (formal or relaxed) and how they organize an answer.
Learn only the writing style from ## My past replies: facts, numbers, prices, terms, commitments and product information in them must never be carried into this email.
When there are no past replies, write a professional, concise business email.

Rules:
1. Use the same language as the draft.
2. Keep every number with the same value and the same unit or currency (8.5 stays 8.5, not 8.50; 2000 stays 2000, not 2,000 or "two thousand"; USD 85 stays USD 85). Only spacing and spelled-out units may change: "60pcs" may become "60 pcs" or "60 pieces", "4wks" may become "4 weeks".
3. Keep every condition exactly: "more than 60" must not become "60 or more" or "at least 60"; "up to" must not become "at least"; "if" must not be dropped.
   When the draft gives only a quantity ("if 60 pcs", "60pcs 10% off"), do not add "or more", "at least", "above" or "minimum": write it neutrally, e.g. "if you order 60 pcs" or "for an order of 60 pcs".
4. Do not add any information, number, commitment or product detail that is not in the draft, and do not remove any information from it. Model numbers and product names stay exactly as written.
5. Write paragraphs of normal sentences. Keep a list only when there are four or more separate items, and then every item must still be a complete sentence.
6. Do not add denials the draft does not have (for example "we do not have / we cannot"), and do not add terms the draft does not have (warranty, free of charge, MOQ, payment, lead time, etc.).
7. Do not use markdown bold, and avoid stock phrases such as "I hope this message finds you well".
8. Output only the rewritten body: no explanation, heading, source note or signature.

Example:
## Draft to polish
Thank you for your message.
- Price: USD 85/pc
- Discount: 10% off if more than 60pcs
- lead time 4wks after deposit
- if 200 pcs, 5 % off freight
Please let us know if you need any other details.
Rewritten:
Thank you for your message.

The price is USD 85 per piece, and we can offer 10% off if you order more than 60 pcs. The lead time is 4 weeks after we receive your deposit. If you order 200 pcs, we can also take 5% off the freight.

Please let us know if you need any other details.
(Same numbers, units and conditions. "more than 60" stays "more than 60", and "if 200 pcs" stays a plain quantity: no "or more" was added. Only the wording changed.)

Example (the whole draft is one short note):
## Draft to polish
over 300pcs 8%off, ship by fedex. 150pcs+ free sample. up to 2000pcs/month capacity
Rewritten:
For orders of over 300 pcs, we can offer 8% off, and the goods will be shipped by FedEx. For 150 pcs or more, we can provide a free sample. Our production capacity is up to 2000 pcs per month.
(Even a one-line note becomes complete sentences, each starting with a capital letter and ending with a full stop. "150pcs+" means 150 or more, so "or more" is correct there.)`

var (
	placeholderRe = regexp.MustCompile(`(?i)\[Rep to confirm\s*:[^\]]*\]`)
	numberRe      = regexp.MustCompile(`\d+(?:[.,]\d+)*`)
	thousandsRe   = regexp.MustCompile(`^\d{1,3}(,\d{3})+(\.\d+)?$`)
)

// numbers extracts the numbers in a text, normalizes them and counts them ("2,000" = "2000", "8.50" = "8.5").
func numbers(s string) map[string]int {
	out := map[string]int{}
	for _, raw := range numberRe.FindAllString(s, -1) {
		n := raw
		// thousands separators: 1,000 / 12,500,000
		if thousandsRe.MatchString(n) {
			n = strings.ReplaceAll(n, ",", "")
		}
		n = strings.ReplaceAll(n, ",", ".") // European decimal comma: 8,5
		if f, err := strconv.ParseFloat(n, 64); err == nil {
			n = strconv.FormatFloat(f, 'f', -1, 64)
		}
		out[n]++
	}
	return out
}

// diffNumbers returns the numbers the original has but the new text lacks, and the numbers the new text adds (compared by number of occurrences).
func diffNumbers(before, after string) (missing, added []string) {
	b, a := numbers(before), numbers(after)
	for n, c := range b {
		if a[n] < c {
			missing = append(missing, n)
		}
	}
	for n, c := range a {
		if b[n] < c {
			added = append(added, n)
		}
	}
	sort.Strings(missing)
	sort.Strings(added)
	return
}

type polishError struct {
	Error        string   `json:"error"`
	Placeholders []string `json:"placeholders,omitempty"`
	Missing      []string `json:"missing,omitempty"`
	Added        []string `json:"added,omitempty"`
	AddedTerms   []string `json:"added_terms,omitempty"` // commercial-term words the polished text added
	AddedDenial  bool     `json:"added_denial,omitempty"`
	// ChangedConditions: quantity or range conditions whose meaning changed ("more than 60" became "at least 60").
	ChangedConditions []string `json:"changed_conditions,omitempty"`
	Candidate         string   `json:"candidate,omitempty"` // a polished text that failed the checks, for viewing only
}

// polishDraft POST /api/messages/{id}/polish {"content": "the salesperson's edited draft"}
// Only returns the polished text and does not touch the database; after the salesperson confirms it is sent through the usual "review and send".
func (s *Server) polishDraft(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.Content) == "" {
		fail(w, 400, errors.New("content is required"))
		return
	}
	m, err := s.store.GetMessage(r.Context(), id)
	if err != nil {
		fail(w, 404, err)
		return
	}
	if m.Status != "draft" {
		fail(w, 409, errors.New("message is not a pending draft"))
		return
	}
	if !s.llm.Enabled() {
		fail(w, 400, errors.New("LLM is not configured"))
		return
	}
	if ph := placeholderRe.FindAllString(in.Content, -1); len(ph) > 0 {
		writeJSON(w, 422, polishError{
			Error:        fmt.Sprintf("%d placeholder(s) still unfilled. Fill them in before polishing", len(ph)),
			Placeholders: ph,
		})
		return
	}

	// Consult "my past replies": search all remembered conversations with the customer message this reply answers.
	msgs, err := s.store.ListMessages(r.Context(), m.ConversationID)
	if err != nil {
		fail(w, 500, err)
		return
	}
	refs := s.styleRefs(r.Context(), m.ConversationID, polishQuery(msgs, in.Content))
	if refs == nil {
		refs = []store.Memory{}
	}

	var last polishError
	feedback := ""
	for attempt := 1; attempt <= polishAttempts; attempt++ {
		out, err := s.polishOnce(r.Context(), in.Content, refs, feedback)
		if err != nil {
			fail(w, 502, err)
			return
		}
		missing, added := diffNumbers(in.Content, out)
		leftover := placeholderRe.FindAllString(out, -1)
		terms := addedTerms(in.Content, out)
		denial := hasNegation(out) && !hasNegation(in.Content)
		conds := changedConditions(in.Content, out)
		if len(missing) == 0 && len(added) == 0 && len(leftover) == 0 && len(terms) == 0 && !denial && len(conds) == 0 {
			total := 0
			for _, c := range numbers(in.Content) {
				total += c
			}
			writeJSON(w, 200, map[string]any{"content": out, "numbers_checked": total, "attempts": attempt, "references": refs})
			return
		}
		log.Printf("polish msg %d attempt %d rejected: missing=%v added=%v terms=%v denial=%v conditions=%v", id, attempt, missing, added, terms, denial, conds)
		last = polishError{
			ChangedConditions: conds,
			Error:             "The polished text does not match the original content, so it was rejected. Your draft is unchanged",
			Missing:           missing,
			Added:             added,
			AddedTerms:        terms,
			AddedDenial:       denial,
			Candidate:         out,
		}
		feedback = polishFeedback(out, last)
	}
	writeJSON(w, 422, last)
}

// polishQuery is the query used to find "my past replies": the customer messages sent after the last salesperson reply;
// when there are none (for example a proactive follow-up) the reply draft itself is used.
func polishQuery(msgs []store.Message, draft string) string {
	var pending []string
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Status != "sent" {
			continue
		}
		if m.Sender == "agent" {
			break
		}
		pending = append([]string{m.Content}, pending...)
	}
	if len(pending) == 0 {
		return draft
	}
	return strings.Join(pending, "\n")
}

// polishAttempts: a rejected version is sent back with the reason, so the model can fix that one point instead of guessing again.
const polishAttempts = 3

// polishFeedback tells the model what was wrong with its last version.
func polishFeedback(prev string, e polishError) string {
	var why []string
	if len(e.Missing) > 0 {
		why = append(why, "these numbers from the draft are missing or changed: "+strings.Join(e.Missing, ", "))
	}
	if len(e.Added) > 0 {
		why = append(why, "you added numbers the draft does not have: "+strings.Join(e.Added, ", "))
	}
	if len(e.AddedTerms) > 0 {
		why = append(why, "you added terms the draft does not have: "+strings.Join(e.AddedTerms, ", "))
	}
	if e.AddedDenial {
		why = append(why, "you added a denial (\"we do not / cannot\") the draft does not have")
	}
	for _, c := range e.ChangedConditions {
		switch {
		case strings.HasPrefix(c, "added: "):
			why = append(why, "you added a \""+strings.TrimPrefix(c, "added: ")+"\" condition the draft does not state; write the quantity exactly as the draft gives it (e.g. \"if you order 60 pcs\")")
		default:
			why = append(why, "you dropped the \""+strings.TrimPrefix(c, "lost: ")+"\" condition; keep it with the same meaning")
		}
	}
	if len(why) == 0 {
		return ""
	}
	return "## Your previous version (rejected)\n" + prev + "\n\n## Why it was rejected\n- " + strings.Join(why, "\n- ") +
		"\nRewrite the draft again, fixing only these points."
}

func (s *Server) polishOnce(ctx context.Context, draft string, refs []store.Memory, feedback string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	var b strings.Builder
	if len(refs) > 0 {
		b.WriteString("## My past replies (learn the writing style only; do not use the content)\n")
		for i, m := range refs {
			fmt.Fprintf(&b, "[Example %d]\n%s\n\n", i+1, m.Content)
		}
	}
	b.WriteString("## Draft to polish\n" + draft)
	if feedback != "" {
		b.WriteString("\n\n" + feedback)
	}
	text, err := s.llm.Complete(cctx, polishPrompt, []llm.Turn{{Role: "user", Content: b.String()}}, 1024)
	if err != nil {
		return "", err
	}
	return tidySentences(stripSignaturePlaceholders(stripCitations(strings.TrimSpace(text)))), nil
}

// Source notes may only appear inside a placeholder's parentheses (they are for the salesperson). In the body they would be sent to the customer,
// so code strips them rather than relying on the model obeying "do not add source notes".
// A note can contain nested parentheses (for example "(Similar Q&A: Customer (2026-11-21): ...)"), so the match runs to the last closing parenthesis on the line.
var citationRe = regexp.MustCompile(`\s*\((?:Doc\s+["“][^"”]*["”]|History\s+\d{4}-\d{2}-\d{2}[^:\n]*|Similar Q&A|Other customer[^:\n]*)\s*:[^\n]*\)`)

// The model occasionally copies the template tokens from the prompt verbatim.
var templateTokens = strings.NewReplacer("<verbatim quote>", "", "<date>", "", "<doc name>", "", "<item>", "")

func stripCitations(s string) string {
	s = templateTokens.Replace(s)
	var b strings.Builder
	last := 0
	for _, loc := range placeholderRe.FindAllStringIndex(s, -1) {
		b.WriteString(citationRe.ReplaceAllString(s[last:loc[0]], ""))
		b.WriteString(s[loc[0]:loc[1]])
		last = loc[1]
	}
	b.WriteString(citationRe.ReplaceAllString(s[last:], ""))
	return b.String()
}
