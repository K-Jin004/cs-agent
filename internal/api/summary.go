package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"cs-agent/internal/llm"
	"cs-agent/internal/store"
)

// Conversation summary: organizes the email exchange into "who the customer is, what they want, what they already told us, what we said, and what is unresolved".
// Uses: 1) the right-hand panel shows it to the salesperson so they do not ask the customer again; 2) it is reference for drafting, so the AI does not ask for known information either.
// The summary is AI-written and can be wrong: items with numbers that cannot be found in the original messages are marked unverified and are not given to the drafting model.

const summaryPrompt = `You are an assistant for a B2B salesperson. You organize the email exchange with one customer into a concise conversation summary.
The salesperson uses it to avoid asking the customer things they have already answered, and to avoid forgetting what they said or promised.

Output only one JSON object with these fields:
- "overview": one or two sentences: what the customer is discussing and how far things have got.
- "customer": information about the customer themselves (company, country/market, use, project); only when the emails state it explicitly.
- "needs": the products and requirements the customer asked about or wants (model, specs, quantity, certifications, target price, timing).
- "known": facts the customer provided themselves: never ask the customer for these again. For example quantity, destination, use, delivery deadline, target price, company information.
  A question the customer asks is not a fact: do not put it in "known" (questions go in "needs"). Do not put things we said in "known".
- "we_told": information we already told the customer, prices we quoted, things we promised.
- "open": unresolved issues, stating clearly who we are waiting on ("Waiting on customer: ..." or "We owe: ...").

Rules:
1. Write only what explicitly appears in the emails; do not speculate. Numbers, model numbers and dates must match the original character for character.
2. One short line per item, summarized in your own words rather than copying whole sentences from the emails. End with the source and date in parentheses: (customer, date) or (us, date).
3. When something later changed, keep only the latest version and mark it updated; remove resolved issues from "open".
4. Do not write what the emails do not mention, and do not write entries like "Not specified" or "Unknown"; use [] for a field with no content.
5. Write in English.

Example:
[Customer 2026-11-02]
Hi, we are a lighting distributor in Chile. Do you have 600x600 panels? We need about 300 pcs for an office project before March.
[Us 2026-11-03]
Yes, our DL-6060 is 600x600 mm, 40W. Price is USD 9.2/pc. I will check the lead time.
Output:
{"overview":"Chilean distributor asking about 600x600 panels for an office project; we quoted DL-6060 and owe the lead time.",
 "customer":["Lighting distributor in Chile (customer, 2026-11-02)"],
 "needs":["600x600 panels for an office project (customer, 2026-11-02)"],
 "known":["Quantity: about 300 pcs (customer, 2026-11-02)","Needed before March (customer, 2026-11-02)","Market: Chile (customer, 2026-11-02)"],
 "we_told":["DL-6060 is 600x600 mm, 40W (us, 2026-11-03)","Quoted USD 9.2/pc (us, 2026-11-03)"],
 "open":["We owe: lead time (us, 2026-11-03)"]}`

// conversationSummary is the summary structure stored in the database and returned to the frontend.
type conversationSummary struct {
	Overview string        `json:"overview"`
	Customer []summaryItem `json:"customer"`
	Needs    []summaryItem `json:"needs"`
	Known    []summaryItem `json:"known"`
	WeTold   []summaryItem `json:"we_told"`
	Open     []summaryItem `json:"open"`
}

type summaryItem struct {
	Text string `json:"text"`
	// Unverified: the item has a number that cannot be found in the original messages (the model may have made it up).
	Unverified bool `json:"unverified,omitempty"`
}

// rawSummary is the format the model outputs: every item is a string.
type rawSummary struct {
	Overview string   `json:"overview"`
	Customer []string `json:"customer"`
	Needs    []string `json:"needs"`
	Known    []string `json:"known"`
	WeTold   []string `json:"we_told"`
	Open     []string `json:"open"`
}

