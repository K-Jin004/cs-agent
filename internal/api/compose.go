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
	"strings"
	"time"

	"cs-agent/internal/llm"
	"cs-agent/internal/store"
)

// Salesperson-initiated drafting: when the customer has sent nothing new, the salesperson gives a short instruction ("follow up", "chase payment") or a rough draft,
// and the AI writes an email draft from the conversation log, the knowledge base, this customer's memory and the salesperson's own tone.

const composePrompt = `You are a letter-writing assistant for a B2B salesperson. The salesperson now wants to write to a customer on their own initiative (the customer has not necessarily sent anything new).
The user message contains: ## Salesperson's instruction, ## Conversation log, ## Past correspondence (earlier replies to this customer),
## Knowledge base (company reference documents; use them to check product facts), ## My tone examples, and possibly a ## Conversation summary (information the customer already provided: do not ask for it again).
Order of authority: the salesperson's instruction > the conversation log > past correspondence > the knowledge base.

Most important: the salesperson's instruction overrides all reference material. What the salesperson says is fact, and where the knowledge base is silent the salesperson decides.
The draft must never say the opposite of the instruction (for example, if the instruction is "Yes", the draft must not say "we do not have / we cannot").

How to write:
1. Write according to the salesperson's instruction. The instruction may be:
   - a short answer to a customer question (for example the customer asked "Do you make X?" and the instruction is "Yes" = an affirmative answer; "No" = a negative answer);
   - a task (for example "follow up", "chase the payment");
   - a rough draft: keep every piece of information and every number in it, and only rewrite it into a fluent, professional email.
   When the instruction gives parameters (wattage, size, quantity, lead time...), use only those parameters:
   do not look in the knowledge base for a "similar model" to replace or add to them, and do not write parameters that differ from the instruction.
2. Pick up naturally from the conversation log: know where the last exchange stopped, how long ago it was, what the customer has not answered yet, and what we are waiting for.
   For example, in a follow-up mention the quote we last sent or the product the customer asked about, and politely ask how things stand. Do not push hard.
3. Imitate the greeting, opening and closing habits and sentence length in ## My tone examples; learn the tone only and never use their content.
4. Use the language used with the customer in the conversation; when there is no conversation, use the conversation's language setting.
5. Open with a greeting (for example "Hi Tom,", using the customer's first name, not the company name).
6. Write like a real salesperson: get to the point and keep sentences short. Do not restate the customer's question,
   and avoid stock phrases such as "Thank you for your message asking about...", "I hope this message finds you well" and
   "We are pleased to inform you". Do not use markdown bold.

Fact rules:
- Numbers and facts written in the salesperson's instruction can be used directly.
- Content the salesperson already sent to the customer (lines starting with "Me") in the conversation log can be quoted (for example "our quote of Nov 21").
- Use product information from Past correspondence and the Knowledge base only when the instruction asks you to introduce a product or answer a product question, and copy it verbatim;
  when a past reply conflicts with the knowledge base, write a placeholder and list both statements;
  do not list product parameters or repeat a whole quote in follow-ups, payment chasers or sample-shipping notices.
- Price lists in the Knowledge base are internal reference: never write any price or discount outside a placeholder;
  when a price is needed, use only one written in the instruction or one that "Me" already quoted to the customer in the conversation log; otherwise write a placeholder.
- Never invent a price or a discount. For payment terms, MOQ, lead time, samples, shipping, warranty, returns and other general policies, use only what the instruction says
  or what the Knowledge base states explicitly (verbatim, with no added conditions); if neither has it, write a placeholder: [Rep to confirm: <item>]. Do not invent new commitments.
- Do not make up things the customer said; not being mentioned in the material does not mean we do not have it, so do not deny a product.

Output only the body of the email: no heading, no explanation, no source notes, and no signature (name, company, phone).`

const (
	composeHistory  = 20
	toneExamples    = 4
	toneMinChars    = 40
	toneMinEdit     = 0.3 // only replies edited by 30% or more count as the salesperson's own writing
	composeMaxInstr = 4000
)

