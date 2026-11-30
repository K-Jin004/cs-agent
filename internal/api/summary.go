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

// 会话摘要：把往来邮件整理成"客户是谁、要什么、已经告诉过我们什么、我们说过什么、还有什么没解决"。
// 用途：1) 右侧面板给业务员看，避免重复问客户；2) 起草时作为参考，让 AI 也不再问已知信息。
// 摘要是 AI 整理的，可能出错：带数字但原始消息里找不到的条目标记为 unverified，且不交给起草模型。

const summaryPrompt = `你是外贸业务员的助手，负责整理和一个客户的邮件往来，形成一份简明的会话摘要。
业务员用这份摘要避免重复问客户已经回答过的问题，也避免忘记自己说过/答应过的事。

只输出一个 JSON 对象，字段：
- "overview"：一两句话，客户在谈什么、目前进展到哪一步。
- "customer"：客户本身的信息（公司、国家/市场、用途、项目），邮件里明确说了才写。
- "needs"：客户问过或想要的产品和要求（型号、规格、数量、认证、目标价、时间要求）。
- "known"：客户自己提供的事实——以后不要再问客户。例如数量、目的地、用途、交货期限、目标价、公司信息。
  客户提出的问题不是事实，不要放进 "known"（问题放 "needs"）。我们说的话不要放进 "known"。
- "we_told"：我们已经告诉客户的信息、报过的价、答应过的事。
- "open"：还没解决的问题，写清楚在等谁（"Waiting on customer: …" 或 "We owe: …"）。

规则：
1. 只写邮件里明确出现的内容，不要推测。数字、型号、日期必须和原文一字不差。
2. 每条一行、简短，用自己的话概括，不要整句照抄邮件。末尾用括号注明谁说的和日期：(customer, 日期) 或 (us, 日期)。
3. 同一件事后来有变化的，只保留最新的说法并注明 updated；已经解决的问题从 "open" 移走。
4. 邮件里没提到的不要写，不要写 "Not specified"、"Unknown" 之类的条目；没有内容的字段用 []。
5. 用英文写。

示例：
[Customer 2026-11-02]
Hi, we are a lighting distributor in Chile. Do you have 600x600 panels? We need about 300 pcs for an office project before March.
[Us 2026-11-03]
Yes, our DL-6060 is 600x600 mm, 40W. Price is USD 9.2/pc. I will check the lead time.
输出：
{"overview":"Chilean distributor asking about 600x600 panels for an office project; we quoted DL-6060 and owe the lead time.",
 "customer":["Lighting distributor in Chile (customer, 2026-11-02)"],
 "needs":["600x600 panels for an office project (customer, 2026-11-02)"],
 "known":["Quantity: about 300 pcs (customer, 2026-11-02)","Needed before March (customer, 2026-11-02)","Market: Chile (customer, 2026-11-02)"],
 "we_told":["DL-6060 is 600x600 mm, 40W (us, 2026-11-03)","Quoted USD 9.2/pc (us, 2026-11-03)"],
 "open":["We owe: lead time (us, 2026-11-03)"]}`

// conversationSummary 是存进数据库、返回给前端的摘要结构。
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
	// Unverified 条目里有数字在原始消息里找不到（可能是模型编的）。
	Unverified bool `json:"unverified,omitempty"`
}

// rawSummary 模型输出的格式：每条是字符串。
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
	// NewMessages 摘要之后又发生的往来条数；>0 说明摘要过时了。
	NewMessages int `json:"new_messages"`
}

const summaryMaxMessages = 60 // 首次全量整理时最多看最近这么多条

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
// 有旧摘要时只把新消息合并进去（快，也不受历史长度限制）；full=true 从头重新整理。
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
		return summaryResp(prev, msgs), nil // 没有新消息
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
			b.WriteString("【之前的摘要】（在此基础上更新，保留仍然有效的条目）\n")
			b.WriteString(summaryAsJSON(old))
			b.WriteString("\n\n【之后新增的邮件】\n")
		} else {
			newMsgs = nil // 旧摘要坏了，退回全量
		}
	}
	if newMsgs == nil {
		newMsgs = sent
		if len(newMsgs) > summaryMaxMessages {
			newMsgs = newMsgs[len(newMsgs)-summaryMaxMessages:]
		}
		b.Reset()
		b.WriteString("【邮件往来】\n")
	}
	fmt.Fprintf(&b, "（客户：%s）\n", conv.ContactName)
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

// completeSummary 调模型并解析 JSON；解析失败带提醒重试一次。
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
	text, err = call(userMsg + "\n【注意】上一次输出不是合法的 JSON。只输出 JSON 对象，字段按要求的格式。")
	if err != nil {
		return nil, err
	}
	out, perr = parseSummary(text)
	if perr != nil {
		return nil, fmt.Errorf("the model did not return a valid summary: %w", perr)
	}
	return out, nil
}

// parseSummary 从模型输出里截取 JSON 对象（兼容 ```json 包裹或前后多余文字）。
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

// verifySummary 标记带"原始消息里找不到的数字"的条目，去掉空行和重复。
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
	// "known" 是"客户已经告诉我们的"：模型标成 us 的、或数字只出现在我们发的邮件里的，挪到 we_told；
	// 照抄的客户问句不是事实，丢掉（needs 里已有）。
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

// dedupeKey 去掉出处标注、标点和 is/are 之后比较，"Beam angle is 120 degrees" 与 "Beam angle: 120 degrees" 算重复。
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

// usTagRe 条目末尾的出处标注是我们自己："(us, 2026-11-22)"
var usTagRe = regexp.MustCompile(`(?i)\(\s*us\b[^)]*\)\s*$`)

var custWordRe = regexp.MustCompile(`(?i)\(\s*customer\b`)

var custTagRe = regexp.MustCompile(`(?i)\(\s*customer\b[^)]*\)\s*$`)

// emptyValueRe "Quantity: Not specified" 这类没有信息的条目
var emptyValueRe = regexp.MustCompile(`(?i)(^|:\s*)(not (specified|mentioned|provided|stated|given)|unknown|n/?a|none|tbd|-)\s*\.?\s*(\([^)]*\))?\s*$`)

// stripDates 去掉模型按要求加的"(customer, 2026-11-20)"日期标注，日期不在邮件正文里，不能算编造。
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

// summaryAsJSON 把摘要转回模型的输入格式（字符串数组），用于增量更新。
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

// summaryBlock 起草时附带的摘要参考。只放核实过的条目（数字都能在原始消息里找到）。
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
	section("客户已经告诉过我们的（不要再问）：", c.Known)
	section("客户的需求：", c.Needs)
	section("我们已经告诉客户的：", c.WeTold)
	section("还没解决的：", c.Open)
	if b.Len() == 0 {
		return ""
	}
	return "【对话摘要】（根据之前的往来整理；客户已经提供过的信息不要再向客户询问）\n" + b.String() + "\n"
}