type summaryResponse struct {
	Summary       *conversationSummary `json:"summary"`
	UptoMessageID int64                `json:"upto_message_id"`
	UpdatedAt     *time.Time           `json:"updated_at"`
	// NewMessages is the number of exchanges since the summary; > 0 means the summary is out of date.
	NewMessages int `json:"new_messages"`
}

const summaryMaxMessages = 60 // on the first full pass, look at no more than this many recent messages

// getSummary GET /api/conversations/{id}/summary
func (s *Server) getSummary(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	sm, err := s.store.GetSummary(r.Context(), id)
	if err != nil {
		fail(w, 500, err)
		return
	}
	msgs, err := s.store.ListMessages(r.Context(), id)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, summaryResp(sm, msgs))
}

// refreshSummary POST /api/conversations/{id}/summary  {"full": false}
// With an old summary only the new messages are merged in (fast, and not limited by history length); full=true rebuilds from scratch.
func (s *Server) refreshSummary(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Full bool `json:"full"`
	}
	if r.ContentLength > 0 {
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fail(w, 400, err)
			return
		}
	}
	resp, err := s.summarize(r.Context(), id, in.Full)
	if err != nil {
		code := 502
		if errors.Is(err, errNothingToSummarize) {
			code = 409
		}
		fail(w, code, err)
		return
	}
	writeJSON(w, 200, resp)
}

var errNothingToSummarize = errors.New("this conversation has no sent messages to summarize yet")

func (s *Server) summarize(ctx context.Context, convID int64, full bool) (*summaryResponse, error) {
	if !s.llm.Enabled() {
		return nil, errors.New("LLM is not configured (set LLM_MODEL for Ollama, or LLM_PROVIDER=claude with ANTHROPIC_API_KEY)")
	}
	conv, err := s.store.GetConversation(ctx, convID)
	if err != nil {
		return nil, err
	}
	msgs, err := s.store.ListMessages(ctx, convID)
	if err != nil {
		return nil, err
	}
	sent := sentMessages(msgs)
	if len(sent) == 0 {
		return nil, errNothingToSummarize
	}
	prev, err := s.store.GetSummary(ctx, convID)
	if err != nil {
		return nil, err
	}
	last := sent[len(sent)-1].ID
	if prev != nil && !full && prev.UptoMessageID >= last {
		return summaryResp(prev, msgs), nil // no new messages
	}

	var b strings.Builder
	var newMsgs []store.Message
	if prev != nil && !full {
		for _, m := range sent {
			if m.ID > prev.UptoMessageID {
				newMsgs = append(newMsgs, m)
			}
		}
		var old conversationSummary
		if err := json.Unmarshal(prev.Content, &old); err == nil {
			b.WriteString("## Previous summary (update it, keeping the items that are still valid)\n")
			b.WriteString(summaryAsJSON(old))
			b.WriteString("\n\n## New emails since then\n")
		} else {
			newMsgs = nil // the old summary is broken: fall back to a full pass
		}
	}
	if newMsgs == nil {
		newMsgs = sent
		if len(newMsgs) > summaryMaxMessages {
			newMsgs = newMsgs[len(newMsgs)-summaryMaxMessages:]
		}
		b.Reset()
		b.WriteString("## Email thread\n")
	}
	fmt.Fprintf(&b, "(customer: %s)\n", conv.ContactName)
	for _, m := range newMsgs {
		who := "Customer"
		if m.Sender == "agent" {
			who = "Us"
		}
		fmt.Fprintf(&b, "[%s %s]\n%s\n\n", who, m.CreatedAt.Format("2006-01-02"), m.Content)
	}

	cctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	raw, err := s.completeSummary(cctx, b.String())
	if err != nil {
		return nil, err
	}
	var custOnly []store.Message
	for _, m := range sent {
		if m.Sender == "customer" {
			custOnly = append(custOnly, m)
		}
	}
	sum := verifySummary(raw, sentText(sent), sentText(custOnly))
	content, err := json.Marshal(sum)
	if err != nil {
		return nil, err
	}
	saved, err := s.store.SaveSummary(ctx, convID, content, last)
	if err != nil {
		return nil, err
	}
	return summaryResp(saved, msgs), nil
}

