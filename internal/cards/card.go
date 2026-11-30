// Package cards 策略卡：加载、字段迁移（v0.1 → v0.2）、匹配、槽位门禁、红线与事实核对。
//
// 卡片内容来自 data/strategy-cards.jsonl（业务员审阅的草稿，含未脱敏的商业信息，不进 git）。
// 本包不编造卡片内容：v0.1 没有的字段只填确定性的默认值，并标明来源。
package cards

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// SchemaVersion 迁移后的卡片格式版本。
const SchemaVersion = "0.2"

// RawCard data/strategy-cards.jsonl 里 v0.1 的原始字段，原样保留。
type RawCard struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Stage          string   `json:"stage"`
	Signals        []string `json:"signals"`
	LikelyIntent   []string `json:"likely_intent"`
	Options        []string `json:"options"`
	Pitfalls       []string `json:"pitfalls"`
	Evidence       []string `json:"evidence"`
	AIMode         string   `json:"ai_mode"`
	RequiredSlots  []string `json:"required_slots"`
	MustNot        []string `json:"must_not"`
	AskSalesperson []string `json:"ask_salesperson"`
	Confidence     string   `json:"confidence"`
}

// Slot 槽位。必填槽位只能由业务员填写；SuggestFrom 不为空时，工具结果会作为参考展示，但不会自动填入。
type Slot struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // v0.1 没有类型，默认 text
	Description string `json:"description"`
	Validation  string `json:"validation,omitempty"` // 正则；只有业务员批准的建议才会生效
	Example     string `json:"example,omitempty"`
	// SuggestFrom 这个槽位的信息通常来自哪里：kb（资料库）/ history（客户说过的话）。空 = 业务员自己的判断或数据。
	SuggestFrom string `json:"suggest_from,omitempty"`
	// Verbatim 草稿和润色稿里必须原样出现这个值。R2 卡的"业务员的决定"是给 AI 的指示，不要求原样出现，只核对其中的数字。
	Verbatim bool `json:"verbatim"`
	// System 由迁移逻辑补充的槽位（不在原卡里），界面上会注明。
	System bool `json:"system,omitempty"`
}

// ToolSpec 卡片声明的工具。ArgsMapping 的值是模板：{{message}}、{{conversation_id}}、{{slot:名称}}。
type ToolSpec struct {
	Name        string            `json:"name"`
	ArgsMapping map[string]string `json:"args_mapping"`
}

// Card v0.2 策略卡。
type Card struct {
	SchemaVersion string `json:"schema_version"`
	ID            string `json:"id"`
	Name          string `json:"name"`
	Stage         string `json:"stage"`
	// Trigger 何时使用（来自 v0.1 signals）
	Trigger []string `json:"trigger"`
	// Intent 客户可能的意图（来自 v0.1 likely_intent）
	Intent []string `json:"intent"`
	// AIMode R1 = AI 起草、人工确认；R2 = AI 只列选项、业务员决定
	AIMode        string     `json:"ai_mode"`
	RequiredSlots []Slot     `json:"required_slots"`
	OptionalSlots []Slot     `json:"optional_slots"`
	Tools         []ToolSpec `json:"tools"`
	KBQueries     []string   `json:"kb_queries"`
	// DraftInstructions 写作要点（来自 v0.1 options + pitfalls）
	DraftInstructions []string `json:"draft_instructions"`
	// RedLines 禁止出现的承诺或措辞（来自 v0.1 must_not）
	RedLines []string `json:"red_lines"`
	// EscalateWhen v0.1 没有这个字段，暂为空，等业务员补充
	EscalateWhen []string `json:"escalate_when"`

	// 以下为 v0.1 原有字段，原样保留
	Options        []string `json:"options"`
	Pitfalls       []string `json:"pitfalls"`
	Evidence       []string `json:"evidence"`
	AskSalesperson []string `json:"ask_salesperson"`
	Confidence     string   `json:"confidence"`

	// Defaults 哪些字段是迁移时填的默认值（不是卡片作者写的），界面会注明。
	Defaults []string `json:"defaults"`
}

// DecisionSlot R2 卡由迁移补充的必填槽位：业务员自己的决定。
const DecisionSlot = "业务员的决定"

// DefaultTools 卡片没有声明工具时，按这个顺序确定性执行。
func DefaultTools() []ToolSpec {
	return []ToolSpec{
		{Name: "kb_search", ArgsMapping: map[string]string{"query": "{{message}}"}},
		{Name: "customer_history", ArgsMapping: map[string]string{"conversation_id": "{{conversation_id}}"}},
	}
}

