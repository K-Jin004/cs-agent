package cards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"cs-agent/internal/llm"
)

// 匹配分两步：先用卡片 trigger 做向量检索取 top-k，再让 LLM 在 top-k 里确认。
// 低于阈值或 LLM 认为都不合适时返回"无匹配"，由业务员手动选卡或走通用流程，不强行匹配。

// Candidate 向量检索的候选卡。
type Candidate struct {
	CardID string  `json:"card_id"`
	Name   string  `json:"name"`
	Score  float64 `json:"score"` // 余弦相似度
}

// MatchResult 匹配结果。
type MatchResult struct {
	Matched    bool        `json:"matched"`
	CardID     string      `json:"card_id,omitempty"`
	Name       string      `json:"name,omitempty"`
	Score      float64     `json:"score"`      // 选中卡的向量相似度（无匹配时为最高候选的相似度）
	Confidence float64     `json:"confidence"` // LLM 给的把握（0–1）
	Reason     string      `json:"reason"`
	Candidates []Candidate `json:"candidates"`
	// LLMMillis LLM 确认耗时（毫秒）；0 = 没有调用 LLM（相似度太低直接判无匹配）
	LLMMillis int64 `json:"llm_ms"`
}

// Matcher 卡片匹配器。卡片向量在创建时一次性算好，放在内存里（只有几十张卡）。
type Matcher struct {
	emb   llm.Embedder
	lm    llm.Completer
	cards []Card
	vecs  [][]float32

	TopK    int     // 交给 LLM 确认的候选数
	MinSim  float64 // 最高相似度低于它，直接判无匹配，不调用 LLM
	MinConf float64 // LLM 把握低于它，判无匹配
}

// 默认阈值，按 data/eval 评测集校准：正确匹配的最高相似度都在 0.50 以上，无关消息在 0.37–0.54，
// 所以相似度只用来挡掉明显无关的消息，最终由 LLM 确认（MinConf）决定。
const (
	DefaultTopK    = 3
	DefaultMinSim  = 0.40
	DefaultMinConf = 0.5
)

// NewMatcher 为全部卡片计算 trigger 向量。
func NewMatcher(ctx context.Context, emb llm.Embedder, lm llm.Completer, list []Card) (*Matcher, error) {
	if emb == nil || !emb.Enabled() {
		return nil, errors.New("card matching needs an embedding model")
	}
	texts := make([]string, len(list))
	for i, c := range list {
		texts[i] = TriggerText(c)
	}
	vecs, err := emb.Embed(ctx, texts)
	if err != nil {
		return nil, fmt.Errorf("embed card triggers: %w", err)
	}
	return &Matcher{emb: emb, lm: lm, cards: list, vecs: vecs, TopK: DefaultTopK, MinSim: DefaultMinSim, MinConf: DefaultMinConf}, nil
}

// Cards 全部卡片。
func (m *Matcher) Cards() []Card { return m.cards }

// Match 匹配一条客户消息。context 是可选的最近对话（帮助 LLM 理解），不参与向量检索。
func (m *Matcher) Match(ctx context.Context, message, context string) (*MatchResult, error) {
	vec, err := m.emb.Embed(ctx, []string{message})
	if err != nil {
		return nil, fmt.Errorf("embed message: %w", err)
	}
	cands := make([]Candidate, len(m.cards))
	for i, c := range m.cards {
		cands[i] = Candidate{CardID: c.ID, Name: c.Name, Score: cosine(vec[0], m.vecs[i])}
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].Score > cands[j].Score })
	if len(cands) > m.TopK {
		cands = cands[:m.TopK]
	}
	res := &MatchResult{Candidates: cands}
	if len(cands) == 0 {
		res.Reason = "no strategy cards loaded"
		return res, nil
	}
	res.Score = cands[0].Score
	if cands[0].Score < m.MinSim {
		res.Reason = fmt.Sprintf("最高相似度 %.2f 低于阈值 %.2f，没有足够相关的卡", cands[0].Score, m.MinSim)
		return res, nil
	}
	if m.lm == nil || !m.lm.Enabled() {
		res.Reason = "LLM 未配置，无法确认匹配"
		return res, nil
	}

	t0 := time.Now()
	text, err := m.confirm(ctx, message, context, cands)
	res.LLMMillis = time.Since(t0).Milliseconds()
	if err != nil {
		return nil, err
	}
	pick, perr := parsePick(text)
	if perr != nil {
		res.Reason = "LLM 输出无法解析：" + perr.Error()
		return res, nil
	}
	res.Confidence, res.Reason = pick.Confidence, pick.Reason
	if pick.CardID == "" || strings.EqualFold(pick.CardID, "none") {
		if res.Reason == "" {
			res.Reason = "LLM 认为候选卡都不合适"
		}
		return res, nil
	}
	var chosen *Candidate
	for i := range cands {
		if strings.EqualFold(cands[i].CardID, pick.CardID) {
			chosen = &cands[i]
		}
	}
	if chosen == nil {
		res.Reason = fmt.Sprintf("LLM 选了候选之外的卡 %q，已忽略", pick.CardID)
		return res, nil
	}
	if pick.Confidence < m.MinConf {
		res.Reason = fmt.Sprintf("LLM 把握 %.2f 低于阈值 %.2f（倾向 %s：%s）", pick.Confidence, m.MinConf, chosen.CardID, pick.Reason)
		return res, nil
	}
	res.Matched, res.CardID, res.Name, res.Score = true, chosen.CardID, chosen.Name, chosen.Score
	return res, nil
}

const confirmPrompt = `你帮外贸业务员判断：客户这封来信适用哪一张"策略卡"。
策略卡描述的是谈判/跟进中的典型场景。只在场景确实吻合时选卡；都不吻合就选 none，不要勉强。

只输出一个 JSON 对象：
{"card_id": "候选卡的 id 或 none", "confidence": 0 到 1 之间的数字, "reason": "一句话中文理由，指出来信里的哪句话对应卡片的哪个触发信号"}`

func (m *Matcher) confirm(ctx context.Context, message, context string, cands []Candidate) (string, error) {
	var b strings.Builder
	if context != "" {
		b.WriteString("【最近的往来】\n" + context + "\n\n")
	}
	b.WriteString("【客户来信】\n" + message + "\n\n【候选策略卡】\n")
	for _, cand := range cands {
		c, _ := Find(m.cards, cand.CardID)
		fmt.Fprintf(&b, "- id: %s\n  名称: %s\n  触发信号: %s\n  客户可能在做: %s\n", c.ID, c.Name,
			strings.Join(c.Trigger, "；"), strings.Join(c.Intent, "；"))
	}
	turns := []llm.Turn{{Role: "user", Content: b.String()}}
	if jc, ok := m.lm.(llm.JSONCompleter); ok {
		return jc.CompleteJSON(ctx, confirmPrompt, turns, 300)
	}
	return m.lm.Complete(ctx, confirmPrompt, turns, 300)
}

type pick struct {
	CardID     string  `json:"card_id"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}

func parsePick(text string) (*pick, error) {
	i, j := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if i < 0 || j <= i {
		return nil, errors.New("no JSON object")
	}
	var p pick
	if err := json.Unmarshal([]byte(text[i:j+1]), &p); err != nil {
		return nil, err
	}
	if p.Confidence > 1 { // 有的模型会给 0–100
		p.Confidence /= 100
	}
	p.CardID = strings.TrimSpace(p.CardID)
	return &p, nil
}

func cosine(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
