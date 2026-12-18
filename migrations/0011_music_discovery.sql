-- +goose Up
-- Existing uploads can remain unclassified until creators supply metadata.
ALTER TABLE tracks
  ADD COLUMN cover_url text CHECK (btrim(cover_url) <> ''),
  ADD COLUMN release_date date,
  ADD COLUMN language_code text CHECK (language_code ~ '^[a-z]{2,3}$'),
  ADD COLUMN country_code text CHECK (country_code ~ '^[A-Z]{2}$'),
  ADD COLUMN is_explicit boolean;

-- PostgreSQL expands SELECT * at view creation time.
CREATE OR REPLACE VIEW published_tracks AS SELECT * FROM tracks
 WHERE visibility='public' AND published_at IS NOT NULL AND status='ready' AND removed_at IS NULL;

CREATE TABLE genres (
  id bigserial PRIMARY KEY,
  name citext NOT NULL UNIQUE CHECK (length(btrim(name::text)) BETWEEN 1 AND 80)
);
CREATE TABLE moods (
  id bigserial PRIMARY KEY,
  name citext NOT NULL UNIQUE CHECK (length(btrim(name::text)) BETWEEN 1 AND 80)
);
CREATE TABLE track_genres (
  track_id bigint NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  genre_id bigint NOT NULL REFERENCES genres(id) ON DELETE CASCADE,
  PRIMARY KEY (track_id, genre_id)
);
CREATE INDEX track_genres_by_genre ON track_genres(genre_id, track_id);
CREATE TABLE track_moods (
  track_id bigint NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  mood_id bigint NOT NULL REFERENCES moods(id) ON DELETE CASCADE,
  PRIMARY KEY (track_id, mood_id)
);
CREATE INDEX track_moods_by_mood ON track_moods(mood_id, track_id);

INSERT INTO genres(name) VALUES ('Pop'), ('Hip-Hop'), ('R&B'), ('Rock'), ('Electronic'),
  ('Acoustic'), ('Indie'), ('Jazz'), ('Classical'), ('K-Pop'), ('Khmer Pop');
INSERT INTO moods(name) VALUES ('Chill'), ('Focus'), ('Driving'), ('Party'),
  ('Workout'), ('Romantic'), ('Happy'), ('Sad'), ('Sleep');

CREATE TABLE track_lyrics (
  track_id bigint PRIMARY KEY REFERENCES tracks(id) ON DELETE CASCADE,
  lyrics text NOT NULL CHECK (btrim(lyrics) <> ''),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER track_lyrics_updated BEFORE UPDATE ON track_lyrics
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE featured_playlists (
  playlist_id bigint PRIMARY KEY REFERENCES playlists(id) ON DELETE CASCADE,
  position integer NOT NULL UNIQUE CHECK (position >= 0)
);
-- Only expose playlists while their owners keep them public.
CREATE VIEW public_featured_playlists AS
 SELECT f.playlist_id, f.position FROM featured_playlists f
 JOIN playlists p ON p.id=f.playlist_id WHERE p.is_public;

-- +goose Down
DROP VIEW public_featured_playlists;
DROP TABLE featured_playlists, track_lyrics, track_genres, track_moods;
DROP TABLE genres, moods;
DROP VIEW library_tracks;
DROP VIEW published_tracks;
ALTER TABLE tracks DROP COLUMN cover_url, DROP COLUMN release_date,
  DROP COLUMN language_code, DROP COLUMN country_code, DROP COLUMN is_explicit;
CREATE VIEW published_tracks AS SELECT * FROM tracks
 WHERE visibility='public' AND published_at IS NOT NULL AND status='ready' AND removed_at IS NULL;

CREATE VIEW library_tracks AS
SELECT t.id, t.title, t.album_id, t.duration_sec,
       COALESCE((SELECT string_agg(a.name, ', ' ORDER BY ta.role='main' DESC, a.name)
                 FROM track_artists ta JOIN artists a ON a.id=ta.artist_id
                 WHERE ta.track_id=t.id), '') AS artists
FROM published_tracks t;
