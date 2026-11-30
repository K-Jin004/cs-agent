package api

import (
	"strings"
	"testing"
)

func TestParseSummary(t *testing.T) {
	out, err := parseSummary("```json\n{\"overview\":\"Buying panels\",\"known\":[\"Quantity: 500 pcs (customer, 2026-11-20)\"]}\n```")
	if err != nil || out.Overview != "Buying panels" || len(out.Known) != 1 {
		t.Fatalf("got %+v, %v", out, err)
	}
	if _, err := parseSummary("sorry, no"); err == nil {
		t.Fatal("want error for non-JSON")
	}
	if _, err := parseSummary(`{"overview":"","known":[]}`); err == nil {
		t.Fatal("want error for empty summary")
	}
}

func TestVerifySummary(t *testing.T) {
	src := "Customer: we need 500 pcs of DL-6060, IP65.\nUs: USD 8.5/pc, lead time 25 days."
	s := verifySummary(&rawSummary{
		Known:  []string{"- Quantity: 500 pcs (customer, 2026-11-20)", "Quantity: 500 pcs (customer, 2026-11-20)", " "},
		WeTold: []string{"Quoted USD 8.5/pc (us, 2026-11-21)", "Lead time 30 days (us, 2026-11-21)"},
	}, src, "we need 500 pcs of DL-6060, IP65.")
	if len(s.Known) != 1 || s.Known[0].Unverified || strings.HasPrefix(s.Known[0].Text, "-") {
		t.Fatalf("known: %+v", s.Known)
	}
	if s.WeTold[0].Unverified || !s.WeTold[1].Unverified {
		t.Fatalf("we_told: %+v", s.WeTold)
	}
	if s.Open == nil || s.Customer == nil {
		t.Fatal("empty sections must be [] not null")
	}
}

func TestVerifySummaryFilters(t *testing.T) {
	s := verifySummary(&rawSummary{
		Needs: []string{"Product: 1200x300 panels", "Quantity: Not specified", "Target price: unknown (customer, 2026-11-22)", "Time requirement: N/A"},
		Known: []string{"Wants a lower price (customer, 2026-11-22)", "Price: 800 RMB (us, 2026-11-22)"},
	}, "1200x300 800 RMB", "1200x300")
	if len(s.Needs) != 1 {
		t.Fatalf("needs: %+v", s.Needs)
	}
	if len(s.Known) != 1 || len(s.WeTold) != 1 || s.WeTold[0].Text != "Price: 800 RMB (us, 2026-11-22)" {
		t.Fatalf("known %+v we_told %+v", s.Known, s.WeTold)
	}
}

func TestVerifySummaryKnownAttribution(t *testing.T) {
	s := verifySummary(&rawSummary{
		Known: []string{"Beam angle: 120 degrees (customer, 2026-11-21)", "how much is it? (customer, 2026-11-22)", "Quantity: 300 pcs (customer, 2026-11-21)"},
	}, "Customer: we need 300 pcs\nUs: beam angle is 120 degrees", "we need 300 pcs")
	if len(s.Known) != 1 || s.Known[0].Text != "Quantity: 300 pcs (customer, 2026-11-21)" {
		t.Fatalf("known: %+v", s.Known)
	}
	if len(s.WeTold) != 1 || s.WeTold[0].Text != "Beam angle: 120 degrees (us, 2026-11-21)" {
		t.Fatalf("we_told: %+v", s.WeTold)
	}
}

func TestDedupeKey(t *testing.T) {
	if dedupeKey("Beam angle is 120 degrees (us, 2026-11-21)") != dedupeKey("Beam angle: 120 degrees (us, 2026-11-21)") {
		t.Fatal("should be duplicates")
	}
	if dedupeKey("USD 8.5/pc") == dedupeKey("USD 9.5/pc") {
		t.Fatal("different prices must not collide")
	}
}
