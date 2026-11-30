package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"cs-agent/internal/cards"
	"cs-agent/internal/llm"
	"cs-agent/internal/store"
)

// 策略卡驱动的回复流水线：
//   客户消息 → ① 匹配策略卡 → ② 按卡片声明执行工具 → ③ 检查必填槽位（缺则返回 needs_input，由业务员填写）
//   → ④ 基于知识库和槽位起草 → ⑤ 参考历史润色（事实核对不过就丢弃润色稿）→ ⑥ 业务员审核、编辑、发送 → ⑦ 全部存进 reply_runs。
// 没有匹配到卡时记录匹配结果，走原来的通用起草流程，业务员可以手动选卡。

// EnableCards 启用策略卡流水线（启动时卡片加载成功才调用）。
func (s *Server) EnableCards(m *cards.Matcher) { s.cards = m }

// ---------- JSONB 结构 ----------

type draftMeta struct {
	KBSources      []string            `json:"kb_sources"`       // 草稿声明引用、且确实在检索结果里的片段
	KBUnknown      []string            `json:"kb_unknown"`       // 草稿声明引用、但检索结果里没有的编号
	SlotsUsed      []string            `json:"slots_used"`       // 模型声明用到的槽位
	MissingFacts   []string            `json:"missing_facts"`    // 没有原样出现的槽位值
	RedLineHits    []cards.RedLineHit  `json:"red_line_hits"`    // 触犯的红线（发送时会拦截）
	ManualRedLines []string            `json:"manual_red_lines"` // 无法自动检查、需要业务员核对的红线
	Warnings       []string            `json:"warnings"`
	Attempts       int                 `json:"attempts"`
	SlotProblems   []cards.SlotProblem `json:"slot_problems,omitempty"`
}

type polishMeta struct {
	Accepted     bool               `json:"accepted"`
	Reason       string             `json:"reason,omitempty"`
	MissingFacts []string           `json:"missing_facts"`
	NumMissing   []string           `json:"numbers_missing"`
	NumAdded     []string           `json:"numbers_added"`
	AddedTerms   []string           `json:"added_terms"`
	RedLineHits  []cards.RedLineHit `json:"red_line_hits"`
	RefsUsed     int                `json:"refs_used"`
}

type runTimings struct {
	MatchMs       int64 `json:"match_ms"`
	MatchLLMMs    int64 `json:"match_llm_ms"`
	ToolsMs       int64 `json:"tools_ms"`
	DraftLLMMs    int64 `json:"draft_llm_ms"`
	DraftAttempts int   `json:"draft_attempts"`
	PolishLLMMs   int64 `json:"polish_llm_ms"`
}

// runView 返回给前端：流水线记录 + 当前卡片 + 缺失的槽位。
type runView struct {
	Status  string              `json:"status"`
	Run     *store.Run          `json:"run"`
	Card    *cards.Card         `json:"card"`
	Missing []cards.SlotProblem `json:"missing"`
}

func (s *Server) view(r *store.Run) *runView {
	v := &runView{Status: r.Status, Run: r, Missing: []cards.SlotProblem{}}
	if r.CardID != nil && s.cards != nil {
		if c, ok := cards.Find(s.cards.Cards(), *r.CardID); ok {
			v.Card = &c
			if r.Status == "needs_input" {
				v.Missing = cards.MissingSlots(c, slotsOf(r))
			}
		}
	}
	return v
}

func slotsOf(r *store.Run) map[string]string {
	m := map[string]string{}
	_ = json.Unmarshal(r.Slots, &m)
	return m
}

func timingsOf(r *store.Run) runTimings {
	var t runTimings
	_ = json.Unmarshal(r.Timings, &t)
	return t
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}
	return b
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

// pendingCustomer 上一条业务员回复之后客户发来的全部消息，以及它之前的几条往来（给匹配做上下文）。
func pendingCustomer(msgs []store.Message) (pending, context string, lastID *int64) {
	sent := sentMessages(msgs)
	i := len(sent)
	for i > 0 && sent[i-1].Sender == "customer" {
		i--
	}
	var p []string
	for _, m := range sent[i:] {
		p = append(p, m.Content)
		id := m.ID
		lastID = &id
	}
	start := max(0, i-4)
	var c []string
	for _, m := range sent[start:i] {
		who := "Customer"
		if m.Sender == "agent" {
			who = "Us"
		}
		c = append(c, who+": "+m.Content)
	}
	return strings.Join(p, "\n\n"), strings.Join(c, "\n\n"), lastID
}

