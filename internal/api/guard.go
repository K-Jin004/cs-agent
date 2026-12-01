package api

import (
	"fmt"
	"regexp"
	"strings"

	"cs-agent/internal/store"
)

// 否认类说法（"我们没有 / 不生产 / 不能"）比编数字更危险：会直接替公司拒掉生意。
// 小模型不一定遵守 prompt，所以用代码找出这类句子提醒业务员核对，不自动改写。
var negationRe = regexp.MustCompile(`(?i)\b(we|i)\s+(do not|don't|cannot|can't|are not able to|are unable to|no longer|currently do not)\b` +
	`|\bnot\s+(currently\s+)?(available|manufactured?|produced?|made|offered|supplied)\b` +
	`|\bdo(es)?\s+not\s+(currently\s+)?(have|offer|make|manufacture|produce|supply)\b` +
	`|\bno\s+[\w-]+(\s+[\w-]+)?\s+in our\b` +
	`|我们没有|不提供|不生产|无法提供|不能做`)

var negWordRe = regexp.MustCompile(`(?i)\b(not|no|don't|cannot)\b|没有|不`)

// 替业务员做出的承诺（报价仍有效、保证……）也要提醒。
var commitmentRe = regexp.MustCompile(`(?i)\b(remains? valid|still valid|is valid (?:until|for)|price remains|we guarantee|guaranteed)\b|报价(?:仍然|依然)?有效|保证`)

// 替业务员承诺期限或结果（"within 24 hours"、"we'll resolve it"、"No further action needed"）：
// 业务员没答应过的期限和结果，客户会当真。
var deadlineRe = regexp.MustCompile(`(?i)\bwithin\s+(?:the\s+next\s+)?(?:\d+|an?|one|two|three|few|24|48)\s*(?:-\s*\d+\s*)?(?:business\s+|working\s+)?(?:minutes?|hours?|days?|weeks?)\b` +
	`|\bby\s+(?:tomorrow|tonight|today|monday|tuesday|wednesday|thursday|friday|saturday|sunday|(?:the\s+)?end\s+of\s+(?:the\s+)?(?:day|week|month))\b` +
	`|\b(?:we|i)(?:'ll|\s+will)\s+(?:resolve|fix|refund|ship|deliver|replace|reimburse|compensate|credit)\b` +
	`|\b(?:we|i)(?:'ll|\s+will)\s+get\s+back\s+to\s+you\s+(?:within|by|in|tomorrow|today)\b` +
	`|\bno\s+further\s+action\s+(?:is\s+)?(?:needed|required)\b` +
	`|\d+\s*(?:个)?(?:小时|天|个工作日)内|(?:明天|今天|本周)(?:内)?(?:发货|回复|解决|处理)|我们会(?:解决|退款|发货|补发|赔偿)`)

// draftWarnings 返回草稿里需要业务员特别核对的句子。
func draftWarnings(draft string, kb []store.KBHit) []string {
	var out []string
	for _, line := range sentences(placeholderRe.ReplaceAllString(draft, "")) {
		if commitmentRe.MatchString(line) {
			out = append(out, "The draft makes a promise on your behalf (e.g. that a quote is still valid). Confirm it is true: "+line)
		}
		if m := deadlineRe.FindString(line); m != "" && !kbSays(kb, m) {
			out = append(out, "The draft promises a deadline or outcome on your behalf. Make sure you can keep it: "+line)
		}
		if !negationRe.MatchString(line) {
			continue
		}
		if supportedNegation(line, kb) {
			out = append(out, fmt.Sprintf("The draft denies a product or capability (the knowledge base has a similar statement, but please check): %s", line))
		} else {
			out = append(out, fmt.Sprintf("The draft denies a product or capability with no basis in the knowledge base. The model probably guessed; check before sending: %s", line))
		}
	}
	return out
}

// supportedNegation 粗略判断：有某段资料本身含否定词，且与该句共享至少 2 个关键词。
func supportedNegation(line string, kb []store.KBHit) bool {
	terms := strings.Split(keywordQuery(line), " | ")
	for _, h := range kb {
		if !negWordRe.MatchString(h.Content) {
			continue
		}
		lc := strings.ToLower(h.Content)
		shared := 0
		for _, t := range terms {
			if t != "" && !negWordRe.MatchString(t) && strings.Contains(lc, t) {
				shared++
			}
		}
		if shared >= 2 {
			return true
		}
	}
	return false
}

