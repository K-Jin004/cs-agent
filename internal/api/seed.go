package api

import (
	"context"
	"errors"
	"fmt"
)

// SeedMessage 示例对话里的一条消息。Sender 只能是 customer 或 agent（业务员已发出的回复）。
type SeedMessage struct {
	Sender  string
	Content string
}

// SeedConversation 写入一段示例对话（不调用 LLM），并打开"记住这次对话"把业务员的回复存成记忆。
// 返回会话 id 和新存的记忆条数。只供 cmd/seed 使用。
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