// ---------- ① ② 新消息：匹配 + 工具 ----------

// startRun 客户来信后启动流水线。没有启用卡片时返回 (nil, nil)。
func (s *Server) startRun(ctx context.Context, convID int64) (*runView, error) {
	if s.cards == nil {
		return nil, nil
	}
	msgs, err := s.store.ListMessages(ctx, convID)
	if err != nil {
		return nil, err
	}
	pending, mctx, lastID := pendingCustomer(msgs)
	if pending == "" {
		return nil, errNoCustomerMsg
	}
	if err := s.store.CloseOpenRuns(ctx, convID); err != nil {
		return nil, err
	}
	t0 := time.Now()
	mres, err := s.cards.Match(ctx, pending, mctx)
	if err != nil {
		return nil, err
	}
	tm := runTimings{MatchMs: time.Since(t0).Milliseconds(), MatchLLMMs: mres.LLMMillis}
	run := &store.Run{ConversationID: convID, CustomerMessageID: lastID, Status: "no_card", Match: mustJSON(mres)}
	if mres.Matched {
		c, _ := cards.Find(s.cards.Cards(), mres.CardID)
		run.Status, run.CardID = "needs_input", &c.ID
		t1 := time.Now()
		run.ToolResults = mustJSON(s.runTools(ctx, c.Tools, toolEnv{Message: pending, ConversationID: convID}))
		tm.ToolsMs = time.Since(t1).Milliseconds()
	}
	run.Timings = mustJSON(tm)
	saved, err := s.store.CreateRun(ctx, run)
	if err != nil {
		return nil, err
	}
	return s.view(saved), nil
}

// ---------- 改选卡片 ----------

