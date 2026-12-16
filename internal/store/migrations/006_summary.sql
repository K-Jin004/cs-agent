-- Conversation summary: the AI-organized customer information, needs, confirmed items and open issues, so the customer is not asked twice.
-- upto_message_id = the last sent message the summary covers; later messages are used for incremental updates.
CREATE TABLE IF NOT EXISTS conversation_summaries (
  conversation_id BIGINT PRIMARY KEY REFERENCES conversations(id),
  content JSONB NOT NULL,
  upto_message_id BIGINT NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
)
