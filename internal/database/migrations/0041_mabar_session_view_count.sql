-- Count how many times an open play session page is opened.
ALTER TABLE mabar_sessions
    ADD COLUMN IF NOT EXISTS view_count BIGINT NOT NULL DEFAULT 0;