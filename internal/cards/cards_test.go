package cards

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"cs-agent/internal/llm"
)

// ---------- 测试替身 ----------

// fakeEmbed 按关键词出现与否生成向量，便于构造"相似/不相似"。
type fakeEmbed struct{ words []string }

func (f fakeEmbed) Enabled() bool { return true }
func (f fakeEmbed) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v := make([]float32, len(f.words)+1)
		v[len(f.words)] = 0.01 // 避免零向量
		for j, w := range f.words {
			if strings.Contains(strings.ToLower(t), w) {
				v[j] = 1
			}
		}
		out[i] = v
	}
	return out, nil
}

type fakeLLM struct {
	reply string
	calls int
}

func (f *fakeLLM) Enabled() bool { return true }
func (f *fakeLLM) Complete(context.Context, string, []llm.Turn, int) (string, error) {
	f.calls++
	return f.reply, nil
}

func testCards() []Card {
	return []Card{
		Migrate(RawCard{ID: "S05", Name: "客户宣称 final 价格", Signals: []string{"customer says final price"}, AIMode: "R2",
			RequiredSlots: []string{"对方给出的约束"}, MustNot: []string{"在草稿里使用 final / bottom / non-negotiable 等措辞"}}),
		Migrate(RawCard{ID: "S20", Name: "邀请来访", Signals: []string{"customer plans a visit"}, AIMode: "R1",
			RequiredSlots: []string{"展会/来访日期"}, MustNot: []string{"编造展会参展信息"}}),
	}
}

func newTestMatcher(t *testing.T, reply string) (*Matcher, *fakeLLM) {
	t.Helper()
	lm := &fakeLLM{reply: reply}
	m, err := NewMatcher(context.Background(), fakeEmbed{words: []string{"final", "price", "visit"}}, lm, testCards())
	if err != nil {
		t.Fatal(err)
	}
	return m, lm
}

// ---------- 迁移 ----------

func TestMigrateKeepsEveryField(t *testing.T) {
	r := RawCard{ID: "S99", Name: "n", Stage: "谈判", Signals: []string{"sig"}, LikelyIntent: []string{"int"},
		Options: []string{"opt"}, Pitfalls: []string{"pit"}, Evidence: []string{"T1-01"}, AIMode: "R2",
		RequiredSlots: []string{"资料库中的认证清单", "客户此前说明的采购时间", "目标价"}, MustNot: []string{"mn"},
		AskSalesperson: []string{"ask"}, Confidence: "A"}
	c := Migrate(r)
	if c.Trigger[0] != "sig" || c.Intent[0] != "int" || c.RedLines[0] != "mn" || c.Options[0] != "opt" ||
		c.Pitfalls[0] != "pit" || c.Evidence[0] != "T1-01" || c.AskSalesperson[0] != "ask" || c.Confidence != "A" || c.Stage != "谈判" {
		t.Fatalf("field lost in migration: %+v", c)
	}
	if len(c.DraftInstructions) != 2 || len(c.Tools) != 2 || c.Tools[0].Name != "kb_search" {
		t.Fatalf("defaults: %+v %+v", c.DraftInstructions, c.Tools)
	}
	// R2 卡补一个"业务员的决定"槽位；原有槽位名不变
	if len(c.RequiredSlots) != 4 || c.RequiredSlots[3].Name != DecisionSlot || !c.RequiredSlots[3].System || c.RequiredSlots[3].Verbatim {
		t.Fatalf("slots: %+v", c.RequiredSlots)
	}
	if c.RequiredSlots[0].SuggestFrom != "kb" || c.RequiredSlots[1].SuggestFrom != "history" || c.RequiredSlots[2].SuggestFrom != "" {
		t.Fatalf("suggest_from: %+v", c.RequiredSlots)
	}
	// 新字段都能序列化（JSON 里不是 null）
	b, _ := json.Marshal(c)
	if strings.Contains(string(b), "null") {
		t.Fatalf("null field in %s", b)
	}
}

