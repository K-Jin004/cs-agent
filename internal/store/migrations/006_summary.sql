-- 会话摘要：AI 整理的客户信息、需求、已确认事项、未决问题，避免重复问客户。
-- upto_message_id = 摘要覆盖到的最后一条已发送消息；之后的消息用于增量更新。
CREATE TABLE IF NOT EXISTS conversation_summaries (
  conversation_id BIGINT PRIMARY KEY REFERENCES conversations(id),
  content JSONB NOT NULL,
  upto_message_id BIGINT NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
)
