package api

import (
	"strings"
	"testing"
	"time"

	"cs-agent/internal/cards"
	"cs-agent/internal/store"
)

func pipelineCard() cards.Card {
	return cards.Migrate(cards.RawCard{ID: "S13", Name: "条款打包", AIMode: "R1",
		RequiredSlots: []string{"MOQ 阶梯", "量产账期"}, MustNot: []string{"在草稿里使用 final / bottom / non-negotiable 等措辞"}})
}

func TestCheckPolishRejectsChangedNumber(t *testing.T) {
	c := pipelineCard()
	slots := map[string]string{"MOQ 阶梯": "300 pcs at USD 9.6/pc", "量产账期": "30% deposit, 70% before shipment"}
	draft := "Hi Tom,\nFor 300 pcs at USD 9.6/pc, payment is 30% deposit, 70% before shipment."
	ok := checkPolish(draft, "Hi Tom,\nWe can do 300 pcs at USD 9.6/pc. Payment terms: 30% deposit, 70% before shipment.", c, slots, 0)
	if !ok.Accepted {
		t.Fatalf("faithful polish rejected: %+v", ok)
	}
	bad := checkPolish(draft, "Hi Tom,\nWe can do 300 pcs at USD 9.5/pc. Payment terms: 30% deposit, 70% before shipment.", c, slots, 0)
	if bad.Accepted || len(bad.MissingFacts) == 0 || len(bad.NumAdded) == 0 {
		t.Fatalf("changed price must be rejected: %+v", bad)
	}
	worded := checkPolish(draft, "Hi Tom,\nWe can do 300 pcs at USD 9.6/pc with a 30 percent deposit and the rest before shipment.", c, slots, 0)
	if worded.Accepted {
		t.Fatalf("rewording a payment term must be rejected: %+v", worded)
	}
	// 原草稿就缺的槽位值不算润色的错
	partial := "Hi Tom,\nFor 300 pcs at USD 9.6/pc."
	if p := checkPolish(partial, "Hi Tom,\nWe can do 300 pcs at USD 9.6/pc.", c, slots, 0); !p.Accepted {
		t.Fatalf("polish must not be blamed for a fact the draft already lacked: %+v", p)
	}
	redline := checkPolish(draft, draft+"\nThis is our final offer.", c, slots, 0)
	if redline.Accepted {
		t.Fatalf("introducing a red-line word must be rejected: %+v", redline)
	}
}

func TestCutEchoedSections(t *testing.T) {
	in := "Dear Ravi,\nPrice is USD 150/set.\n\nBest regards\n\n【必须原样保留】\n- USD 150/set"
	if got := cutEchoedSections(in); got != "Dear Ravi,\nPrice is USD 150/set.\n\nBest regards" {
		t.Fatalf("got %q", got)
	}
}

func TestRenderArgs(t *testing.T) {
	got := renderArgs(map[string]string{"q": "{{message}} / {{slot:型号}}", "c": "{{conversation_id}}"},
		toolEnv{Message: "hello", ConversationID: 7, Slots: map[string]string{"型号": "X-1"}})
	if got["q"] != "hello / X-1" || got["c"] != "7" {
		t.Fatalf("got %v", got)
	}
}

func TestParseDraftOut(t *testing.T) {
	o := parseDraftOut(`{"draft":"Hi Tom,\nOK.","kb_sources":["K3"],"slots_used":["MOQ"]}`)
	if o.Draft != "Hi Tom,\nOK." || o.KBSources[0] != "K3" {
		t.Fatalf("got %+v", o)
	}
	if o := parseDraftOut("Hi Tom, plain text"); o.Draft != "Hi Tom, plain text" {
		t.Fatalf("plain text fallback: %+v", o)
	}
}

func TestPendingCustomer(t *testing.T) {
	now := time.Now()
	msgs := []store.Message{
		{ID: 1, Sender: "customer", Content: "a", Status: "sent", CreatedAt: now},
		{ID: 2, Sender: "agent", Content: "b", Status: "sent", CreatedAt: now},
		{ID: 3, Sender: "ai_draft", Content: "draft", Status: "draft", CreatedAt: now},
		{ID: 4, Sender: "customer", Content: "c", Status: "sent", CreatedAt: now},
		{ID: 5, Sender: "customer", Content: "d", Status: "sent", CreatedAt: now},
	}
	p, ctx, last := pendingCustomer(msgs)
	if p != "c\n\nd" || *last != 5 || !strings.Contains(ctx, "Us: b") {
		t.Fatalf("pending %q ctx %q last %v", p, ctx, last)
	}
}
