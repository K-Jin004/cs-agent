package cards

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// ---------- 槽位门禁 ----------

// SlotProblem 槽位缺失或不符合校验。
type SlotProblem struct {
	Slot    string `json:"slot"`
	Problem string `json:"problem"`
}

// MissingSlots 必填槽位缺失（空或只有空白）或不符合业务员批准的校验规则时返回问题列表；空 = 放行。
// 槽位值原样保存，这里不做任何改写。
func MissingSlots(c Card, values map[string]string) []SlotProblem {
	var out []SlotProblem
	for _, s := range c.RequiredSlots {
		v := values[s.Name]
		if strings.TrimSpace(v) == "" {
			out = append(out, SlotProblem{Slot: s.Name, Problem: "required"})
			continue
		}
		if s.Validation != "" {
			re, err := regexp.Compile(s.Validation)
			if err != nil {
				out = append(out, SlotProblem{Slot: s.Name, Problem: "invalid validation rule: " + err.Error()})
			} else if !re.MatchString(v) {
				out = append(out, SlotProblem{Slot: s.Name, Problem: "does not match " + s.Validation})
			}
		}
	}
	return out
}

// ---------- 事实核对：槽位值必须原样出现 ----------

var spaceRe = regexp.MustCompile(`\s+`)

func normalize(s string) string {
	return strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
}

