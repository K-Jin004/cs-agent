-- Edit tracking: when a reply is sent, save the AI original and the share the salesperson changed.
-- Uses: 1) only replies the salesperson actually rewrote count as "my tone" examples; 2) later, measuring the edit rate (an evaluation milestone).
-- Old rows are NULL (unknown whether they were edited) and are never used as tone examples.
ALTER TABLE messages ADD COLUMN IF NOT EXISTS ai_original TEXT;
ALTER TABLE messages ADD COLUMN IF NOT EXISTS edit_ratio REAL
