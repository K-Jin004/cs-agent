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

	"cs-agent/internal/store"
)

const (
	recallTopK    = 3
	recallMaxDist = 0.55 // cosine-distance threshold; anything above is treated as unrelated (a bge-m3 rule of thumb, to be re-tuned on real data)
	styleTopK     = 3    // number of "my past replies" consulted when polishing
	styleMaxDist  = 0.55
)

// remember saves "the customer messages before this salesperson reply and after the previous one + this reply" as one memory.
// It only takes effect when the conversation has "Remember this conversation" on, and only records what the salesperson reviewed and sent. It returns whether a new memory was saved.
func (s *Server) remember(ctx context.Context, convID, replyID int64) (bool, error) {
	conv, err := s.store.GetConversation(ctx, convID)
	if err != nil {
		return false, err
	}
	if !conv.Remember {
		return false, nil
	}
	if s.embed == nil || !s.embed.Enabled() {
		return false, errors.New("embedding model not configured (EMBED_MODEL)")
	}
	if done, err := s.store.HasMemory(ctx, replyID); err != nil || done {
		return false, err
	}
	msgs, err := s.store.ListMessages(ctx, convID)
	if err != nil {
		return false, err
	}
	idx := -1
	for i, m := range msgs {
		if m.ID == replyID {
			idx = i
			break
		}
	}
	if idx < 0 || msgs[idx].Sender != "agent" || msgs[idx].Status != "sent" {
		return false, nil
	}
	var customer []store.Message
	for i := idx - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Status != "sent" {
			continue
		}
		if m.Sender == "agent" {
			break
		}
		customer = append([]store.Message{m}, customer...)
	}

	reply := msgs[idx]
	var b strings.Builder
	sourceIDs := []int64{}
	for _, m := range customer {
		fmt.Fprintf(&b, "Customer (%s): %s\n", m.CreatedAt.Format("2006-01-02"), m.Content)
		sourceIDs = append(sourceIDs, m.ID)
	}
	fmt.Fprintf(&b, "Rep (%s): %s", reply.CreatedAt.Format("2006-01-02"), reply.Content)
	sourceIDs = append(sourceIDs, reply.ID)
	content := b.String()

	ectx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	vecs, err := s.embed.Embed(ectx, []string{content})
	if err != nil {
		return false, fmt.Errorf("embed reply %d: %w", replyID, err)
	}
	if err := s.store.AddMemory(ctx, conv.ContactID, convID, replyID, sourceIDs, content, vecs[0]); err != nil {
		return false, fmt.Errorf("save reply %d: %w", replyID, err)
	}
	log.Printf("memory: saved reply %d (contact %d, %d source msgs)", replyID, conv.ContactID, len(sourceIDs))
	return true, nil
}

// ---------- Memory API ----------