// pickCard POST /api/runs/{id}/card {"card_id": "S05"}；card_id 为空 = 不用卡，走通用起草。
func (s *Server) pickCard(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		CardID string `json:"card_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, 400, err)
		return
	}
	run, err := s.openRunByID(r.Context(), id)
	if err != nil {
		fail(w, 409, err)
		return
	}
	var m map[string]any
	_ = json.Unmarshal(run.Match, &m)
	if m == nil {
		m = map[string]any{}
	}
	m["picked_by_rep"] = in.CardID
	run.Match = mustJSON(m)
	run.Draft, run.Polished, run.Final = "", "", ""
	run.DraftMeta, run.PolishMeta = nil, nil

	if in.CardID == "" {
		run.Status, run.CardID = "no_card", nil
		saved, err := s.store.SaveRun(r.Context(), run)
		if err != nil {
			fail(w, 500, err)
			return
		}
		resp := map[string]any{"run": s.view(saved)}
		if res, err := s.generateDraft(r.Context(), run.ConversationID); err != nil {
			resp["draft_error"] = err.Error()
		} else {
			resp["draft"], resp["memories"], resp["kb"], resp["warnings"] = res.Draft, res.Memories, res.KB, res.Warnings
		}
		writeJSON(w, 200, resp)
		return
	}
	if s.cards == nil {
		fail(w, 409, errors.New("strategy cards are not loaded"))
		return
	}
	c, ok := cards.Find(s.cards.Cards(), in.CardID)
	if !ok {
		fail(w, 404, fmt.Errorf("unknown card %q", in.CardID))
		return
	}
	// 选了卡就不用通用草稿了
	if err := s.store.DiscardDrafts(r.Context(), run.ConversationID); err != nil {
		fail(w, 500, err)
		return
	}
	msgs, err := s.store.ListMessages(r.Context(), run.ConversationID)
	if err != nil {
		fail(w, 500, err)
		return
	}
	pending, _, _ := pendingCustomer(msgs)
	tm := timingsOf(run)
	t0 := time.Now()
	run.ToolResults = mustJSON(s.runTools(r.Context(), c.Tools, toolEnv{Message: pending, ConversationID: run.ConversationID}))
	tm.ToolsMs = time.Since(t0).Milliseconds()
	run.Timings = mustJSON(tm)
	run.Status, run.CardID, run.Slots = "needs_input", &c.ID, json.RawMessage("{}")
	saved, err := s.store.SaveRun(r.Context(), run)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"run": s.view(saved)})
}

func (s *Server) openRunByID(ctx context.Context, id int64) (*store.Run, error) {
	run, err := s.store.GetRun(ctx, id)
	if err != nil {
		return nil, err
	}
	if run.Status == "sent" || run.Status == "discarded" {
		return nil, fmt.Errorf("run %d is already %s", id, run.Status)
	}
	return run, nil
}

// ---------- ③ 槽位门禁 → ④ 起草 → ⑤ 润色 ----------

// submitSlots POST /api/runs/{id}/slots {"slots": {"名称": "值"}}
// 必填槽位缺失时返回 status=needs_input 和缺失列表，不调用模型；齐了才起草和润色。
func (s *Server) submitSlots(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Slots map[string]string `json:"slots"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		fail(w, 400, err)
		return
	}
	run, err := s.openRunByID(r.Context(), id)
	if err != nil {
		fail(w, 409, err)
		return
	}
	if run.CardID == nil || s.cards == nil {
		fail(w, 409, errors.New("this run has no strategy card; pick one first"))
		return
	}
	c, _ := cards.Find(s.cards.Cards(), *run.CardID)
	if in.Slots == nil {
		in.Slots = map[string]string{}
	}
	run.Slots = mustJSON(in.Slots) // 原样保存，不做改写
	if missing := cards.MissingSlots(c, in.Slots); len(missing) > 0 {
		run.Status = "needs_input"
		saved, err := s.store.SaveRun(r.Context(), run)
		if err != nil {
			fail(w, 500, err)
			return
		}
		writeJSON(w, 200, s.view(saved))
		return
	}
	if err := s.draftAndPolish(r.Context(), run, c, in.Slots); err != nil {
		fail(w, 502, err)
		return
	}
	saved, err := s.store.SaveRun(r.Context(), run)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, s.view(saved))
}

const cardDraftPrompt = `你是外贸业务员的回复助手，按一张"策略卡"为业务员起草对客户最新来信的回复。
用户消息里有：【策略卡】（场景、写作要点、红线）、【槽位】（业务员亲自填写的事实）、【知识库】（带编号的资料片段）、【对话】（最近的往来）。

规则：
1. 【槽位】是业务员确认过的事实。每个槽位值都要用上，并且原样写进草稿：数字、单位、币种、日期、条款一个字都不能改，不要换算、不要四舍五入、不要换说法。
2. 价格、数量、单位、交期、付款条款、起订量、折扣、日期只能来自【槽位】。槽位里没有的，不要写数字，也不要自己编。
3. 产品和公司事实只能来自【知识库】。用到哪个片段，就把它的编号（如 "K12"）列进 kb_sources；知识库里没有的不要写。
4. 绝不能触犯【红线】。
5. 用客户来信的语言写，语气专业、简洁，像真人业务员。不要 markdown，不要写署名，不要复述客户的问题。
6. 只输出一个 JSON 对象：{"draft": "邮件正文", "kb_sources": ["K12"], "slots_used": ["槽位名"]}`

type draftOut struct {
	Draft     string   `json:"draft"`
	KBSources []string `json:"kb_sources"`
	SlotsUsed []string `json:"slots_used"`
}

