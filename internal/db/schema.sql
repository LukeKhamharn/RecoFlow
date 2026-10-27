CREATE TABLE IF NOT EXISTS items (
 id BIGINT PRIMARY KEY,
 category INTEGER NOT NULL CHECK (category BETWEEN 1 AND 20),
 title TEXT NOT NULL,
 quality DOUBLE PRECISION NOT NULL,
 popularity DOUBLE PRECISION NOT NULL DEFAULT 0,
 published_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS items_category_popularity ON items(category,popularity DESC,id);
CREATE INDEX IF NOT EXISTS items_popularity ON items(popularity DESC,id);
CREATE INDEX IF NOT EXISTS items_recent ON items(published_at DESC,id);
CREATE TABLE IF NOT EXISTS profiles (
 user_id TEXT PRIMARY KEY,
 preferences INTEGER[] NOT NULL DEFAULT '{}',
 affinities JSONB NOT NULL DEFAULT '{}',
 dismissed BIGINT[] NOT NULL DEFAULT '{}',
 revision BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS events (
 event_id TEXT PRIMARY KEY,
 user_id TEXT NOT NULL REFERENCES profiles(user_id),
 item_id BIGINT NOT NULL REFERENCES items(id),
 kind TEXT NOT NULL CHECK (kind IN ('view','click','like','dismiss')),
 created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
 processed_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS events_pending ON events(created_at,event_id) WHERE processed_at IS NULL;