// completeSummary calls the model and parses the JSON; if parsing fails it retries once with a reminder.
func (s *Server) completeSummary(ctx context.Context, userMsg string) (*rawSummary, error) {
	call := func(msg string) (string, error) {
		turns := []llm.Turn{{Role: "user", Content: msg}}
		if jc, ok := s.llm.(llm.JSONCompleter); ok {
			return jc.CompleteJSON(ctx, summaryPrompt, turns, 1500)
		}
		return s.llm.Complete(ctx, summaryPrompt, turns, 1500)
	}
	text, err := call(userMsg)
	if err != nil {
		return nil, err
	}
	out, perr := parseSummary(text)
	if perr == nil {
		return out, nil
	}
	log.Printf("summary parse failed, retrying: %v", perr)
	text, err = call(userMsg + "\n## Note\nYour previous output was not valid JSON. Output only the JSON object, with the fields in the required format.")
	if err != nil {
		return nil, err
	}
	out, perr = parseSummary(text)
	if perr != nil {
		return nil, fmt.Errorf("the model did not return a valid summary: %w", perr)
	}
	return out, nil
}

// parseSummary extracts the JSON object from the model output (tolerating a ```json wrapper or extra text before and after).
func parseSummary(text string) (*rawSummary, error) {
	i, j := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if i < 0 || j <= i {
		return nil, errors.New("no JSON object in output")
	}
	var out rawSummary
	if err := json.Unmarshal([]byte(text[i:j+1]), &out); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.Overview) == "" && len(out.Known)+len(out.Needs)+len(out.WeTold)+len(out.Open)+len(out.Customer) == 0 {
		return nil, errors.New("summary is empty")
	}
	return &out, nil
}

// verifySummary marks items with "numbers not found in the original messages" and drops empty lines and duplicates.
func verifySummary(raw *rawSummary, source, customerSource string) *conversationSummary {
	have := numbers(source)
	conv := func(list []string) []summaryItem {
		out := []summaryItem{}
		seen := map[string]bool{}
		for _, t := range list {
			t = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(t), "-•* "))
			key := dedupeKey(t)
			if t == "" || seen[key] || emptyValueRe.MatchString(t) {
				continue
			}
			seen[key] = true
			it := summaryItem{Text: t}
			for n := range numbers(stripDates(t)) {
				if have[n] == 0 {
					it.Unverified = true
					break
				}
			}
			out = append(out, it)
		}
		return out
	}
	// "known" is "what the customer already told us": items the model tagged us, or whose numbers only appear in emails we sent, are moved to we_told;
	// a copied customer question is not a fact and is dropped (needs already has it).
	custNums := numbers(customerSource)
	var known, weTold []string
	for _, t := range raw.Known {
		if strings.HasSuffix(strings.TrimSpace(usTagRe.ReplaceAllString(custTagRe.ReplaceAllString(t, ""), "")), "?") {
			continue
		}
		onlyOurs := false
		for n := range numbers(stripDates(t)) {
			if custNums[n] == 0 && have[n] > 0 {
				onlyOurs = true
				break
			}
		}
		if usTagRe.MatchString(t) || onlyOurs {
			weTold = append(weTold, custWordRe.ReplaceAllString(t, "(us"))
		} else {
			known = append(known, t)
		}
	}
	weTold = append(raw.WeTold, weTold...)
	return &conversationSummary{
		Overview: strings.TrimSpace(raw.Overview),
		Customer: conv(raw.Customer),
		Needs:    conv(raw.Needs),
		Known:    conv(known),
		WeTold:   conv(weTold),
		Open:     conv(raw.Open),
	}
}

// dedupeKey compares after removing source tags, punctuation and is/are, so "Beam angle is 120 degrees" and "Beam angle: 120 degrees" count as duplicates.
func dedupeKey(t string) string {
	t = strings.ToLower(usTagRe.ReplaceAllString(custTagRe.ReplaceAllString(t, ""), ""))
	var b strings.Builder
	for _, w := range strings.FieldsFunc(t, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '.' && r != '/' }) {
		if w != "is" && w != "are" && w != "the" {
			b.WriteString(w + " ")
		}
	}
	return b.String()
}