// setRemember POST /api/conversations/{id}/remember {"remember":true|false}
// When switched on, replies already sent in this conversation are saved as memories right away (like "remember a conversation" in nexus-agent).
func (s *Server) setRemember(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Remember bool `json:"remember"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, 400, errors.New("remember (bool) is required"))
		return
	}
	if in.Remember && (s.embed == nil || !s.embed.Enabled()) {
		fail(w, 400, errors.New("embedding model not configured (EMBED_MODEL)"))
		return
	}
	if err := s.store.SetRemember(r.Context(), id, in.Remember); err != nil {
		fail(w, 404, err)
		return
	}
	saved := 0
	if in.Remember {
		msgs, err := s.store.ListMessages(r.Context(), id)
		if err != nil {
			fail(w, 500, err)
			return
		}
		for _, m := range msgs {
			if m.Sender != "agent" || m.Status != "sent" {
				continue
			}
			ok, err := s.remember(r.Context(), id, m.ID)
			if err != nil {
				fail(w, 502, err)
				return
			}
			if ok {
				saved++
			}
		}
	}
	writeJSON(w, 200, map[string]any{"remember": in.Remember, "saved": saved})
}

// listMemories GET /api/conversations/{id}/memories returns all memories of the customer this conversation belongs to.
func (s *Server) listMemories(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	conv, err := s.store.GetConversation(r.Context(), id)
	if err != nil {
		fail(w, 404, err)
		return
	}
	mems, err := s.store.ListContactMemories(r.Context(), conv.ContactID)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, mems)
}

// deleteMemory DELETE /api/memories/{id}
func (s *Server) deleteMemory(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteMemory(r.Context(), id); err != nil {
		fail(w, 500, err)
		return
	}
	w.WriteHeader(204)
}

// recall is for drafting: it only searches Q&A from THIS customer's past conversations, to stay consistent with what was said to them.
// Other customers' memories do not take part in drafting (those are someone else's terms); they are used only as tone and answering-style references when polishing, see styleRefs.
// On failure it returns nothing and does not block the draft.
func (s *Server) recall(ctx context.Context, convID int64, query string) []store.Memory {
	vec, conv := s.embedQuery(ctx, convID, query)
	if vec == nil {
		return nil
	}
	mems, err := s.store.SearchMemories(ctx, conv.ContactID, convID, vec, recallTopK, recallMaxDist)
	if err != nil {
		log.Printf("recall: search: %v", err)
		return nil
	}
	return mems
}

// styleRefs is for polishing: it looks through ALL remembered conversations for similar questions to see how the salesperson answered then.
// It is used only to learn tone and answering style; other customers' amounts, percentages and names are masked first.
func (s *Server) styleRefs(ctx context.Context, convID int64, query string) []store.Memory {
	vec, conv := s.embedQuery(ctx, convID, query)
	if vec == nil {
		return nil
	}
	own, err := s.store.SearchMemories(ctx, conv.ContactID, convID, vec, styleTopK, styleMaxDist)
	if err != nil {
		log.Printf("style refs: search: %v", err)
	}
	others, err := s.store.SearchOtherMemories(ctx, conv.ContactID, vec, styleTopK, styleMaxDist)
	if err != nil {
		log.Printf("style refs: search others: %v", err)
	}
	for i := range others {
		others[i].Content = maskOtherCustomer(others[i].Content, others[i].ContactName)
	}
	all := append(own, others...)
	sort.Slice(all, func(i, j int) bool { return all[i].Distance < all[j].Distance })
	if len(all) > styleTopK {
		all = all[:styleTopK]
	}
	return all
}

func (s *Server) embedQuery(ctx context.Context, convID int64, query string) ([]float32, *store.Conversation) {
	if s.embed == nil || !s.embed.Enabled() || strings.TrimSpace(query) == "" {
		return nil, nil
	}
	conv, err := s.store.GetConversation(ctx, convID)
	if err != nil {
		log.Printf("recall: get conversation %d: %v", convID, err)
		return nil, nil
	}
	ectx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	vecs, err := s.embed.Embed(ectx, []string{query})
	if err != nil {
		log.Printf("recall: embed: %v", err)
		return nil, nil
	}
	return vecs[0], conv
}

var percentRe = regexp.MustCompile(`\d+(?:\.\d+)?\s?%`)

// maskOtherCustomer masks prices, percentage terms and customer names in other customers' memories.
func maskOtherCustomer(content, contactName string) string {
	content = moneyRe.ReplaceAllString(content, "[that customer's price, hidden]")
	content = percentRe.ReplaceAllString(content, "[hidden]")
	for _, n := range strings.Fields(strings.NewReplacer("(", " ", ")", " ", ",", " ").Replace(contactName)) {
		if len([]rune(n)) < 2 {
			continue
		}
		re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(n) + `\b`)
		content = re.ReplaceAllString(content, "[customer]")
	}
	return content
}

// referenceBlock builds the reference section placed before the customer message: ## Knowledge base + ## Past correspondence (this customer's own only).
// When there is nothing it says "None" explicitly, so the model knows there are no known facts to rely on.
func referenceBlock(kb []store.KBHit, mems []store.Memory) string {
	var b strings.Builder
	if len(kb) == 0 {
		b.WriteString("## Knowledge base\nNone\n\n")
	} else {
		b.WriteString("## Knowledge base\n")
		for i, h := range kb {
			fmt.Fprintf(&b, "[Doc %d] \"%s\"\n%s\n\n", i+1, h.DocTitle, h.Content)
		}
	}
	if len(mems) == 0 {
		b.WriteString("## Past correspondence\nNone\n\n")
	} else {
		b.WriteString("## Past correspondence (with this customer)\n")
		for i, m := range mems {
			fmt.Fprintf(&b, "[History %d]\n%s\n\n", i+1, m.Content)
		}
	}
	return b.String()
}
