// Package api HTTP 接口：会话、消息、AI 草稿。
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

	"cs-agent/internal/cards"
	"cs-agent/internal/llm"
	"cs-agent/internal/store"
)

type Server struct {
	store *store.Store
	llm   llm.Completer
	embed llm.Embedder   // 可为 nil：不启用对话记忆
	cards *cards.Matcher // 可为 nil：没有加载策略卡时走原来的通用起草
	tools ToolRegistry
}

func New(s *store.Store, l llm.Completer, e llm.Embedder) *Server {
	srv := &Server{store: s, llm: l, embed: e}
	srv.tools = defaultTools(srv)
	return srv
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
	mux.HandleFunc("GET /api/cards", s.listCards)
	mux.HandleFunc("POST /api/cards/match", s.matchTest)
	mux.HandleFunc("GET /api/conversations/{id}/run", s.getOpenRun)
	mux.HandleFunc("POST /api/runs/{id}/card", s.pickCard)
	mux.HandleFunc("POST /api/runs/{id}/slots", s.submitSlots)
	mux.HandleFunc("POST /api/runs/{id}/send", s.sendRun)
	mux.HandleFunc("POST /api/runs/{id}/discard", s.discardRun)
	mux.HandleFunc("GET /api/conversations/{id}/summary", s.getSummary)
	mux.HandleFunc("POST /api/conversations/{id}/summary", s.refreshSummary)
}

// ---------- 会话 ----------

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

// ---------- 客户来信 → 草稿 ----------

// customerMessage 模拟客户发来一条消息（后续由邮件/IM 渠道替换），并尝试生成草稿。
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
	// 策略卡流水线：匹配到卡就停在"等业务员填槽位"，不生成通用草稿；没匹配到再走通用起草
	view, rerr := s.startRun(r.Context(), id)
	if rerr != nil {
		log.Printf("card pipeline (conv %d): %v", id, rerr)
		resp["run_error"] = rerr.Error()
	}
	if view != nil {
		resp["run"] = view
		if view.Status == "needs_input" {
			if err := s.store.DiscardDrafts(r.Context(), id); err != nil {
				log.Printf("discard old drafts (conv %d): %v", id, err)
			}
			writeJSON(w, 201, resp)
			return
		}
	}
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
	_ = s.store.CloseOpenRuns(r.Context(), id) // 业务员选择通用起草，卡片流水线作废
	res, err := s.generateDraft(r.Context(), id)
	if err != nil {
		fail(w, 502, err)
		return
	}
	writeJSON(w, 200, res)
}

// sendDraft 业务员审核（可改稿）后发送：草稿转为 agent 消息。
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
	// 改稿反馈采集：记下 AI 原稿和改动比例（用于"我的语气"示例筛选和改稿率统计）
	if err := s.store.MarkSent(r.Context(), id, in.Content, m.Content, editRatio(m.Content, in.Content)); err != nil {
		fail(w, 500, err)
		return
	}
	m.Sender, m.Content, m.Status = "agent", in.Content, "sent"
	// 会话打开了"记住这次对话"才入记忆；失败只记日志，不影响发送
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

// ---------- 草稿生成 ----------

