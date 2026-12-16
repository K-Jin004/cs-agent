// seed writes sample data: knowledge-base documents + sample conversations already sent (saved as memories). It does not call the chat model, only the embedding model.
//
//	go run ./cmd/seed                         # defaults to seed/general-cs.json
//	go run ./cmd/seed -file seed/other.json
//
// Running it again is safe: a document with the same title, or a sample conversation for a customer with the same email, is skipped when it already exists.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"os"
	"strings"
	"time"

	"cs-agent/internal/api"
	"cs-agent/internal/llm"
	"cs-agent/internal/store"
)

type seedFile struct {
	KBDocuments []struct {
		Title   string `json:"title"`
		Source  string `json:"source"`
		Content string `json:"content"`
	} `json:"kb_documents"`
	Conversations []struct {
		Name     string      `json:"name"`
		Email    string      `json:"email"`
		Language string      `json:"language"`
		Messages [][2]string `json:"messages"` // [sender, content]
	} `json:"conversations"`
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func main() {
	path := flag.String("file", "seed/general-cs.json", "seed file")
	flag.Parse()
	raw, err := os.ReadFile(*path)
	if err != nil {
		log.Fatal(err)
	}
	var sf seedFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		log.Fatalf("%s: %v", *path, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	st, err := store.New(ctx, env("DATABASE_URL", "postgres://cs:cs@localhost:5433/cs?sslmode=disable"))
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer st.Close()
	emb := llm.NewOllamaEmbedder(env("OLLAMA_URL", "http://127.0.0.1:11434"), env("EMBED_MODEL", "bge-m3"))
	srv := api.New(st, llm.NewOllama("", ""), emb) // no chat model needed

	docs, err := st.ListKBDocuments(ctx)
	if err != nil {
		log.Fatal(err)
	}
	haveDoc := map[string]bool{}
	for _, d := range docs {
		haveDoc[d.Title] = true
	}
	for _, d := range sf.KBDocuments {
		if haveDoc[d.Title] {
			log.Printf("skip KB document %q (already exists)", d.Title)
			continue
		}
		doc, err := srv.AddKBDocument(ctx, d.Title, d.Source, d.Content)
		if err != nil {
			log.Fatalf("KB document %q: %v", d.Title, err)
		}
		log.Printf("added KB document %q (%d chunks)", doc.Title, doc.Chunks)
	}

	existing, err := st.ListConversations(ctx)
	if err != nil {
		log.Fatal(err)
	}
	haveConv := map[string]bool{}
	for _, c := range existing {
		haveConv[strings.ToLower(c.ContactName)] = true
	}
	for _, c := range sf.Conversations {
		if haveConv[strings.ToLower(c.Name)] {
			log.Printf("skip conversation with %s (already exists)", c.Name)
			continue
		}
		var msgs []api.SeedMessage
		for _, m := range c.Messages {
			msgs = append(msgs, api.SeedMessage{Sender: m[0], Content: m[1]})
		}
		id, saved, err := srv.SeedConversation(ctx, c.Name, c.Email, c.Language, msgs)
		if err != nil {
			log.Fatalf("conversation with %s: %v", c.Name, err)
		}
		log.Printf("added conversation #%d with %s (%d messages, %d memories)", id, c.Name, len(msgs), saved)
	}
}