func (s *Server) draftAndPolish(ctx context.Context, run *store.Run, c cards.Card, slots map[string]string) error {
	if !s.llm.Enabled() {
		return errors.New("LLM is not configured")
	}
	conv, err := s.store.GetConversation(ctx, run.ConversationID)
	if err != nil {
		return err
	}
	msgs, err := s.store.ListMessages(ctx, run.ConversationID)
	if err != nil {
		return err
	}
	var tools []ToolResult
	_ = json.Unmarshal(run.ToolResults, &tools)
	kb, history := toolOutputs(tools)
	tm := timingsOf(run)

	// ④ 起草
	userMsg := cardDraftInput(c, slots, kb, msgs, conv)
	var out *draftOut
	var missing []string
	for attempt := 1; attempt <= 2; attempt++ {
		msg := userMsg
		if attempt == 2 {
			msg += "\n【注意】上一版草稿没有原样写出这些槽位值，这次必须一字不差地写进去：\n- " + strings.Join(missing, "\n- ")
		}
		t0 := time.Now()
		text, err := s.completeJSON(ctx, cardDraftPrompt, msg, 1200)
		tm.DraftLLMMs += time.Since(t0).Milliseconds()
		tm.DraftAttempts = attempt
		if err != nil {
			return err
		}
		o := parseDraftOut(text)
		o.Draft = stripSignaturePlaceholders(stripCitations(cutEchoedSections(o.Draft)))
		m := cards.MissingFacts(o.Draft, c, slots)
		if out == nil || len(m) < len(missing) {
			out, missing = o, m
		}
		if len(missing) == 0 {
			break
		}
	}
	meta := s.checkDraft(c, out, missing, slots, kb, msgs)
	meta.Attempts = tm.DraftAttempts
	run.Draft, run.DraftMeta = out.Draft, mustJSON(meta)

	// ⑤ 润色
	refs, _ := s.store.RecentSentReplies(ctx, run.ConversationID, 5)
	t0 := time.Now()
	polished, perr := s.polishCardDraft(ctx, out.Draft, c, slots, refs, history)
	tm.PolishLLMMs = time.Since(t0).Milliseconds()
	pm := polishMeta{RefsUsed: len(refs) + len(history.Recent)}
	if perr != nil {
		pm.Reason = "polish failed: " + perr.Error()
	} else {
		pm = checkPolish(out.Draft, polished, c, slots, pm.RefsUsed)
	}
	if pm.Accepted {
		run.Polished, run.Final = polished, polished
	} else {
		run.Polished, run.Final = polished, out.Draft // 润色稿留档，但默认用原草稿
	}
	run.PolishMeta = mustJSON(pm)
	run.Timings = mustJSON(tm)
	run.Status = "drafted"
	return nil
}

func (s *Server) completeJSON(ctx context.Context, system, user string, maxTokens int) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	turns := []llm.Turn{{Role: "user", Content: user}}
	if jc, ok := s.llm.(llm.JSONCompleter); ok {
		return jc.CompleteJSON(cctx, system, turns, maxTokens)
	}
	return s.llm.Complete(cctx, system, turns, maxTokens)
}

// parseDraftOut 解析起草结果；不是 JSON 时把整段文字当草稿。
func parseDraftOut(text string) *draftOut {
	var o draftOut
	i, j := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if i >= 0 && j > i && json.Unmarshal([]byte(text[i:j+1]), &o) == nil && strings.TrimSpace(o.Draft) != "" {
		return &o
	}
	return &draftOut{Draft: text}
}

func toolOutputs(tools []ToolResult) ([]KBSource, HistoryResult) {
	var kb []KBSource
	var h HistoryResult
	for _, t := range tools {
		if !t.OK {
			continue
		}
		b, _ := json.Marshal(t.Result)
		switch t.Name {
		case "kb_search":
			_ = json.Unmarshal(b, &kb)
		case "customer_history":
			_ = json.Unmarshal(b, &h)
		}
	}
	return kb, h
}

