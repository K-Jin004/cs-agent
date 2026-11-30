# cs-agent — Foreign-Trade Customer Service Draft Assistant

A local assistant that drafts email replies for foreign-trade sales reps.

Customer message → stored → AI draft → sales rep reviews / edits → sent.

The core rule: **the AI never invents commercial numbers.** Prices, MOQ, lead time, payment terms, warranty and other commercial terms always appear as placeholders the rep must fill in:

    [需业务员确认：unit price for 2000 pcs (history 2026-09-10: USD 8.5/pc)]

Product facts (wattage, beam angle, certifications, …) found in the knowledge base or past replies are stated directly, word for word.

> Runs locally only. The server binds to `127.0.0.1` and has no login — do not expose it to the internet.

## Running

    cd cs-agent
    docker compose up -d                  # Postgres + pgvector on port 5433
    go mod tidy                           # first run: fetch dependencies
    ollama pull bge-m3                    # embedding model (memory + knowledge base)
    ollama list                           # find your chat model name
    export LLM_MODEL=<model name>         # e.g. qwen3:4b-instruct-2507-q4_K_M
    go run ./cmd/server                   # http://127.0.0.1:8090

To use the Claude API instead of Ollama:

    LLM_PROVIDER=claude ANTHROPIC_API_KEY=sk-ant-... go run ./cmd/server

### Environment variables

| Variable | Default | Notes |
|---|---|---|
| `LLM_PROVIDER` | `ollama` | `ollama` or `claude` |
| `LLM_MODEL` | — (required for Ollama); `claude-sonnet-5-5` for Claude | chat model |
| `EMBED_MODEL` | `bge-m3` | Ollama embedding model (1024-dim) |
| `OLLAMA_URL` | `http://127.0.0.1:11434` | |
| `ANTHROPIC_API_KEY` | — | required when `LLM_PROVIDER=claude` |
| `DATABASE_URL` | `postgres://cs:cs@localhost:5433/cs?sslmode=disable` | |
| `ADDR` | `127.0.0.1:8090` | |

Database migrations in `internal/store/migrations/` run automatically on startup.

### Frontend

The UI is a React + TypeScript + Tailwind app in `web/`. Its production build (`cmd/server/web/dist`) is committed and embedded into the Go binary, so `go run ./cmd/server` works without Node. To change the UI:

    cd web
    npm install
    npm run dev        # http://localhost:5173, proxies /api to the Go server on :8090
    npm run build      # writes cmd/server/web/dist; restart the Go server to embed it

## Quick tour

1. Create a conversation (customer name, email, language).
2. Use **Simulate customer email** at the bottom, e.g.
   *"Hi, we are interested in your LED panel lights. Could you send us the price for 2000 pcs and the lead time?"*
3. The AI draft should turn price and lead time into `[需业务员确认：…]` placeholders rather than making up numbers.
4. Fill in the placeholders, optionally click **Polish filled-in draft**, then **Review & send**.
5. The **Summary** panel on the right sums up what the customer already told you. Click **Summarize conversation** the first time; after that it updates on its own whenever you send a reply.
6. No new customer message? Use **AI write for me**: type an instruction such as `follow up`, `yes`, or a rough draft, and the AI writes the email from the conversation context in your tone.

## Features

**Strategy-card pipeline** — When strategy cards are present in `data/strategy-cards.jsonl`, each customer message goes through:

1. **Match a card.** Vector top-3 over the card triggers (bge-m3), then the LLM confirms one or says none. If similarity is below 0.40 or LLM confidence is below 0.5, there is no match: the generic draft runs, and the rep can pick a card by hand. The panel shows the card, similarity, confidence and reason, and the rep can change the card.
2. **Run the card's tools** in declared order: `kb_search` and `customer_history`. `order_status` and `exchange_rate` are TODO stubs.
3. **Required slots.** Prices, quantities, terms and so on are typed by the rep only; the AI never fills them. Until every slot is filled, the API returns `status: "needs_input"` with the missing list. R2 cards ("AI lists options, rep decides") add a required *decision* slot.
4. **Draft** from the card's instructions and red lines, the slots (as fixed facts), knowledge-base snippets (cited by id; prices masked) and the conversation.
   - Slot values must appear word for word; one retry if they don't.
   - Rule-checkable red lines are flagged; the rest become a manual checklist.
   - Unsourced numbers, dates and price leaks get warnings.
5. **Polish** in the rep's style, using recent sent replies and this customer's history. The polish is discarded, and the draft kept, if it drops a slot value, changes a number, adds a term or denial, or adds a red-line phrase.
6. **The rep edits and confirms send.** Send is a stub: the reply is recorded in the conversation, nothing is emailed. It is refused when the reply crosses a checkable red line, unless the rep overrides.
7. **Storage:** `reply_runs` keeps the card, match, tool results, slots, draft, polished version, final text and per-step LLM timings.

Card data lives only in `data/`, which is gitignored because the cards contain real prices. It is migrated from v0.1 to v0.2 at startup (`internal/cards`). Fields that v0.1 lacks (tools, kb_queries, escalate_when, slot types) get defaults listed in each card's `defaults`.

