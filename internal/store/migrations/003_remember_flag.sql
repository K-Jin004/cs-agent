-- Each conversation can opt in to "Remember this conversation": only when it is on are the salesperson's replies saved as that customer's memories. Off by default.
ALTER TABLE conversations ADD COLUMN IF NOT EXISTS remember BOOLEAN NOT NULL DEFAULT false
