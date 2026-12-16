package api

import (
	"regexp"
	"strings"
	"testing"
	"unicode"
)

var allPrompts = map[string]string{
	"systemPrompt":  systemPrompt,
	"composePrompt": composePrompt,
	"polishPrompt":  polishPrompt,
	"summaryPrompt": summaryPrompt,
}

// Every prompt is English only.
func TestPromptsAreEnglish(t *testing.T) {
	for name, p := range allPrompts {
		for _, r := range p {
			if unicode.Is(unicode.Han, r) || (r >= 0x3000 && r <= 0x303f) || (r >= 0xff00 && r <= 0xffef) {
				t.Errorf("%s contains non-English character %q", name, r)
				break
			}
		}
	}
}

// The placeholder format taught to the model must be the one the code detects
// (polish refuses to run while one is left, the UI highlights them).
func TestPromptPlaceholdersMatchCode(t *testing.T) {
	re := regexp.MustCompile(`\[Rep to confirm:[^\]\n]*\]`)
	found := re.FindAllString(systemPrompt, -1)
	if len(found) < 8 {
		t.Fatalf("expected the system prompt to show many placeholders, found %d", len(found))
	}
	for _, ph := range found {
		if !placeholderRe.MatchString(ph) {
			t.Errorf("placeholderRe does not match the prompt example %q", ph)
		}
	}
	if !strings.Contains(composePrompt, "[Rep to confirm: <item>]") {
		t.Error("composePrompt must teach the same placeholder format")
	}
}

// The section headers the code builds must be the ones the prompts refer to.
func TestPromptHeadersMatchBlocks(t *testing.T) {
	ref := referenceBlock(nil, nil)
	for _, h := range []string{"## Knowledge base", "## Past correspondence"} {
		if !strings.Contains(ref, h) || !strings.Contains(systemPrompt, h) {
			t.Errorf("header %q must appear in both referenceBlock and systemPrompt", h)
		}
	}
	for _, h := range []string{"## Salesperson's instruction", "## Conversation log", "## My tone examples"} {
		if !strings.Contains(composePrompt, h) {
			t.Errorf("composePrompt does not mention %q", h)
		}
	}
	for _, h := range []string{"## My past replies", "## Draft to polish"} {
		if !strings.Contains(polishPrompt, h) {
			t.Errorf("polishPrompt does not mention %q", h)
		}
	}
}
