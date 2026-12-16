package api

import (
	"context"
	"errors"
	"fmt"
)

// SeedMessage is one message of a sample conversation. Sender must be customer or agent (a reply the salesperson has already sent).
type SeedMessage struct {
	Sender  string
	Content string
}

// SeedConversation writes a sample conversation (no LLM call) and switches on "Remember this conversation" so the salesperson's replies are saved as memories.
// It returns the conversation id and the number of newly saved memories. Only used by cmd/seed.
func (s *Server) SeedConversation(ctx context.Context, name, email, lang string, msgs []SeedMessage) (int64, int, error) {
	if s.embed == nil || !s.embed.Enabled() {
		return 0, 0, errors.New("embedding model not configured (EMBED_MODEL)")
	}
	conv, err := s.store.CreateConversation(ctx, name, email, lang)
	if err != nil {
		return 0, 0, err
	}
	for _, m := range msgs {
		if m.Sender != "customer" && m.Sender != "agent" {
			return conv.ID, 0, fmt.Errorf("conversation %q: unknown sender %q", name, m.Sender)
		}
		if _, err := s.store.AddMessage(ctx, conv.ID, m.Sender, m.Content, "sent"); err != nil {
			return conv.ID, 0, err
		}
	}
	if err := s.store.SetRemember(ctx, conv.ID, true); err != nil {
		return conv.ID, 0, err
	}
	all, err := s.store.ListMessages(ctx, conv.ID)
	if err != nil {
		return conv.ID, 0, err
	}
	saved := 0
	for _, m := range all {
		if m.Sender != "agent" {
			continue
		}
		ok, err := s.remember(ctx, conv.ID, m.ID)
		if err != nil {
			return conv.ID, saved, err
		}
		if ok {
			saved++
		}
	}
	return conv.ID, saved, nil
}