func cardDraftInput(c cards.Card, slots map[string]string, kb []KBSource, msgs []store.Message, conv *store.Conversation) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【策略卡】%s · %s（%s）\n", c.ID, c.Name, c.Stage)
	if c.AIMode == "R2" {
		b.WriteString("这是 R2 卡：价格、让步、条款完全按【槽位】里的\"业务员的决定\"执行，不要提出业务员没有决定的让步，也不要替业务员做决定。\n")
	}
	b.WriteString("写作要点：\n")
	for _, d := range c.DraftInstructions {
		b.WriteString("- " + d + "\n")
	}
	b.WriteString("红线（绝不能出现）：\n")
	for _, rl := range c.RedLines {
		b.WriteString("- " + rl + "\n")
	}
	b.WriteString("\n【槽位】（业务员确认的事实）\n")
	for _, sl := range append(append([]cards.Slot{}, c.RequiredSlots...), c.OptionalSlots...) {
		v := strings.TrimSpace(slots[sl.Name])
		if v == "" {
			continue
		}
		if sl.Verbatim {
			fmt.Fprintf(&b, "- %s: %s\n", sl.Name, v)
		} else {
			fmt.Fprintf(&b, "- %s（照此执行，不必原样引用）: %s\n", sl.Name, v)
		}
	}
	b.WriteString("\n【知识库】\n")
	if len(kb) == 0 {
		b.WriteString("无\n")
	}
	for _, k := range kb {
		// 知识库里的金额是内部参考（价格表），起草模型看不到就不可能泄露；价格只能来自槽位
		fmt.Fprintf(&b, "[%s]《%s》\n%s\n\n", k.ID, k.DocTitle, moneyRe.ReplaceAllString(k.Content, "[内部价格，需业务员确认]"))
	}
	fmt.Fprintf(&b, "\n【对话】（客户：%s）\n", conv.ContactName)
	sent := sentMessages(msgs)
	if len(sent) > historyRecent {
		sent = sent[len(sent)-historyRecent:]
	}
	for _, m := range sent {
		who := "Customer"
		if m.Sender == "agent" {
			who = "Us"
		}
		fmt.Fprintf(&b, "[%s %s]\n%s\n\n", who, m.CreatedAt.Format("2006-01-02"), m.Content)
	}
	b.WriteString("请回复最后一条（或最后几条）客户来信。")
	return b.String()
}

// checkDraft 起草后的确定性检查：红线、槽位原样出现、来源、编造数字、承诺。
func (s *Server) checkDraft(c cards.Card, out *draftOut, missing []string, slots map[string]string, kb []KBSource, msgs []store.Message) draftMeta {
	slotText := cards.SlotsText(slots)
	meta := draftMeta{KBSources: []string{}, KBUnknown: []string{}, SlotsUsed: nonNilStrings(out.SlotsUsed), MissingFacts: nonNilStrings(missing)}
	have := map[string]bool{}
	var kbText strings.Builder
	var hits []store.KBHit
	for _, k := range kb {
		have[k.ID] = true
		kbText.WriteString(k.Content + "\n")
		hits = append(hits, store.KBHit{DocTitle: k.DocTitle, Content: k.Content, Distance: k.Distance})
	}
	for _, id := range out.KBSources {
		id = strings.TrimSpace(id)
		if have[id] {
			meta.KBSources = append(meta.KBSources, id)
		} else if id != "" {
			meta.KBUnknown = append(meta.KBUnknown, id)
		}
	}
	meta.RedLineHits, meta.ManualRedLines = cards.CheckRedLines(c, out.Draft, slotText)
	if meta.RedLineHits == nil {
		meta.RedLineHits = []cards.RedLineHit{}
	}
	meta.ManualRedLines = nonNilStrings(meta.ManualRedLines)
	w := draftWarnings(out.Draft, hits)
	w = append(w, priceWarnings(out.Draft, slotText+"\n"+sentByAgent(msgs))...)
	w = append(w, unaskedModels(out.Draft, slotText+"\n"+sentText(sentMessages(msgs)), hits)...)
	w = append(w, unsourcedNumbers(out.Draft, slotText+"\n"+kbText.String()+"\n"+sentText(sentMessages(msgs)))...)
	for _, d := range cards.UnsourcedDates(out.Draft, slotText+"\n"+sentText(sentMessages(msgs))) {
		w = append(w, fmt.Sprintf("The draft mentions a date or deadline %q that is not in your slots or the conversation. The model may have made it up", d))
	}
	if placeholderRe.MatchString(out.Draft) {
		w = append(w, "The draft still contains [需业务员确认：…] placeholders")
	}
	meta.Warnings = nonNilStrings(w)
	return meta
}

