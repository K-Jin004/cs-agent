package api

import (
	"fmt"
	"regexp"
	"strings"

	"cs-agent/internal/store"
)

// Denials ("we do not have / do not make / cannot") are more dangerous than a made-up number: they turn business away on the company's behalf.
// Small models do not always obey the prompt, so code finds such sentences and asks the salesperson to check them; it never rewrites them.
var negationRe = regexp.MustCompile(`(?i)\b(we|i)\s+(do not|don't|cannot|can't|are not able to|are unable to|no longer|currently do not)\b` +
	`|\bnot\s+(currently\s+)?(available|manufactured?|produced?|made|offered|supplied)\b` +
	`|\bdo(es)?\s+not\s+(currently\s+)?(have|offer|make|manufacture|produce|supply)\b` +
	`|\bno\s+[\w-]+(\s+[\w-]+)?\s+in our\b`)

var negWordRe = regexp.MustCompile(`(?i)\b(not|no|don't|cannot)\b`)

// Promises made on the salesperson's behalf (quote still valid, guarantees...) are flagged too.
var commitmentRe = regexp.MustCompile(`(?i)\b(remains? valid|still valid|is valid (?:until|for)|price remains|we guarantee|guaranteed)\b`)

// Deadlines or outcomes promised on the salesperson's behalf ("within 24 hours", "we'll resolve it", "No further action needed"):
// the customer will take a deadline or outcome the salesperson never agreed to as real.
var deadlineRe = regexp.MustCompile(`(?i)\bwithin\s+(?:the\s+next\s+)?(?:\d+|an?|one|two|three|few|24|48)\s*(?:-\s*\d+\s*)?(?:business\s+|working\s+)?(?:minutes?|hours?|days?|weeks?)\b` +
	`|\bby\s+(?:tomorrow|tonight|today|monday|tuesday|wednesday|thursday|friday|saturday|sunday|(?:the\s+)?end\s+of\s+(?:the\s+)?(?:day|week|month))\b` +
	`|\b(?:we|i)(?:'ll|\s+will)\s+(?:resolve|fix|refund|ship|deliver|replace|reimburse|compensate|credit)\b` +
	`|\b(?:we|i)(?:'ll|\s+will)\s+get\s+back\s+to\s+you\s+(?:within|by|in|tomorrow|today)\b` +
	`|\bno\s+further\s+action\s+(?:is\s+)?(?:needed|required)\b`)

// Claims about a relationship with a named company ("we supply SANY", "we have a cooperative relationship with XCMG",
// "we do not work with SANY"). A logo page or reference list does not prove a current relationship, and naming a customer may
// need their permission, so the salesperson must confirm. The name has to start with a capital letter after the verb.
var relationshipRe = regexp.MustCompile(`(?i:\b(?:we|our company|our factory)\b[^.\n]{0,40}?\b(?:supply|supplies|supplied|supplying|serve|serves|served|serving|work(?:s|ed|ing)? with|cooperat\w*|partner\w*|relationship)\b|\bour\s+(?:main\s+)?(?:customers?|clients?|partners?)\s+(?:include|are)\b)[^.\n]{0,40}?\b([A-Z][A-Za-z0-9&-]{2,})`)

// Capitalized words that are not another company's name (our own name, places, standards, units).
var notCompany = map[string]bool{"We": true, "Our": true, "The": true, "This": true, "These": true, "Flag-up": true, "Flag-Up": true,
	"Ningbo": true, "China": true, "Chinese": true, "Zhejiang": true, "ISO": true, "NAS": true, "VDC": true, "OEM": true, "Rep": true}

func relationshipClaim(line string) string {
	for _, m := range relationshipRe.FindAllStringSubmatch(line, -1) {
		if !notCompany[m[1]] && !strings.HasPrefix(m[1], "IP") {
			return m[1]
		}
	}
	return ""
}

// draftWarnings returns the sentences in the draft that the salesperson should check carefully.
func draftWarnings(draft string, kb []store.KBHit) []string {
	var out []string
	for _, line := range sentences(placeholderRe.ReplaceAllString(draft, "")) {
		if commitmentRe.MatchString(line) {
			out = append(out, "The draft makes a promise on your behalf (e.g. that a quote is still valid). Confirm it is true: "+line)
		}
		if m := deadlineRe.FindString(line); m != "" && !kbSays(kb, m) {
			out = append(out, "The draft promises a deadline or outcome on your behalf. Make sure you can keep it: "+line)
		}
		if name := relationshipClaim(line); name != "" {
			out = append(out, fmt.Sprintf("The draft states a business relationship with %s. A logo or reference list is not proof: confirm it is current and that you may name them: %s", name, line))
			continue // a denial of the same relationship is covered by this warning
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

// supportedNegation is a rough test: some passage itself contains a negation word and shares at least 2 keywords with the sentence.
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

var sentenceEnd = regexp.MustCompile(`[.!?]\s+|\n+`)

// sentences splits text by line and sentence-ending punctuation (only the sentence containing the negation is judged, so other sentences on the same line are not taken as support).
func sentences(s string) []string {
	s = strings.NewReplacer("’", "'", "‘", "'").Replace(s) // curly apostrophe don’t -> don't, so negation detection recognizes it
	var out []string
	for _, p := range sentenceEnd.Split(s, -1) {
		p = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(p), "-•* "))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ---------- Price check ----------
// Amounts and discounts may only come from the salesperson: written in the instruction, or in a message already sent to this customer.
// Knowledge-base price lists and memories from other conversations are internal reference only; if they show up in the draft body, warn.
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

// sentByAgent is what the salesperson has already sent to the customer in this conversation (the trusted source for the price check).
func sentByAgent(msgs []store.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		if m.Sender == "agent" && m.Status == "sent" {
			b.WriteString(m.Content + "\n")
		}
	}
	return b.String()
}

// The model often adds a line like "[Your Name]" at the end; the signature is the salesperson's own email signature, so such lines are simply removed.
var signaturePlaceholderRe = regexp.MustCompile(`(?m)^[ \t]*\[(?:Your|Sales|Company|Name|Title|Phone|Email|Contact)[^\]\n]*\][ \t]*\n?`)

func stripSignaturePlaceholders(s string) string {
	return strings.TrimSpace(signaturePlaceholderRe.ReplaceAllString(s, ""))
}

// modelCodeRe matches model codes: letters + digits, such as DL-6060, WP-36, X200.
var modelCodeRe = regexp.MustCompile(`\b[A-Z]{1,5}-?\d{2,5}[A-Z]?\b`)

// strongKBDist marks knowledge-base chunks that are relevant enough to the question (measured: the best hit for a relevant question is 0.23-0.45).
const strongKBDist = 0.45

// unaskedModels returns model codes the draft mentions (including hints inside placeholders) that are neither in the conversation nor in sufficiently relevant material:
// usually the model took loosely related retrieved material as the answer (for example the customer asked about payment and the draft talks about a model's certification and price).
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

// kbSays reports whether the knowledge base states this phrase verbatim (for example the general policy "within 30 days"); copying it is not a new commitment made on the salesperson's behalf.
func kbSays(kb []store.KBHit, phrase string) bool {
	p := strings.ToLower(strings.Join(strings.Fields(phrase), " "))
	for _, h := range kb {
		if strings.Contains(strings.ToLower(strings.Join(strings.Fields(h.Content), " ")), p) {
			return true
		}
	}
	return false
}
