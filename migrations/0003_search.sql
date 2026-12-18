-- +goose Up
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE INDEX idx_tracks_title_trgm  ON tracks  USING gin (title gin_trgm_ops);
CREATE INDEX idx_artists_name_trgm  ON artists USING gin (name  gin_trgm_ops);
CREATE INDEX idx_albums_title_trgm  ON albums  USING gin (title gin_trgm_ops);

-- +goose Down
DROP INDEX IF EXISTS idx_albums_title_trgm;
DROP INDEX IF EXISTS idx_artists_name_trgm;
DROP INDEX IF EXISTS idx_tracks_title_trgm;
