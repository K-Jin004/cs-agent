-- 策略卡（v0.2）：启动时从 data/strategy-cards.jsonl 导入。raw 原样保存 v0.1 的那一行，card 是迁移后的结构。
-- 卡片内容含商业信息，只存在本地数据库和 data/ 里，不进 git。
CREATE TABLE IF NOT EXISTS strategy_cards (
  id TEXT PRIMARY KEY,
  schema_version TEXT NOT NULL,
  card JSONB NOT NULL,
  raw JSONB NOT NULL,
  source_file TEXT NOT NULL DEFAULT '',
  loaded_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- 一次回复流水线：匹配的卡、工具结果、槽位、草稿、润色稿、终稿、各步耗时。终稿与草稿的差异以后用于学习，现在只存下来。
CREATE TABLE IF NOT EXISTS reply_runs (
  id BIGSERIAL PRIMARY KEY,
  conversation_id BIGINT NOT NULL REFERENCES conversations(id),
  customer_message_id BIGINT REFERENCES messages(id),
  status TEXT NOT NULL CHECK (status IN ('needs_input','drafted','no_card','sent','discarded')),
  card_id TEXT,
  match JSONB NOT NULL DEFAULT '{}',
  tool_results JSONB NOT NULL DEFAULT '[]',
  slots JSONB NOT NULL DEFAULT '{}',
  draft TEXT NOT NULL DEFAULT '',
  draft_meta JSONB NOT NULL DEFAULT '{}',
  polished TEXT NOT NULL DEFAULT '',
  polish_meta JSONB NOT NULL DEFAULT '{}',
  final TEXT NOT NULL DEFAULT '',
  sent_message_id BIGINT REFERENCES messages(id),
  timings JSONB NOT NULL DEFAULT '{}',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_reply_runs_conv ON reply_runs(conversation_id, id)