// ---------- 匹配 ----------

func TestMatchPicksConfirmedCard(t *testing.T) {
	m, lm := newTestMatcher(t, `{"card_id":"S05","confidence":0.9,"reason":"客户说 final price"}`)
	r, err := m.Match(context.Background(), "This is our final price, take it or leave it", "")
	if err != nil {
		t.Fatal(err)
	}
	if !r.Matched || r.CardID != "S05" || r.Score <= 0.5 || r.Confidence != 0.9 || r.Reason == "" || lm.calls != 1 {
		t.Fatalf("got %+v (llm calls %d)", r, lm.calls)
	}
}

func TestMatchLowScoreReturnsNoMatchWithoutLLM(t *testing.T) {
	m, lm := newTestMatcher(t, `{"card_id":"S05","confidence":0.9}`)
	r, err := m.Match(context.Background(), "Happy new year to your team!", "")
	if err != nil {
		t.Fatal(err)
	}
	if r.Matched || lm.calls != 0 || !strings.Contains(r.Reason, "阈值") {
		t.Fatalf("low similarity must not match or call the LLM: %+v (calls %d)", r, lm.calls)
	}
}

func TestMatchLLMSaysNone(t *testing.T) {
	m, _ := newTestMatcher(t, `{"card_id":"none","confidence":0.8,"reason":"只是问候"}`)
	r, _ := m.Match(context.Background(), "price visit", "")
	if r.Matched {
		t.Fatalf("LLM said none: %+v", r)
	}
}

func TestMatchLowConfidenceAndOutsideCandidates(t *testing.T) {
	m, _ := newTestMatcher(t, `{"card_id":"S05","confidence":0.3,"reason":"不太确定"}`)
	if r, _ := m.Match(context.Background(), "final price", ""); r.Matched {
		t.Fatalf("low confidence must not match: %+v", r)
	}
	m, _ = newTestMatcher(t, `{"card_id":"S01","confidence":0.95,"reason":"x"}`)
	m.TopK = 1
	if r, _ := m.Match(context.Background(), "final price", ""); r.Matched {
		t.Fatalf("card outside top-k must not match: %+v", r)
	}
}

// ---------- 槽位门禁 ----------

func TestMissingSlotsBlocks(t *testing.T) {
	c := testCards()[0] // S05: 对方给出的约束 + 业务员的决定
	if p := MissingSlots(c, map[string]string{}); len(p) != 2 {
		t.Fatalf("both required slots missing, got %+v", p)
	}
	if p := MissingSlots(c, map[string]string{"对方给出的约束": "  ", DecisionSlot: "hold 150"}); len(p) != 1 || p[0].Slot != "对方给出的约束" {
		t.Fatalf("blank value must count as missing, got %+v", p)
	}
	if p := MissingSlots(c, map[string]string{"对方给出的约束": "budget 140 USD/pair", DecisionSlot: "hold 150"}); len(p) != 0 {
		t.Fatalf("all filled must pass, got %+v", p)
	}
	c.RequiredSlots[0].Validation = `\d`
	if p := MissingSlots(c, map[string]string{"对方给出的约束": "no number", DecisionSlot: "x"}); len(p) != 1 {
		t.Fatalf("approved validation must apply, got %+v", p)
	}
}

// ---------- 事实核对 ----------