// usTagRe matches a source tag at the end of an item that says it is us: "(us, 2026-11-22)"
var usTagRe = regexp.MustCompile(`(?i)\(\s*us\b[^)]*\)\s*$`)

var custWordRe = regexp.MustCompile(`(?i)\(\s*customer\b`)

var custTagRe = regexp.MustCompile(`(?i)\(\s*customer\b[^)]*\)\s*$`)

// emptyValueRe matches items with no information, like "Quantity: Not specified"
var emptyValueRe = regexp.MustCompile(`(?i)(^|:\s*)(not (specified|mentioned|provided|stated|given)|unknown|n/?a|none|tbd|-)\s*\.?\s*(\([^)]*\))?\s*$`)

// stripDates removes the "(customer, 2026-11-20)" date tags the model adds on request; the dates are not in the email bodies, so they must not count as fabricated.
var isoDateRe = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)

func stripDates(s string) string { return isoDateRe.ReplaceAllString(s, "") }

func summaryResp(sm *store.Summary, msgs []store.Message) *summaryResponse {
	resp := &summaryResponse{}
	sent := sentMessages(msgs)
	if sm == nil {
		resp.NewMessages = len(sent)
		return resp
	}
	var c conversationSummary
	if err := json.Unmarshal(sm.Content, &c); err != nil {
		resp.NewMessages = len(sent)
		return resp
	}
	resp.Summary = &c
	resp.UptoMessageID = sm.UptoMessageID
	t := sm.UpdatedAt
	resp.UpdatedAt = &t
	for _, m := range sent {
		if m.ID > sm.UptoMessageID {
			resp.NewMessages++
		}
	}
	return resp
}

func sentMessages(msgs []store.Message) []store.Message {
	var out []store.Message
	for _, m := range msgs {
		if m.Status == "sent" {
			out = append(out, m)
		}
	}
	return out
}

func sentText(sent []store.Message) string {
	var b strings.Builder
	for _, m := range sent {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}

// summaryAsJSON converts the summary back into the model's input format (string arrays), for incremental updates.
func summaryAsJSON(c conversationSummary) string {
	texts := func(items []summaryItem) []string {
		out := []string{}
		for _, it := range items {
			out = append(out, it.Text)
		}
		return out
	}
	b, _ := json.MarshalIndent(rawSummary{
		Overview: c.Overview, Customer: texts(c.Customer), Needs: texts(c.Needs),
		Known: texts(c.Known), WeTold: texts(c.WeTold), Open: texts(c.Open),
	}, "", "  ")
	return string(b)
}

// summaryBlock is the summary reference attached when drafting. It only includes verified items (every number can be found in the original messages).
func (s *Server) summaryBlock(ctx context.Context, convID int64) string {
	sm, err := s.store.GetSummary(ctx, convID)
	if err != nil || sm == nil {
		if err != nil {
			log.Printf("load summary (conv %d): %v", convID, err)
		}
		return ""
	}
	var c conversationSummary
	if json.Unmarshal(sm.Content, &c) != nil {
		return ""
	}
	var b strings.Builder
	section := func(title string, items []summaryItem) {
		var lines []string
		for _, it := range items {
			if !it.Unverified {
				lines = append(lines, "- "+it.Text)
			}
		}
		if len(lines) > 0 {
			b.WriteString(title + "\n" + strings.Join(lines, "\n") + "\n")
		}
	}
	section("What the customer already told us (do not ask again):", c.Known)
	section("What the customer needs:", c.Needs)
	section("What we already told the customer:", c.WeTold)
	section("Still unresolved:", c.Open)
	if b.Len() == 0 {
		return ""
	}
	return "## Conversation summary (compiled from earlier exchanges; do not ask the customer for information they already provided)\n" + b.String() + "\n"
}