Slot types and validation come only from `data/strategy-cards.slot-suggestions.jsonl` entries marked `"approved": true`.

`go run ./cmd/evalcards` measures matching accuracy on `data/eval/card-match.jsonl`: 10 real customer messages, with expected cards taken from each card's `evidence`. Result: 8/10 top-1, and the expected card was in the top 3 for 9/10.


**Reply drafts** — Built from the last 20 messages of the conversation plus two references:
1. **History with this customer** — remembered Q&A from this customer's past conversations, so answers stay consistent.
2. **Knowledge base** — company reference material for product facts.

Other customers' memories are *not* used for drafting. The draft states product facts found in the references and leaves every commercial term (price, MOQ, lead time, payment, warranty, …) as a placeholder for the rep to fill in. When past replies and the knowledge base disagree, the draft writes a placeholder listing both versions.

**Memory** — Turn on **Remember this conversation** and every reply the rep sends is stored as a customer-question + reply pair, embedded with bge-m3 into pgvector. Memory is used twice: this customer's memories ground the draft, and *all* memories teach polish how the rep answers similar questions. The Memory page lets you remember past conversations, filter by customer, and delete entries.

**Conversation summary** — The right-hand panel shows an AI summary of the conversation in five sections: *Already told us* (facts the customer gave, so you don't ask again), *Open questions* (who is waiting on what), *What they need*, *What we said* (answers, quotes, promises) and *About the customer*.
- The first run reads the whole conversation (up to 60 messages). After that, updates only merge in new messages. It refreshes automatically after each reply you send; a banner shows when new messages have arrived since the last update.
- With Ollama, the model is forced to output JSON (`format: "json"`). Code then cleans up the result:
  - drops empty filler ("Quantity: not specified") and near-duplicates;
  - moves items the model credited to the customer into *What we said* when they were really ours (tagged "us", or their numbers appear only in our emails);
  - flags items whose numbers appear in no message.
- Drafts and AI compose receive the verified items as a 【对话摘要】 block and are told not to ask for information the customer already gave.

**Knowledge base** — Upload `.txt` / `.md` or paste text. Documents are split heading-aware (800 chars, 100 overlap) and retrieved with hybrid search: dense vectors + Postgres full-text, fused with RRF. Includes a search-test panel.

**Polish** — After the rep fills in the placeholders, polish rewrites the draft so it reads like the rep wrote it. It retrieves the most similar remembered Q&A across *all* customers (top 3) and uses them only as style references: greeting and sign-off habits, sentence length, tone, and how answers are organized. Other customers' prices, percentages and names are masked first. Code rejects a polished version (up to 2 attempts) if any number changed, a placeholder remains, a commercial term not in the rep's draft appears (warranty, free, MOQ, payment, …), or a new denial appears. The UI shows which past answers were used, and one click undoes it.

**AI compose** — Drafts from a rep instruction even without a new customer message. The instruction overrides everything else; short answers like "yes" are treated as the answer. Follow-ups do not repeat the previous email. Tone examples come only from replies the rep substantially edited.

**Safety checks (code, not prompt)** — Small models don't always follow instructions, so drafts are checked deterministically and the rep sees warnings for:
- prices or discounts not from the rep's own instruction or sent messages (internal KB price lists are masked in compose);
- numbers with no source;
- commitments made on the rep's behalf ("price remains valid", "guarantee");
- denials ("we don't have …") not backed by the knowledge base;
- drafts that contradict an affirmative instruction (retried once automatically).

Citation markers, signature placeholders and template tokens are stripped automatically.

**Edit tracking** — On send, the original AI draft and the rep's edit ratio (word-level LCS) are stored for tone examples and future evaluation.

## Code layout

    cmd/server          entry point; embeds the built frontend (web/dist)
    web                 React + TypeScript + Tailwind frontend (Vite)
    internal/store      Postgres access + migration SQL
    internal/llm        Ollama / Claude chat clients, Ollama embeddings (stdlib only)
    internal/api        HTTP API: card pipeline + tools, drafts, compose, summary, memory, knowledge base, polish, safety checks
    internal/cards      strategy cards: v0.1→v0.2 migration, matching, slot gate, red lines, fact checks
    cmd/evalcards       card-matching eval on data/eval
    internal/rag        knowledge base chunking + RRF fusion

## Tests

    go test ./internal/...

## Known limitations

- Strategy cards were written for industrial parts (joysticks, gearboxes), but the sample knowledge base is about LED panels, so card drafts sometimes mention unrelated LED products.
- The first draft attempt almost always rewords a slot value, so a second attempt runs (about +3s).
- Most red lines need human judgment and are only shown as a checklist.

- Chinese keyword search is weak (Postgres `simple` parser); dense retrieval still works.
- Safety checks cover English and Chinese only.
- Only `.txt` / `.md` uploads; no PDF yet.
- The summary overview sentence is not checked and can contain small inferences (e.g. a country guessed from "FOB Shenzhen"). It is shown only to the rep, never given to drafts.
- Non-price terms like warranty in the knowledge base can still be stated directly by AI compose.