var sentenceEnd = regexp.MustCompile(`[.!?。！？]\s+|\n+`)

// sentences 按行和句末标点切句（只判断含否定词的那一句，避免同一行的其他句子被当成依据）。
func sentences(s string) []string {
	s = strings.NewReplacer("’", "'", "‘", "'").Replace(s) // 弯撇号 don’t → don't，否定检测才认得
	var out []string
	for _, p := range sentenceEnd.Split(s, -1) {
		p = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(p), "-•* "))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ---------- 价格检查 ----------
// 金额/折扣只能来自业务员自己：指示里写的，或已经发给这个客户的消息。
// 知识库价格表、其他会话的记忆都只是内部参考，出现在草稿正文里就要提醒。
var moneyRe = regexp.MustCompile(`(?i)(?:USD|US\$|EUR|RMB|CNY|\$|€|¥)\s?\d[\d,]*(?:\.\d+)?` +
	`|\d[\d,]*(?:\.\d+)?\s?(?:USD|EUR|RMB|CNY|/\s?pcs?\b|/\s?piece|/\s?unit|per (?:pc|pcs|piece|unit))` +
	`|\d+(?:\.\d+)?\s?%\s*(?:discount|off)`)

func priceWarnings(draft, trusted string) []string {
	have := numbers(trusted)
	var out []string
	seen := map[string]bool{}
	for _, m := range moneyRe.FindAllString(placeholderRe.ReplaceAllString(draft, ""), -1) {
		for n := range numbers(m) {
			if have[n] == 0 && !seen[m] {
				seen[m] = true
				out = append(out, fmt.Sprintf("The draft quotes a price or discount \"%s\" that is not in your instruction or in anything you already sent this customer (it may come from an internal price list). Replace it with a confirmed price", strings.TrimSpace(m)))
			}
		}
	}
	return out
}

// sentByAgent 本会话里业务员已经发给客户的内容（价格检查的可信来源）。
func sentByAgent(msgs []store.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		if m.Sender == "agent" && m.Status == "sent" {
			b.WriteString(m.Content + "\n")
		}
	}
	return b.String()
}

// 模型常在结尾加 "[Your Name]" 之类的英文占位行；署名由业务员自己的邮箱签名负责，直接删掉。
var signaturePlaceholderRe = regexp.MustCompile(`(?m)^[ \t]*\[(?:Your|Sales|Company|Name|Title|Phone|Email|Contact)[^\]\n]*\][ \t]*\n?`)

func stripSignaturePlaceholders(s string) string {
	return strings.TrimSpace(signaturePlaceholderRe.ReplaceAllString(s, ""))
}

// modelCodeRe 型号：字母 + 数字，如 DL-6060、WP-36、X200。
var modelCodeRe = regexp.MustCompile(`\b[A-Z]{1,5}-?\d{2,5}[A-Z]?\b`)

// strongKBDist 与问题足够相关的知识库片段（实测相关问题的最佳命中在 0.23–0.45）。
const strongKBDist = 0.45

// unaskedModels 草稿（含占位符里的提示）提到的型号，既不在对话里、也不在足够相关的资料里：
// 通常是模型把只沾边的检索资料当成了答案（例如客户问付款，草稿却讲某型号的认证和价格）。
func unaskedModels(draft, conversation string, kb []store.KBHit) []string {
	support := conversation
	for _, h := range kb {
		if h.Distance <= strongKBDist {
			support += "\n" + h.Content
		}
	}
	sup := strings.ToUpper(support)
	seen := map[string]bool{}
	var out []string
	for _, m := range modelCodeRe.FindAllString(draft, -1) {
		if seen[m] || strings.Contains(sup, m) || strings.Contains(sup, strings.ReplaceAll(m, "-", "")) {
			continue
		}
		seen[m] = true
		out = append(out, fmt.Sprintf("The draft brings up %s, which the customer never mentioned. The model may have used unrelated knowledge-base material; check that it answers what was asked", m))
	}
	return out
}

// kbSays 知识库里原样写着这个说法（例如通用政策"within 30 days"），草稿照搬它就不算替业务员新做的承诺。
func kbSays(kb []store.KBHit, phrase string) bool {
	p := strings.ToLower(strings.Join(strings.Fields(phrase), " "))
	for _, h := range kb {
		if strings.Contains(strings.ToLower(strings.Join(strings.Fields(h.Content), " ")), p) {
			return true
		}
	}
	return false
}