const systemPrompt = `你是外贸业务员的回复助手。为业务员起草对客户最新来信的回复。
用户消息里可能有这几部分，按参考顺序排列：
- 【对话摘要】本次往来里客户已经告诉过我们的信息、我们说过的话——客户已经提供过的信息不要再问；
- 【历史往来】业务员过去实际发给该客户的回复——首要参考，保持前后一致；
- 【知识库】公司资料——核对产品事实；
- 【客户最新来信】要回复的内容。

客户问到的信息分两类，处理方式不同：

A. 商务条款：价格、折扣、最小起订量(MOQ)、交期、付款条款、运费、报价有效期、保修期、免费服务/赠品（如免费印 logo、免费样品）及其条件。
   这些会变，必须由业务员每次确认。一律写成占位符：
   [需业务员确认：<该项内容>]
   如果【历史往来】或【知识库】里出现过，把原话和出处写进占位符括号里作提示：
   [需业务员确认：<该项内容>（历史 <日期>：<原话>）]
   或 [需业务员确认：<该项内容>（资料《<文档名>》：<原话>）]
   不能在占位符之外写出这些数字。

B. 产品事实：型号、规格、瓦数、尺寸、光效、发光角度、防护等级、材质、认证、功能、公司情况等。
   - 如果【历史往来】或【知识库】里明确写了，直接照原话写进回复，数字一个字都不要改，也不要补充原文没有的内容。
   - 过往回复和【知识库】说法冲突时，不要自己选，写成占位符并在括号里列出两种说法让业务员判断。
   - 都没有的，写成占位符 [需业务员确认：<该项内容>]，绝对不要猜。
   - 资料里没提到不等于没有：除非资料明确写了"没有/不支持"，绝不能说"我们没有某产品/不能做某事"。
     客户的说法和资料对不上时（例如单位不同、型号写法不同），写成占位符让业务员判断。

其他规则：
1. 使用客户最新来信的语言回复，语气专业、简洁、礼貌。
2. 只回答客户明确问到的项目，没问的不要列。【知识库】【历史往来】是检索出来的，可能和客户的问题无关：
   无关的资料一律忽略，不要提资料里的产品、型号、认证或价格。客户问的不是产品（例如付款、订单、物流问题），就只回应这个问题。
3. 不要向客户询问【对话摘要】里客户已经提供过的信息（数量、型号、用途、地址等）。
4. 占位符保持中文，不要翻译；不要用"我们会确认后回复"之类的笼统说法代替占位符。
5. 只输出回复正文，不要加解释、标题、出处标注或签名。

示例一（有资料）：
【知识库】
[资料1]《Model X 规格书》
Model X: available in black and white. Rated power 18W. Reference price USD 3.2/pc (2026 Q3).
【历史往来】
[历史1]
客户（2026-09-10）：Do you ship to Brazil?
业务员（2026-09-10）：Yes, we have shipped to Brazil many times.
【客户最新来信】
Which colors and power does model X have, and what's the price now?
回复：
Thank you for your message.
- Colors: model X is available in black and white.
- Power: rated power 18W.
- Price: [需业务员确认：model X 当前单价（资料《Model X 规格书》：USD 3.2/pc (2026 Q3)）]
Please let us know if you need any other details.

示例二（没有资料）：
【知识库】无
【历史往来】无
【客户最新来信】
Can you quote 500 pcs of model X and tell me its power?
回复：
Thank you for your inquiry about model X.
- Unit price for 500 pcs: [需业务员确认：500 pcs 单价]
- Power: [需业务员确认：model X 功率]
Please let us know if you need any other details.

示例三（资料和问题无关）：
【知识库】
[资料1]《Model X 规格书》
Model X: rated power 18W. Reference price USD 3.2/pc.
【历史往来】无
【客户最新来信】
I placed an order last week but still haven't received the tracking number.
回复：
Thank you for your message, and sorry for the wait.
- Tracking number: [需业务员确认：该客户订单的物流单号]
Please let us know if you need anything else.
（客户问的是物流，资料只讲 Model X 的参数和价格，和问题无关，所以完全不提。）`

const maxHistory = 20

var errNoCustomerMsg = errors.New("no customer message to reply to")

// draftResult 草稿及其参考来源（供业务员核对）。
type draftResult struct {
	Draft    *store.Message `json:"draft"`
	Memories []store.Memory `json:"memories"`
	KB       []store.KBHit  `json:"kb"`
	Warnings []string       `json:"warnings"` // 需业务员特别核对的句子（如否认产品/能力）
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
	for len(turns) > 0 && turns[0].Role != "user" { // API 要求以 user 开头
		turns = turns[1:]
	}
	if len(turns) == 0 || turns[len(turns)-1].Role != "user" {
		return nil, errNoCustomerMsg
	}

	// 召回查询 = 上一条业务员回复之后客户发来的全部消息（客户可能连发多条）
	var pending []string
	for i := len(turns) - 1; i >= 0 && turns[i].Role == "user"; i-- {
		pending = append([]string{turns[i].Content}, pending...)
	}
	query := strings.Join(pending, "\n")
	mems := s.recall(ctx, convID, query)
	kb, err := s.searchKB(ctx, query)
	if err != nil { // 知识库是增强不是依赖：检索失败照常出草稿
		log.Printf("kb search (conv %d): %v", convID, err)
		kb = nil
	}

	cctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	// 参考资料紧挨着客户来信放在最后一条 user 消息里（小模型对 system 末尾的长文本关注度低）
	last := &turns[len(turns)-1]
	last.Content = s.summaryBlock(ctx, convID) + referenceBlock(kb, mems) + "【客户最新来信】\n" + last.Content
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
	// 数字来源：本会话全部往来 + 知识库 + 该客户历史（与 AI 帮我写一致）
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

// ---------- 工具函数 ----------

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