func TestMissingFactsDetectsChangedNumber(t *testing.T) {
	c := Migrate(RawCard{ID: "S13", AIMode: "R2", RequiredSlots: []string{"MOQ 阶梯", "价格有效期与调价机制"}})
	slots := map[string]string{
		"MOQ 阶梯":     "500 pcs: USD 8.5/pc; 1000 pcs: USD 8.2/pc",
		"价格有效期与调价机制": "valid for 30 days",
		DecisionSlot: "accept their MOQ of 500 but keep USD 8.5",
	}
	good := "For 500 pcs: USD 8.5/pc and for 1000 pcs: USD 8.2/pc. Prices are valid for 30 days."
	if m := MissingFacts(good, c, slots); len(m) != 0 {
		t.Fatalf("all facts present, got %v", m)
	}
	bad := "For 500 pcs: USD 8.5/pc and for 1000 pcs: USD 8.0/pc. Prices are valid for 30 days."
	if m := MissingFacts(bad, c, slots); len(m) != 1 || !strings.Contains(m[0], "8.2") {
		t.Fatalf("changed price must be reported, got %v", m)
	}
	dropped := "For 500 pcs: USD 8.5/pc and for 1000 pcs: USD 8.2/pc. Prices are valid for one month."
	if m := MissingFacts(dropped, c, slots); len(m) != 1 || !strings.Contains(m[0], "30 days") {
		t.Fatalf("rewritten term must be reported, got %v", m)
	}
	// 只有空白差异不算改动
	spaced := "For 500 pcs:  USD 8.5/pc\nand for 1000 pcs: USD 8.2/pc. Prices are valid   for 30 days."
	if m := MissingFacts(spaced, c, slots); len(m) != 0 {
		t.Fatalf("whitespace-only change must pass, got %v", m)
	}
}

// ---------- 红线 ----------

func TestCheckRedLines(t *testing.T) {
	c := Card{RedLines: []string{
		"在草稿里使用 final / bottom / non-negotiable 等措辞",
		"任何价格表述缺少单位",
		"自行给出折扣数字",
		"草稿里自行写交付日期",
		"贬低竞争对手",
	}}
	slots := "目标价: USD 150/pair\n决定: 3% off for 1000 pairs"
	draft := "This is our bottom price: USD 150. We can offer 3% off, or even 5% for repeat orders. Delivery on Mar 15."
	hits, manual := CheckRedLines(c, draft, slots)
	got := map[string]bool{}
	for _, h := range hits {
		got[h.Match] = true
	}
	for _, want := range []string{"bottom", "USD 150", "5%", "Mar 15"} {
		if !got[want] {
			t.Errorf("expected hit %q, got %+v", want, hits)
		}
	}
	if got["3%"] {
		t.Errorf("3%% comes from the rep's slot and must not be flagged: %+v", hits)
	}
	if len(manual) != 1 || manual[0] != "贬低竞争对手" {
		t.Errorf("manual checklist: %v", manual)
	}
	if h, _ := CheckRedLines(c, "All units pass a 100% aging test.", ""); len(h) != 0 {
		t.Errorf("a percentage without a discount word is not a discount: %+v", h)
	}
	if d := UnsourcedDates("Please confirm by December 10. Delivery in 25 days.", "lead time 25 days"); len(d) != 1 || d[0] != "December 10" {
		t.Errorf("unsourced dates: %v", d)
	}
	if h, _ := CheckRedLines(c, "Price: USD 150/pair, valid for 30 days.", "USD 150/pair 30"); len(h) != 0 {
		t.Errorf("clean draft flagged: %+v", h)
	}
}

// 真实卡片文件在 data/（不进 git）；存在时检查能完整加载、迁移不丢卡。
func TestLoadRealCardsIfPresent(t *testing.T) {
	list, err := LoadFile("../../data/strategy-cards.jsonl", "../../data/strategy-cards.slot-suggestions.jsonl")
	if err != nil {
		t.Skipf("data file not available: %v", err)
	}
	if len(list) != 25 {
		t.Fatalf("want 25 cards, got %d", len(list))
	}
	for _, l := range list {
		var raw RawCard
		if err := json.Unmarshal(l.Raw, &raw); err != nil {
			t.Fatal(err)
		}
		extra := 0
		if raw.AIMode == "R2" {
			extra = 1
		}
		if len(l.Card.RequiredSlots) != len(raw.RequiredSlots)+extra || len(l.Card.RedLines) != len(raw.MustNot) || len(l.Card.Trigger) != len(raw.Signals) {
			t.Errorf("%s: migration changed counts", raw.ID)
		}
	}
}
