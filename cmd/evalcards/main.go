// evalcards 用小评测集测策略卡匹配准确率：go run ./cmd/evalcards
// 评测集和卡片都在 data/（含真实客户消息，不进 git）。
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"cs-agent/internal/cards"
	"cs-agent/internal/llm"
)

type item struct {
	ID       string   `json:"id"`
	Message  string   `json:"message"`
	Expected []string `json:"expected"`
}

func main() {
	cardsPath := flag.String("cards", "data/strategy-cards.jsonl", "strategy cards file")
	evalPath := flag.String("eval", "data/eval/card-match.jsonl", "eval set")
	model := flag.String("model", envOr("LLM_MODEL", "qwen3:4b-instruct-2507-q4_K_M"), "Ollama chat model")
	minSim := flag.Float64("min-sim", cards.DefaultMinSim, "similarity threshold")
	minConf := flag.Float64("min-conf", cards.DefaultMinConf, "LLM confidence threshold")
	topK := flag.Int("k", cards.DefaultTopK, "candidates passed to the LLM")
	flag.Parse()

	ctx := context.Background()
	list, err := cards.LoadFile(*cardsPath, "")
	if err != nil {
		log.Fatal(err)
	}
	var cs []cards.Card
	for _, l := range list {
		cs = append(cs, l.Card)
	}
	base := envOr("OLLAMA_URL", "http://127.0.0.1:11434")
	m, err := cards.NewMatcher(ctx, llm.NewOllamaEmbedder(base, envOr("EMBED_MODEL", "bge-m3")), llm.NewOllama(base, *model), cs)
	if err != nil {
		log.Fatal(err)
	}
	m.MinSim, m.MinConf, m.TopK = *minSim, *minConf, *topK

	f, err := os.Open(*evalPath)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	var n, top1, inTopK int
	var llmMs int64
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	fmt.Printf("model=%s k=%d min_sim=%.2f min_conf=%.2f\n\n", *model, *topK, *minSim, *minConf)
	for sc.Scan() {
		var it item
		if json.Unmarshal(sc.Bytes(), &it) != nil {
			continue
		}
		n++
		t0 := time.Now()
		r, err := m.Match(ctx, it.Message, "")
		if err != nil {
			log.Fatal(err)
		}
		llmMs += r.LLMMillis
		pred := "none"
		if r.Matched {
			pred = r.CardID
		}
		exp := map[string]bool{}
		for _, e := range it.Expected {
			exp[e] = true
		}
		ok := exp[pred]
		if ok {
			top1++
		}
		var cand []string
		hit := exp["none"]
		for _, c := range r.Candidates {
			cand = append(cand, fmt.Sprintf("%s %.2f", c.CardID, c.Score))
			hit = hit || exp[c.CardID]
		}
		if hit {
			inTopK++
		}
		mark := "✗"
		if ok {
			mark = "✓"
		}
		fmt.Printf("%s %-6s expected=%-22s predicted=%-5s conf=%.2f  top-k=[%s]  %dms\n   reason: %s\n",
			mark, it.ID, strings.Join(it.Expected, ","), pred, r.Confidence, strings.Join(cand, ", "), time.Since(t0).Milliseconds(), r.Reason)
	}
	fmt.Printf("\ntop-1 accuracy: %d/%d = %.0f%%\nexpected card in top-%d candidates: %d/%d\naverage LLM confirm time: %dms\n",
		top1, n, 100*float64(top1)/float64(n), *topK, inTopK, n, llmMs/int64(max(n, 1)))
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