const cardPolishPrompt = `你帮外贸业务员润色一封已经写好的回复，让它读起来像业务员本人写的。
【参考：我最近发出的回复】和【参考：与这个客户的往来】只用来学语气、称呼习惯、句子长短和段落组织，里面的内容一律不能搬进来。

规则：
1. 只调整语气和句式，不改任何事实：数字、单位、币种、日期、条款、型号、产品信息、承诺都原样保留。
2. 【必须原样保留】里的每一项都要一字不差地出现在润色稿里。
3. 不加原稿没有的内容（新的承诺、条款、否定、价格、折扣），也不删原稿里的信息。
4. 用原稿的语言；不要 markdown，不要署名。
5. 只输出润色后的正文。`

func (s *Server) polishCardDraft(ctx context.Context, draft string, c cards.Card, slots map[string]string, refs []string, h HistoryResult) (string, error) {
	var b strings.Builder
	b.WriteString("【参考：我最近发出的回复】（只学写法）\n")
	if len(refs) == 0 {
		b.WriteString("无\n")
	}
	for i, r := range refs {
		fmt.Fprintf(&b, "[例%d]\n%s\n\n", i+1, r)
	}
	b.WriteString("【参考：与这个客户的往来】（只学写法）\n")
	n := 0
	for _, e := range append(append([]historyEntry{}, h.OtherConvs...), h.Recent...) {
		if e.Who == "us" {
			fmt.Fprintf(&b, "- %s\n", e.Text)
			n++
		}
	}
	if n == 0 {
		b.WriteString("无\n")
	}
	b.WriteString("\n【必须原样保留】\n")
	for _, sl := range c.RequiredSlots {
		if v := strings.TrimSpace(slots[sl.Name]); v != "" && sl.Verbatim {
			b.WriteString("- " + v + "\n")
		}
	}
	b.WriteString("\n【要润色的回复稿】\n" + draft)
	cctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	text, err := s.llm.Complete(cctx, cardPolishPrompt, []llm.Turn{{Role: "user", Content: b.String()}}, 1200)
	if err != nil {
		return "", err
	}
	return stripSignaturePlaceholders(stripCitations(cutEchoedSections(text))), nil
}

