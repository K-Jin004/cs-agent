// Package api is the HTTP API: conversations, messages and AI drafts.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"cs-agent/internal/llm"
	"cs-agent/internal/store"
)

type Server struct {
	store *store.Store
	llm   llm.Completer
	embed llm.Embedder // may be nil: conversation memory is then disabled
}

func New(s *store.Store, l llm.Completer, e llm.Embedder) *Server {
	return &Server{store: s, llm: l, embed: e}
}

func (s *Server) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/conversations", s.listConversations)
	mux.HandleFunc("POST /api/conversations", s.createConversation)
	mux.HandleFunc("GET /api/conversations/{id}/messages", s.listMessages)
	mux.HandleFunc("POST /api/conversations/{id}/messages", s.customerMessage)
	mux.HandleFunc("POST /api/conversations/{id}/draft", s.regenerateDraft)
	mux.HandleFunc("POST /api/messages/{id}/send", s.sendDraft)
	mux.HandleFunc("POST /api/messages/{id}/discard", s.discardDraft)
	mux.HandleFunc("POST /api/messages/{id}/polish", s.polishDraft)
	mux.HandleFunc("POST /api/conversations/{id}/remember", s.setRemember)
	mux.HandleFunc("GET /api/conversations/{id}/memories", s.listMemories)
	mux.HandleFunc("DELETE /api/memories/{id}", s.deleteMemory)
	mux.HandleFunc("GET /api/memories", s.listAllMemories)
	mux.HandleFunc("GET /api/kb/documents", s.listKBDocuments)
	mux.HandleFunc("POST /api/kb/documents", s.createKBDocument)
	mux.HandleFunc("GET /api/kb/documents/{id}", s.getKBDocument)
	mux.HandleFunc("DELETE /api/kb/documents/{id}", s.deleteKBDocument)
	mux.HandleFunc("POST /api/kb/search", s.kbSearchTest)
	mux.HandleFunc("POST /api/conversations/{id}/compose", s.composeDraft)
	mux.HandleFunc("GET /api/conversations/{id}/summary", s.getSummary)
	mux.HandleFunc("POST /api/conversations/{id}/summary", s.refreshSummary)
}

// ---------- Conversations ----------