// composeDraft POST /api/conversations/{id}/compose {"instruction": "..."}
func (s *Server) composeDraft(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Instruction string `json:"instruction"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.Instruction) == "" {
		fail(w, 400, errors.New("instruction is required"))
		return
	}
	if len([]rune(in.Instruction)) > composeMaxInstr {
		fail(w, 400, fmt.Errorf("instruction too long (max %d chars)", composeMaxInstr))
		return
	}
	res, err := s.compose(r.Context(), id, strings.TrimSpace(in.Instruction))
	if err != nil {
		fail(w, 502, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) compose(ctx context.Context, convID int64, instruction string) (*draftResult, error) {
	if !s.llm.Enabled() {
		return nil, errors.New("LLM is not configured")
	}
	conv, err := s.store.GetConversation(ctx, convID)
	if err != nil {
		return nil, err
	}
	msgs, err := s.store.ListMessages(ctx, convID)
	if err != nil {
		return nil, err
	}
	var sent []store.Message
	for _, m := range msgs {
		if m.Status == "sent" {
			sent = append(sent, m)
		}
	}
	if len(sent) > composeHistory {
		sent = sent[len(sent)-composeHistory:]
	}

	// Retrieval query = instruction + the latest customer message (a short instruction such as "follow up" carries little information by itself).
	query := instruction
	for i := len(sent) - 1; i >= 0; i-- {
		if sent[i].Sender == "customer" {
			query += "\n" + sent[i].Content
			break
		}
	}
	mems := s.recall(ctx, convID, query)
	kb, err := s.searchKB(ctx, query)
	if err != nil {
		log.Printf("compose kb search (conv %d): %v", convID, err)
		kb = nil
	}
	tone, err := s.store.RecentAgentReplies(ctx, convID, toneExamples, toneMinChars, toneMinEdit)
	if err != nil {
		log.Printf("compose tone examples (conv %d): %v", convID, err)
	}

	// The model never sees amounts from the knowledge base (internal price lists) when composing: what it cannot see it cannot leak.
	// Product parameters are kept as they are; prices come from the salesperson's instruction or from what was already quoted to the customer.
	kbForModel := make([]store.KBHit, len(kb))
	for i, h := range kb {
		h.Content = moneyRe.ReplaceAllString(h.Content, "[internal price, rep to confirm]")
		kbForModel[i] = h
	}
	transcript := transcriptBlock(sent, conv)
	var b strings.Builder
	fmt.Fprintf(&b, "## Salesperson's instruction\n%s\n\n", instruction)
	b.WriteString(transcript)
	b.WriteString(s.summaryBlock(ctx, convID))
	b.WriteString(situationBlock(sent))
	b.WriteString(referenceBlock(kbForModel, mems))
	b.WriteString("## My tone examples (learn the tone only; do not use the content)\n")
	if len(tone) == 0 {
		b.WriteString("None\n")
	}
	for i, t := range tone {
		fmt.Fprintf(&b, "[Example %d]\n%s\n\n", i+1, t)
	}

	cctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	userMsg := b.String()
	clean := func(t string) string {
		t = stripSignaturePlaceholders(stripCitations(strings.TrimSpace(t)))
		if len(sent) > 0 && sent[len(sent)-1].Sender == "agent" {
			t = stripThanksOpener(t)
		}
		return addGreeting(t, conv)
	}
	text, err := s.llm.Complete(cctx, composePrompt, []llm.Turn{{Role: "user", Content: userMsg}}, 1024)
	if err != nil {
		return nil, err
	}
	text = clean(text)
	// The instruction is affirmative but the draft denies -> rewrite once with an explicit reminder (small models are often misled by "the knowledge base does not mention it").
	contradiction := isAffirmative(instruction) && hasNegation(text)
	if contradiction {
		log.Printf("compose conv %d: draft contradicts affirmative instruction %q, retrying", convID, instruction)
		retry := userMsg + "\n## Note\nThe salesperson's answer is affirmative (" + instruction + "). The previous draft said no, which is wrong. " +
			"Rewrite it as an affirmative answer without phrases such as \"we do not have / we cannot / we do not make\"; use a placeholder for specific parameters the material does not state.\n"
		if t, err := s.llm.Complete(cctx, composePrompt, []llm.Turn{{Role: "user", Content: retry}}, 1024); err == nil {
			text = clean(t)
			contradiction = hasNegation(text)
		}
	}
	if err := s.store.DiscardDrafts(ctx, convID); err != nil {
		return nil, err
	}
	draft, err := s.store.AddMessage(ctx, convID, "ai_draft", text, "draft")
	if err != nil {
		return nil, err
	}

	// Every number in the draft must be found in some source (instruction / conversation / knowledge base / memory), otherwise warn the salesperson.
	var src strings.Builder
	src.WriteString(instruction + "\n" + transcript)
	for _, h := range kb {
		src.WriteString(h.Content + "\n")
	}
	for _, m := range mems {
		src.WriteString(m.Content + "\n")
	}
	warnings := draftWarnings(text, kb)
	if hasNegation(instruction) || negWordRe.MatchString(instruction) {
		// The negation came from the salesperson, so no "no basis in the knowledge base" warning is needed.
		warnings = dropNegationWarnings(warnings)
	}
	if contradiction {
		warnings = append([]string{"The draft contradicts your instruction (you said yes, the draft says no). One automatic rewrite did not fix it; please edit it by hand"}, warnings...)
	}
	warnings = append(warnings, priceWarnings(text, instruction+"\n"+sentByAgent(sent))...)
	warnings = append(warnings, unsourcedNumbers(text, src.String())...)
	if warnings == nil {
		warnings = []string{}
	}
	if mems == nil {
		mems = []store.Memory{}
	}
	if kb == nil {
		kb = []store.KBHit{}
	}
	return &draftResult{Draft: draft, Memories: mems, KB: kb, Warnings: warnings}, nil
}

// transcriptBlock lays out the conversation as a dated log and notes how many days ago the last message was sent (useful for follow-ups).
func transcriptBlock(sent []store.Message, conv *store.Conversation) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Conversation log (customer: %s, conversation language: %s)\n", conv.ContactName, conv.Language)
	if len(sent) == 0 {
		b.WriteString("No exchange yet: this is the first email to this customer.\n\n")
		return b.String()
	}
	for _, m := range sent {
		who := "Customer"
		if m.Sender == "agent" {
			who = "Me"
		}
		fmt.Fprintf(&b, "%s (%s): %s\n", who, m.CreatedAt.Format(dateFmt), m.Content)
	}
	last := sent[len(sent)-1]
	days := int(time.Since(last.CreatedAt).Hours() / 24)
	who := "the customer"
	if last.Sender == "agent" {
		who = "me"
	}
	fmt.Fprintf(&b, "(The last message was sent by %s, %d days ago)\n\n", who, days)
	return b.String()
}

// dateFmt gives both the ISO date and the English month-day form, so the model writes dates naturally in emails.
const dateFmt = "2006-01-02 (Jan 2)"

// situationBlock works out the situation in code and tells the model what kind of email this is (small models infer it unreliably).
func situationBlock(sent []store.Message) string {
	if len(sent) == 0 {
		return "## Current situation\nThis is the first email to this customer: briefly introduce yourself, then write according to the instruction.\n\n"
	}
	last := sent[len(sent)-1]
	days := int(time.Since(last.CreatedAt).Hours() / 24)
	if last.Sender == "agent" {
		when := fmt.Sprintf("%d days ago", days)
		if days == 0 {
			when = "today"
		}
		return fmt.Sprintf(`## Current situation
The customer has not replied to my previous email, sent %s (%s). If the instruction is a follow-up:
- the customer has sent nothing new, so do not write "Thank you for your message/reply" or similar thanks for an email;
- do not repeat the content and numbers of the previous email: one sentence mentioning it (date and subject) is enough;
- politely ask whether they have seen it and whether they have questions or need more material;
- keep it short, 3 to 5 sentences.

`, when, last.CreatedAt.Format(dateFmt))
	}
	return "## Current situation\nThe customer sent a new message that I have not answered yet. The salesperson's instruction is the gist of my answer to it: " +
		"answer the customer directly around it, do not contradict it, and do not restate the customer's question.\n\n"
}

// When the customer has sent nothing new the model still often opens with "thanks for your email"; in a follow-up that sentence is removed.
var thanksOpenerRe = regexp.MustCompile(`(?i)^\s*(?:(?:hi|dear|hello)\s+[^\n,]*,\s*\n+)?\s*thank(?:s| you) (?:so much )?for your (?:message|reply|email|response|inquiry)[^.!\n]*[.!]?\s*`)

func stripThanksOpener(s string) string {
	loc := thanksOpenerRe.FindStringSubmatchIndex(s)
	if loc == nil {
		return s
	}
	// Keep the greeting line (Dear John,) and drop only the thank-you sentence.
	head := s[:loc[1]]
	greeting := regexp.MustCompile(`(?i)^\s*(?:hi|dear|hello)\s+[^\n,]*,\s*\n+`).FindString(head)
	return strings.TrimSpace(greeting + s[loc[1]:])
}

// unsourcedNumbers finds numbers in the draft body (outside placeholders) that appear in none of the sources.
func unsourcedNumbers(draft, sources string) []string {
	have := numbers(sources)
	var missing []string
	for n := range numbers(placeholderRe.ReplaceAllString(draft, "")) {
		if have[n] == 0 {
			missing = append(missing, n)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	return []string{fmt.Sprintf("The draft has numbers not found in any source: %s. The model may have made them up; please check", strings.Join(missing, ", "))}
}

// affirmativeRe matches short affirmative answers: "Yes", "Sure, we can", etc.
var affirmativeRe = regexp.MustCompile(`(?i)^\s*(yes|yep|yeah|sure|of course|certainly|ok|okay|we do|we can|we have)`)

func isAffirmative(instruction string) bool {
	return len([]rune(instruction)) <= 60 && affirmativeRe.MatchString(instruction)
}

func hasNegation(draft string) bool {
	for _, sent := range sentences(placeholderRe.ReplaceAllString(draft, "")) {
		if negationRe.MatchString(sent) {
			return true
		}
	}
	return false
}

// editRatio is the share of the draft the salesperson changed: 1 - word-level longest common subsequence / word count of the longer side. 0 = sent as is, 1 = fully rewritten.
func editRatio(original, final string) float64 {
	a, b := strings.Fields(original), strings.Fields(final)
	if len(a) == 0 && len(b) == 0 {
		return 0
	}
	if len(a) == 0 || len(b) == 0 {
		return 1
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			switch {
			case a[i-1] == b[j-1]:
				cur[j] = prev[j-1] + 1
			case prev[j] >= cur[j-1]:
				cur[j] = prev[j]
			default:
				cur[j] = cur[j-1]
			}
		}
		prev, cur = cur, prev
	}
	return 1 - float64(prev[len(b)])/float64(max(len(a), len(b)))
}

func dropNegationWarnings(ws []string) []string {
	var out []string
	for _, w := range ws {
		if !strings.HasPrefix(w, "The draft denies a product or capability") {
			out = append(out, w)
		}
	}
	return out
}

var (
	greetingRe = regexp.MustCompile(`(?i)^\s*(?:(?:hi|hello|dear|hey|hola|estimad[oa]|bonjour|cher|ch[eè]re|hallo|guten tag)\b|sehr geehrte|здравствуйте|مرحبا)`)
	greetings  = map[string]string{"en": "Hi %s,", "es": "Hola %s,", "fr": "Bonjour %s,", "de": "Hallo %s,"}
)

// addGreeting adds a greeting such as "Hi Tom," from the customer name (first word) and the conversation language when the draft has none.
func addGreeting(text string, conv *store.Conversation) string {
	if greetingRe.MatchString(text) {
		return text
	}
	f, ok := greetings[conv.Language]
	name := strings.Fields(strings.Split(conv.ContactName, "(")[0])
	if !ok || len(name) == 0 {
		return text
	}
	return fmt.Sprintf(f, name[0]) + "\n\n" + text
}