// cutEchoedSections 小模型有时把提示里的【…】段落抄到正文末尾，从第一个以【开头的行截断。
func cutEchoedSections(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if i > 0 && strings.HasPrefix(strings.TrimSpace(l), "【") {
			lines = lines[:i]
			break
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// checkPolish 润色稿必须保留全部槽位值和数字，不能新增条款、否定或红线；任何一项不过就不采用。
func checkPolish(draft, polished string, c cards.Card, slots map[string]string, refs int) polishMeta {
	pm := polishMeta{RefsUsed: refs}
	// 只追究润色自己弄丢的槽位值：原草稿就没写对的，已经在草稿的 missing_facts 里标出
	inDraft := map[string]bool{}
	for _, m := range cards.MissingFacts(draft, c, slots) {
		inDraft[m] = true
	}
	pm.MissingFacts = []string{}
	for _, m := range cards.MissingFacts(polished, c, slots) {
		if !inDraft[m] {
			pm.MissingFacts = append(pm.MissingFacts, m)
		}
	}
	pm.NumMissing, pm.NumAdded = diffNumbers(draft, polished)
	pm.NumMissing, pm.NumAdded = nonNilStrings(pm.NumMissing), nonNilStrings(pm.NumAdded)
	pm.AddedTerms = nonNilStrings(addedTerms(draft, polished))
	before, _ := cards.CheckRedLines(c, draft, cards.SlotsText(slots))
	after, _ := cards.CheckRedLines(c, polished, cards.SlotsText(slots))
	pm.RedLineHits = []cards.RedLineHit{}
	if len(after) > len(before) {
		pm.RedLineHits = after
	}
	var why []string
	if len(pm.MissingFacts) > 0 {
		why = append(why, "slot values changed or dropped: "+strings.Join(pm.MissingFacts, "; "))
	}
	if len(pm.NumMissing)+len(pm.NumAdded) > 0 {
		why = append(why, fmt.Sprintf("numbers changed (missing %v, added %v)", pm.NumMissing, pm.NumAdded))
	}
	if len(pm.AddedTerms) > 0 {
		why = append(why, "added terms: "+strings.Join(pm.AddedTerms, ", "))
	}
	if hasNegation(polished) && !hasNegation(draft) {
		why = append(why, "added a denial")
	}
	if len(pm.RedLineHits) > 0 {
		why = append(why, "introduced a red-line phrase")
	}
	if strings.TrimSpace(polished) == "" {
		why = append(why, "empty output")
	}
	pm.Accepted = len(why) == 0
	if !pm.Accepted {
		pm.Reason = "Polish changed facts, so the original draft is kept: " + strings.Join(why, "; ")
	}
	return pm
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ---------- ⑥ 发送（桩：没有真实邮件通道，记进会话）和 ⑦ 存储 ----------

// sendRun POST /api/runs/{id}/send {"content": "...", "override_red_lines": false}
// 终稿触犯可检查的红线时拒绝发送，除非业务员明确确认 override。
func (s *Server) sendRun(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Content  string `json:"content"`
		Override bool   `json:"override_red_lines"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.Content) == "" {
		fail(w, 400, errors.New("content is required"))
		return
	}
	run, err := s.openRunByID(r.Context(), id)
	if err != nil {
		fail(w, 409, err)
		return
	}
	if run.Status != "drafted" {
		fail(w, 409, fmt.Errorf("run is %s, not ready to send", run.Status))
		return
	}
	if run.CardID != nil && s.cards != nil && !in.Override {
		c, _ := cards.Find(s.cards.Cards(), *run.CardID)
		if hits, _ := cards.CheckRedLines(c, in.Content, cards.SlotsText(slotsOf(run))); len(hits) > 0 {
			writeJSON(w, 409, map[string]any{"error": "the reply crosses a red line of this card", "red_line_hits": hits})
			return
		}
	}
	msg, err := s.store.AddMessage(r.Context(), run.ConversationID, "agent", in.Content, "sent")
	if err != nil {
		fail(w, 500, err)
		return
	}
	run.Final, run.Status, run.SentMessageID = in.Content, "sent", &msg.ID
	saved, err := s.store.SaveRun(r.Context(), run)
	if err != nil {
		fail(w, 500, err)
		return
	}
	if _, err := s.remember(r.Context(), run.ConversationID, msg.ID); err != nil {
		log.Printf("memory: conv %d reply %d: %v", run.ConversationID, msg.ID, err)
	}
	writeJSON(w, 200, map[string]any{"run": s.view(saved), "message": msg})
}

// discardRun POST /api/runs/{id}/discard
func (s *Server) discardRun(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	run, err := s.openRunByID(r.Context(), id)
	if err != nil {
		fail(w, 409, err)
		return
	}
	run.Status = "discarded"
	if _, err := s.store.SaveRun(r.Context(), run); err != nil {
		fail(w, 500, err)
		return
	}
	w.WriteHeader(204)
}

// getOpenRun GET /api/conversations/{id}/run → 当前未结束的流水线（没有则 run=null）
func (s *Server) getOpenRun(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	run, err := s.store.OpenRun(r.Context(), id)
	if err != nil {
		fail(w, 500, err)
		return
	}
	if run == nil {
		writeJSON(w, 200, map[string]any{"run": nil})
		return
	}
	writeJSON(w, 200, map[string]any{"run": s.view(run)})
}

// listCards GET /api/cards
func (s *Server) listCards(w http.ResponseWriter, r *http.Request) {
	if s.cards == nil {
		writeJSON(w, 200, map[string]any{"enabled": false, "cards": []cards.Card{}})
		return
	}
	writeJSON(w, 200, map[string]any{"enabled": true, "cards": s.cards.Cards()})
}

// matchTest POST /api/cards/match {"message": "..."} —— 策略卡页的"匹配测试"，不创建流水线记录。
func (s *Server) matchTest(w http.ResponseWriter, r *http.Request) {
	if s.cards == nil {
		fail(w, 409, errors.New("strategy cards are not loaded"))
		return
	}
	var in struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || strings.TrimSpace(in.Message) == "" {
		fail(w, 400, errors.New("message is required"))
		return
	}
	res, err := s.cards.Match(r.Context(), strings.TrimSpace(in.Message), "")
	if err != nil {
		fail(w, 502, err)
		return
	}
	writeJSON(w, 200, res)
}