// atoms 把一个槽位值拆成需要分别出现的片段：按换行、中英文分号拆开（多项条款常这样写）。
func atoms(v string) []string {
	var out []string
	for _, p := range regexp.MustCompile(`[\n;；]+`).Split(v, -1) {
		if p = normalize(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var numRe = regexp.MustCompile(`\d+(?:[.,]\d+)*`)

// MissingFacts 返回在 text 里没有原样出现的槽位片段（"槽位名: 片段"）。
// Verbatim 槽位要求每个片段原样出现（只忽略空白差异）；非 Verbatim 槽位（R2 的决定）只要求其中的数字都出现。
func MissingFacts(text string, c Card, values map[string]string) []string {
	norm := normalize(text)
	var out []string
	check := func(s Slot) {
		v := values[s.Name]
		if strings.TrimSpace(v) == "" {
			return
		}
		if s.Verbatim {
			for _, a := range atoms(v) {
				if !strings.Contains(norm, a) {
					out = append(out, s.Name+": "+a)
				}
			}
			return
		}
		have := map[string]bool{}
		for _, n := range numRe.FindAllString(norm, -1) {
			have[n] = true
		}
		for _, n := range numRe.FindAllString(v, -1) {
			if !have[n] {
				out = append(out, s.Name+": "+n)
			}
		}
	}
	for _, s := range c.RequiredSlots {
		check(s)
	}
	for _, s := range c.OptionalSlots {
		check(s)
	}
	return out
}

// ---------- 红线 ----------

// RedLineHit 草稿触犯了某条红线。
type RedLineHit struct {
	RedLine string `json:"red_line"`
	Match   string `json:"match"`
}

// 能用规则检查的红线，按红线自身的措辞识别（不按卡片 id 写死）：
//   - 写了 "a / b / c" 这样的英文词表（如 final / bottom / non-negotiable）→ 草稿不能出现这些词；
//   - 提到"价格"和"单位" → 每个金额后面都要有单位（/pc、per set …）；
//   - 提到"折扣" → 草稿里的折扣数字必须来自业务员填的槽位；
//   - 提到"日期" → 草稿里的日期必须来自业务员填的槽位。
// 其他红线需要人判断，返回在 manual 里，界面作为核对清单展示。

var wordListRe = regexp.MustCompile(`[A-Za-z][A-Za-z-]*(?:\s*/\s*[A-Za-z][A-Za-z-]*)+`)

var moneyRe = regexp.MustCompile(`(?i)(?:US\$|USD|RMB|CNY|EUR|€|\$|¥)\s?\d+(?:[.,]\d+)?|\d+(?:[.,]\d+)?\s?(?:USD|RMB|CNY|EUR|dollars?|yuan|元)`)

var unitAfterRe = regexp.MustCompile(`(?i)^\s*(?:/\s*\S|per\s+\w|each\b|a\s+(?:piece|pc|set|pair|kit|unit|machine)\b|每)`)

var percentRe = regexp.MustCompile(`(?i)\d+(?:\.\d+)?\s?(?:%|percent)`)

// discountWordRe 百分比附近有这些词才算折扣（"100% aging test" 不算）。
var discountWordRe = regexp.MustCompile(`(?i)discount|\boff\b|reduc|rebate|lower|cheaper|price cut|折扣|优惠|让利|降价|便宜`)

// discounts 草稿里的折扣表述：带折扣词的百分比，或 "discount of USD 5" 这类。
func discounts(draft string) []string {
	var out []string
	for _, loc := range percentRe.FindAllStringIndex(draft, -1) {
		lo, hi := max(0, loc[0]-40), min(len(draft), loc[1]+40)
		if discountWordRe.MatchString(draft[lo:hi]) {
			out = append(out, draft[loc[0]:loc[1]])
		}
	}
	out = append(out, discountAmountRe.FindAllString(draft, -1)...)
	return out
}

var discountAmountRe = regexp.MustCompile(`(?i)(?:discount|off)\s+(?:of\s+)?(?:US\$|USD|\$)\s?\d+(?:\.\d+)?`)

var dateRe = regexp.MustCompile(`(?i)\b\d{4}-\d{1,2}-\d{1,2}\b|\b\d{1,2}/\d{1,2}(?:/\d{2,4})?\b|\b(?:jan|feb|mar|apr|may|jun|jul|aug|sep|sept|oct|nov|dec)[a-z]*\.?\s+\d{1,2}(?:st|nd|rd|th)?\b|\b\d{1,2}(?:st|nd|rd|th)?\s+(?:jan|feb|mar|apr|may|jun|jul|aug|sep|sept|oct|nov|dec)[a-z]*\b|\d{1,2}月\d{1,2}日|\bwithin\s+\d+\s+(?:days?|weeks?)\b|\b\d+\s+(?:working\s+|business\s+)?days?\b`)

// CheckRedLines 检查草稿是否触犯卡片红线。slotText 是业务员填的全部槽位值（作为折扣、日期的合法来源）。
func CheckRedLines(c Card, draft, slotText string) (hits []RedLineHit, manual []string) {
	for _, rl := range c.RedLines {
		checked := false
		if words := wordListRe.FindString(rl); words != "" {
			checked = true
			for _, w := range strings.Split(words, "/") {
				w = strings.TrimSpace(w)
				if m := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(w) + `\b`).FindString(draft); m != "" {
					hits = append(hits, RedLineHit{RedLine: rl, Match: m})
				}
			}
		}
		if strings.Contains(rl, "价格") && strings.Contains(rl, "单位") {
			checked = true
			for _, loc := range moneyRe.FindAllStringIndex(draft, -1) {
				if !unitAfterRe.MatchString(draft[loc[1]:]) {
					hits = append(hits, RedLineHit{RedLine: rl, Match: draft[loc[0]:loc[1]]})
				}
			}
		}
		if strings.Contains(rl, "折扣") {
			checked = true
			for _, m := range discounts(draft) {
				if !containsAllNumbers(slotText, m) {
					hits = append(hits, RedLineHit{RedLine: rl, Match: m})
				}
			}
		}
		if strings.Contains(rl, "日期") {
			checked = true
			for _, m := range dateRe.FindAllString(draft, -1) {
				if !containsAllNumbers(slotText, m) {
					hits = append(hits, RedLineHit{RedLine: rl, Match: m})
				}
			}
		}
		if !checked {
			manual = append(manual, rl)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].RedLine < hits[j].RedLine })
	return hits, manual
}

// UnsourcedDates 草稿里在 source（槽位 + 对话）中找不到原文的日期/期限表述。
func UnsourcedDates(draft, source string) []string {
	src := strings.ToLower(normalize(source))
	var out []string
	for _, m := range dateRe.FindAllString(draft, -1) {
		if !strings.Contains(src, strings.ToLower(normalize(m))) {
			out = append(out, m)
		}
	}
	return out
}

// containsAllNumbers fragment 里的每个数字都出现在 source 里。
func containsAllNumbers(source, fragment string) bool {
	have := map[string]bool{}
	for _, n := range numRe.FindAllString(source, -1) {
		have[n] = true
	}
	for _, n := range numRe.FindAllString(fragment, -1) {
		if !have[n] {
			return false
		}
	}
	return true
}

// SlotsText 所有槽位值拼成一段文本（作为数字的合法来源）。
func SlotsText(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s: %s\n", k, values[k])
	}
	return b.String()
}
