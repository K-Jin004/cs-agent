-- Conversation memory: each time the salesperson sends a reply, "the customer message + the reply actually sent" is saved as one memory.
-- Only content the salesperson reviewed and sent is stored (AI drafts are not), and the source messages are recorded for checking.
CREATE TABLE IF NOT EXISTS memories (
  id BIGSERIAL PRIMARY KEY,
  contact_id BIGINT NOT NULL REFERENCES contacts(id),
  conversation_id BIGINT NOT NULL REFERENCES conversations(id),
  reply_message_id BIGINT NOT NULL UNIQUE REFERENCES messages(id),
  source_message_ids BIGINT[] NOT NULL,
  content TEXT NOT NULL,
  embedding vector(1024) NOT NULL, -- bge-m3
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- Retrieval always filters by customer first, and one customer has few memories, so an exact scan is enough; no HNSW index for now.
CREATE INDEX IF NOT EXISTS idx_memories_contact ON memories(contact_id);
CREATE INDEX IF NOT EXISTS idx_contacts_email ON contacts(lower(email));
CREATE INDEX IF NOT EXISTS idx_contacts_name ON contacts(lower(name))