// Migrate 把 v0.1 卡片转成 v0.2。不丢字段：v0.1 的每个字段都映射到新字段或原样保留。
func Migrate(r RawCard) Card {
	c := Card{
		SchemaVersion:     SchemaVersion,
		ID:                r.ID,
		Name:              r.Name,
		Stage:             r.Stage,
		Trigger:           nonNil(r.Signals),
		Intent:            nonNil(r.LikelyIntent),
		AIMode:            r.AIMode,
		RequiredSlots:     []Slot{},
		OptionalSlots:     []Slot{},
		Tools:             DefaultTools(),
		KBQueries:         []string{"{{message}}"},
		DraftInstructions: []string{},
		RedLines:          nonNil(r.MustNot),
		EscalateWhen:      []string{},
		Options:           nonNil(r.Options),
		Pitfalls:          nonNil(r.Pitfalls),
		Evidence:          nonNil(r.Evidence),
		AskSalesperson:    nonNil(r.AskSalesperson),
		Confidence:        r.Confidence,
		Defaults:          []string{"tools", "kb_queries", "escalate_when", "optional_slots", "slot types"},
	}
	for _, o := range r.Options {
		c.DraftInstructions = append(c.DraftInstructions, "可选打法："+o)
	}
	for _, p := range r.Pitfalls {
		c.DraftInstructions = append(c.DraftInstructions, "避免："+p)
	}
	for _, name := range r.RequiredSlots {
		c.RequiredSlots = append(c.RequiredSlots, Slot{
			Name: name, Type: "text", Description: name, SuggestFrom: suggestFrom(name), Verbatim: true,
		})
	}
	if r.AIMode == "R2" {
		c.RequiredSlots = append(c.RequiredSlots, Slot{
			Name: DecisionSlot, Type: "text", System: true,
			Description: "R2 卡：AI 只列选项。请从可选打法里选一种，或写下你的决定（价格、让步、条款由你定）",
		})
	}
	return c
}

// suggestFrom 按槽位名判断信息通常来自哪里（只看原卡写的字面描述）。
func suggestFrom(name string) string {
	switch {
	case strings.Contains(name, "资料库"):
		return "kb"
	case strings.Contains(name, "客户此前") || strings.Contains(name, "客户回答") || strings.Contains(name, "客户披露") || strings.Contains(name, "客户在等"):
		return "history"
	}
	return ""
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// SlotSpec 业务员批准的槽位细化（类型、校验、示例）。未批准的建议不生效。
type SlotSpec struct {
	CardID      string `json:"card_id"`
	Slot        string `json:"slot"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Validation  string `json:"validation"`
	Example     string `json:"example"`
	Approved    bool   `json:"approved"`
}

// Loaded 一张卡和它的原始 JSON。
type Loaded struct {
	Card Card
	Raw  json.RawMessage
}

// LoadFile 读取 v0.1 卡片文件并迁移；specsPath 可为空或不存在。
func LoadFile(path, specsPath string) ([]Loaded, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Loaded
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	line := 0
	seen := map[string]bool{}
	for sc.Scan() {
		line++
		b := strings.TrimSpace(sc.Text())
		if b == "" {
			continue
		}
		var r RawCard
		if err := json.Unmarshal([]byte(b), &r); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, line, err)
		}
		if r.ID == "" || seen[r.ID] {
			return nil, fmt.Errorf("%s:%d: missing or duplicate card id %q", path, line, r.ID)
		}
		seen[r.ID] = true
		out = append(out, Loaded{Card: Migrate(r), Raw: json.RawMessage(b)})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if specsPath != "" {
		if err := applySpecs(out, specsPath); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return out, nil
}

func applySpecs(cards []Loaded, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		b := strings.TrimSpace(sc.Text())
		if b == "" {
			continue
		}
		var sp SlotSpec
		if err := json.Unmarshal([]byte(b), &sp); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if !sp.Approved {
			continue
		}
		for i := range cards {
			if cards[i].Card.ID != sp.CardID {
				continue
			}
			for j := range cards[i].Card.RequiredSlots {
				s := &cards[i].Card.RequiredSlots[j]
				if s.Name != sp.Slot {
					continue
				}
				if sp.Type != "" {
					s.Type = sp.Type
				}
				if sp.Description != "" {
					s.Description = sp.Description
				}
				s.Validation, s.Example = sp.Validation, sp.Example
			}
		}
	}
	return sc.Err()
}

// TriggerText 用于向量检索的文本：名称 + 触发信号 + 可能意图。
func TriggerText(c Card) string {
	return c.Name + "\n" + strings.Join(c.Trigger, "\n") + "\n" + strings.Join(c.Intent, "\n")
}

// Find 按 id 找卡。
func Find(list []Card, id string) (Card, bool) {
	for _, c := range list {
		if c.ID == id {
			return c, true
		}
	}
	return Card{}, false
}