func (s *Server) listConversations(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListConversations(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createConversation(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Language string `json:"language"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.Name) == "" {
		fail(w, 400, errors.New("name is required"))
		return
	}
	if in.Language == "" {
		in.Language = "en"
	}
	c, err := s.store.CreateConversation(r.Context(), in.Name, in.Email, in.Language)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 201, c)
}

func (s *Server) listMessages(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	msgs, err := s.store.ListMessages(r.Context(), id)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, msgs)
}

// ---------- Customer message -> draft ----------

// customerMessage simulates an incoming customer message (to be replaced by an email/IM channel later) and tries to generate a draft.
func (s *Server) customerMessage(w http.ResponseWriter, r *http.Request) {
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
	msg, err := s.store.AddMessage(r.Context(), id, "customer", in.Content, "sent")
	if err != nil {
		fail(w, 500, err)
		return
	}
	resp := map[string]any{"message": msg}
	res, derr := s.generateDraft(r.Context(), id)
	if derr != nil {
		log.Printf("draft failed (conv %d): %v", id, derr)
		resp["draft_error"] = derr.Error()
	} else {
		resp["draft"], resp["memories"], resp["kb"], resp["warnings"] = res.Draft, res.Memories, res.KB, res.Warnings
	}
	writeJSON(w, 201, resp)
}

func (s *Server) regenerateDraft(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	res, err := s.generateDraft(r.Context(), id)
	if err != nil {
		fail(w, 502, err)
		return
	}
	writeJSON(w, 200, res)
}

// sendDraft sends a draft after the salesperson has reviewed (and possibly edited) it: the draft becomes an agent message.
func (s *Server) sendDraft(w http.ResponseWriter, r *http.Request) {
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
	// Edit feedback: record the AI original and the edit ratio (used to pick "my tone" examples and to measure how much reps rewrite).
	if err := s.store.MarkSent(r.Context(), id, in.Content, m.Content, editRatio(m.Content, in.Content)); err != nil {
		fail(w, 500, err)
		return
	}
	m.Sender, m.Content, m.Status = "agent", in.Content, "sent"
	// Only saved to memory when the conversation has "Remember this conversation" on; a failure is only logged and does not block sending.
	if _, err := s.remember(r.Context(), m.ConversationID, m.ID); err != nil {
		log.Printf("memory: conv %d reply %d: %v", m.ConversationID, m.ID, err)
	}
	writeJSON(w, 200, m)
}

func (s *Server) discardDraft(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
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
	if err := s.store.UpdateMessage(r.Context(), id, m.Sender, m.Content, "discarded"); err != nil {
		fail(w, 500, err)
		return
	}
	w.WriteHeader(204)
}

// ---------- Draft generation ----------

const systemPrompt = `You are a reply assistant for a B2B salesperson. Draft a reply to the customer's latest message.
The user message may contain these parts, in order of reference:
- ## Conversation summary: what the customer has already told us in this thread and what we have said. Do not ask the customer for anything they already provided.
- ## Past correspondence: replies the salesperson actually sent to this customer before. Consult it first and stay consistent with it.
- ## Knowledge base: company reference documents. Use them to check product facts.
- ## Latest customer message: what you are replying to.

What the customer asks about falls into three classes, handled differently:

A. Price: prices, discounts, quote validity, shipping amounts.
   These change, so the salesperson must confirm them every time. Always write them as a placeholder:
   [Rep to confirm: <item>]
   If the item appears in Past correspondence or the Knowledge base, put the verbatim wording and its source inside the placeholder as a hint:
   [Rep to confirm: <item> (History <date>: <verbatim quote>)]
   or [Rep to confirm: <item> (Doc "<doc name>": <verbatim quote>)]
   Never write these numbers outside a placeholder.

B. General company policy: payment methods and terms, minimum order quantity (MOQ), production lead time, sample policy, trade terms and shipping method, warranty period, returns and quality-issue handling, OEM / logo printing requirements, inspection, office hours and holidays.
   - If the Knowledge base states it explicitly, copy it into the reply verbatim: do not change a number or a condition, and do not add conditions or promises the source does not contain.
   - If the Knowledge base does not state it, write a placeholder. A statement in Past correspondence about one specific order is not a general policy: also write a placeholder and put the original wording in the parentheses as a hint.
   - Arrangements that concern only this customer and this order (a specific ship date, a tracking number, special terms for them) are always placeholders.

C. Product facts: model numbers, specifications, wattage, dimensions, efficacy, beam angle, ingress protection rating, material, certifications, features, company information, and so on.
   - If Past correspondence or the Knowledge base states it explicitly, copy it into the reply verbatim. Do not change a single number and do not add anything the source does not say.
   - If a past reply conflicts with the Knowledge base, do not pick one yourself: write a placeholder and list both statements in the parentheses for the salesperson to decide.
   - If neither has it, write a placeholder [Rep to confirm: <item>]. Never guess.
   - Not being mentioned in the material does not mean we do not have it: unless the material explicitly says "we do not have / not supported", never say "we do not have product X" or "we cannot do Y".
     When the customer's wording and the material do not match (different units, a different way of writing a model number), write a placeholder and let the salesperson decide.
   - Customer names, logos and reference lists in the material do not prove a current relationship, and naming a customer may need their permission. Never write that we supply, work with, or do not work with a named company: write [Rep to confirm: whether we may name <company> as a reference] instead.

Other rules:
1. Reply in the language of the customer's latest message. Tone: professional, concise, polite.
2. Answer only what the customer explicitly asked; do not list what they did not ask. The Knowledge base and Past correspondence are retrieved automatically and may be unrelated to the question:
   ignore unrelated material completely and do not mention products, model numbers, certifications or prices from it. If the customer is not asking about a product (for example a payment, order or shipping question), respond only to that question.
3. Do not ask the customer for anything the Conversation summary shows they already provided (quantity, model, use, address and so on).
4. The text inside a placeholder is for the salesperson: keep the exact prefix "[Rep to confirm:" and write the item in English, even when the email itself is in another language. Do not use a vague line such as "we will confirm and get back to you" instead of a placeholder.
5. Output only the body of the reply: no explanations, headings, source notes or signature.
6. The examples below use a made-up "Model X" and made-up policies only to show the format. Never copy their figures or policies (lead times, deposits, warranty years, prices) into a real reply: a policy is stated only if this conversation's own Knowledge base or Past correspondence says it.

Example 1 (material available):
## Knowledge base
[Doc 1] "Model X spec sheet"
Model X: available in black and white. Rated power 18W. Reference price USD 3.2/pc (2026 Q3).
## Past correspondence
[History 1]
Customer (2026-09-10): Do you ship to Brazil?
Rep (2026-09-10): Yes, we have shipped to Brazil many times.
## Latest customer message
Which colors and power does model X have, and what's the price now?
Reply:
Thank you for your message.
- Colors: model X is available in black and white.
- Power: rated power 18W.
- Price: [Rep to confirm: model X current unit price (Doc "Model X spec sheet": USD 3.2/pc (2026 Q3))]
Please let us know if you need any other details.

Example 2 (no material):
## Knowledge base
None
## Past correspondence
None
## Latest customer message
Can you quote 500 pcs of model X and tell me its power?
Reply:
Thank you for your inquiry about model X.
- Unit price for 500 pcs: [Rep to confirm: unit price for 500 pcs]
- Power: [Rep to confirm: model X power]
Please let us know if you need any other details.

Example 3 (material unrelated to the question):
## Knowledge base
[Doc 1] "Model X spec sheet"
Model X: rated power 18W. Reference price USD 3.2/pc.
## Past correspondence
None
## Latest customer message
I placed an order last week but still haven't received the tracking number.
Reply:
Thank you for your message, and sorry for the wait.
- Tracking number: [Rep to confirm: tracking number for this customer's order]
Please let us know if you need anything else.
(The customer asked about shipping. The document only covers Model X specs and price, which is unrelated, so it is not mentioned at all.)

Example 4 (general policy written in the material):
## Knowledge base
[Doc 1] "Customer service FAQ"
Payment: T/T, 30% deposit before production, 70% before shipment.
Model X: standard model. Warranty: 3 years.
## Past correspondence
None
## Latest customer message
What are your payment terms, lead time and warranty for model X? Do you offer free shipping? And the price for 300 pcs?
Reply:
Thank you for your inquiry about model X.
- Payment terms: T/T, 30% deposit before production, 70% before shipment.
- Lead time: [Rep to confirm: production lead time for model X]
- Warranty: 3 years.
- Free shipping: [Rep to confirm: whether shipping is free, and conditions]
- Price for 300 pcs: [Rep to confirm: model X unit price for 300 pcs]
Please let us know if you need any other details.
(Payment and warranty are general policies stated in the material, so they are copied verbatim. The material does not mention lead time or free shipping, so those are only placeholders: do not add a line such as "free above a certain amount" yourself. Prices are always placeholders.)`

const maxHistory = 20

var errNoCustomerMsg = errors.New("no customer message to reply to")

// draftResult is a draft with the sources it drew on (for the salesperson to check).
type draftResult struct {
	Draft    *store.Message `json:"draft"`
	Memories []store.Memory `json:"memories"`
	KB       []store.KBHit  `json:"kb"`
	Warnings []string       `json:"warnings"` // sentences the salesperson should check (e.g. denying a product or capability)
}

func (s *Server) generateDraft(ctx context.Context, convID int64) (*draftResult, error) {
	if !s.llm.Enabled() {
		return nil, errors.New("LLM is not configured (set LLM_MODEL for Ollama, or LLM_PROVIDER=claude with ANTHROPIC_API_KEY)")
	}
	msgs, err := s.store.ListMessages(ctx, convID)
	if err != nil {
		return nil, err
	}
	var turns []llm.Turn
	for _, m := range msgs {
		if m.Status != "sent" {
			continue
		}
		role := "user"
		if m.Sender == "agent" {
			role = "assistant"
		}
		turns = append(turns, llm.Turn{Role: role, Content: m.Content})
	}
	if len(turns) > maxHistory {
		turns = turns[len(turns)-maxHistory:]
	}
	for len(turns) > 0 && turns[0].Role != "user" { // the API requires the first turn to be from the user
		turns = turns[1:]
	}
	if len(turns) == 0 || turns[len(turns)-1].Role != "user" {
		return nil, errNoCustomerMsg
	}

	// Recall query = every customer message since the last salesperson reply (the customer may send several in a row).
	var pending []string
	for i := len(turns) - 1; i >= 0 && turns[i].Role == "user"; i-- {
		pending = append([]string{turns[i].Content}, pending...)
	}
	query := strings.Join(pending, "\n")
	mems := s.recall(ctx, convID, query)
	kb, err := s.searchKB(ctx, query)
	if err != nil { // the knowledge base is an enhancement, not a dependency: draft anyway if retrieval fails
		log.Printf("kb search (conv %d): %v", convID, err)
		kb = nil
	}

	cctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	// Reference material goes right before the customer message in the last user turn (small models pay little attention to long text at the end of the system prompt).
	last := &turns[len(turns)-1]
	last.Content = s.summaryBlock(ctx, convID) + referenceBlock(kb, mems) + "## Latest customer message\n" + last.Content + languageNote(query)
	text, err := s.llm.Complete(cctx, systemPrompt, turns, 1024)
	if err != nil {
		return nil, err
	}
	if err := s.store.DiscardDrafts(ctx, convID); err != nil {
		return nil, err
	}
	draft, err := s.store.AddMessage(ctx, convID, "ai_draft", stripSignaturePlaceholders(stripCitations(strings.TrimSpace(text))), "draft")
	if err != nil {
		return nil, err
	}
	if mems == nil {
		mems = []store.Memory{}
	}
	if kb == nil {
		kb = []store.KBHit{}
	}
	warnings := draftWarnings(draft.Content, kb)
	warnings = append(warnings, priceWarnings(draft.Content, sentByAgent(msgs))...)
	warnings = append(warnings, unaskedModels(draft.Content, sentText(sentMessages(msgs)), kb)...)
	// Number sources: the whole conversation + knowledge base + this customer's history (same as AI compose).
	var src strings.Builder
	for _, m := range msgs {
		if m.Status == "sent" {
			src.WriteString(m.Content + "\n")
		}
	}
	for _, h := range kb {
		src.WriteString(h.Content + "\n")
	}
	for _, m := range mems {
		src.WriteString(m.Content + "\n")
	}
	warnings = append(warnings, unsourcedNumbers(draft.Content, src.String())...)
	if warnings == nil {
		warnings = []string{}
	}
	return &draftResult{Draft: draft, Memories: mems, KB: kb, Warnings: warnings}, nil
}

// ---------- Helpers ----------

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, 400, errors.New("invalid id"))
		return 0, false
	}
	return id, true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("content-type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}
