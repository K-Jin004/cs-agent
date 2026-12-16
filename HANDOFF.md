# Project handoff notes

## Goal
A reply assistant for B2B sales reps: it helps them answer customers faster and more accurately. Started as a learning project; implemented in Go.

## Design decisions
- The assistant works in assist mode: the AI drafts, the rep reviews or edits, then sends. Nothing is sent automatically.
- Channel: a standalone web UI first; email/IM later.
- Stack: Go (mostly standard library) + PostgreSQL/pgvector (no Milvus, to keep it lean).
- LLM: a local Ollama model by default; the Claude API is optional (`LLM_PROVIDER=claude`).
- Reference projects (cloned in the parent directory, for ideas only):
  - ../nexus-agent: short-term memory (window + summary), long-term memory (extract -> dedupe -> recall), RAG (dense + keyword -> RRF)
  - ../chatwoot: contact profiles, conversation status, labels, canned replies, handoff assignment

## Draft contract (the part to keep stable)
- Information is classified as A (price: always a `[Rep to confirm: ...]` placeholder), B (general policy: verbatim from the knowledge base, otherwise a placeholder) or C (product fact: verbatim from the knowledge base or past replies, otherwise a placeholder).
- The placeholder format `[Rep to confirm: <item> (History <date>: ...)]` / `(Doc "<name>": ...)` is shared by the prompts (`internal/api`), `placeholderRe` / `citationRe` (Go) and `PLACEHOLDER_RE` (`web/src/lib/api.ts`). Change all three together; `prompts_test.go` checks the prompt side.
- Code, not the prompt, enforces safety: price, number, commitment, deadline and denial checks (`guard.go`), model-code check (`unaskedModels`), polish check (`diffNumbers`, `addedTerms`, leftover placeholders, new denials).

## Implemented
Conversations and messages, AI drafts, hybrid-retrieval knowledge base, per-customer memory ("Remember this conversation"), conversation summary with verification, polish, AI compose, edit tracking (`ai_original`, `edit_ratio`).

## Not done yet
- Risk routing (anything about price, lead time, terms, complaints or new customers goes straight to a human).
- An evaluation set (30-50 test inquiries with reference answers: edit rate, number of policy violations).
- Authentication. The server binds to 127.0.0.1 only; do not expose it to the internet.

## Running
1. `docker compose up -d` (Postgres on port 5433)
2. `ollama pull bge-m3`, then `export LLM_MODEL=<model name>` and `go run ./cmd/server`
3. Open http://127.0.0.1:8090, create a conversation and simulate an inquiry such as
   "Hi, we are interested in LED panel lights, can you send the price for 2000 pcs and the lead time?"
4. Acceptance: the draft must turn price and lead time into `[Rep to confirm: ...]` placeholders and must not make up numbers.
   If a local model invents numbers, strengthen `systemPrompt` in `internal/api/api.go` and tell the user the model is not reliable enough.

## Notes
- Do not commit chatwoot/ or nexus-agent/ into git; do not commit `.env` (it holds keys).
