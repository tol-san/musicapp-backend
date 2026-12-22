-- +goose NO TRANSACTION
-- +goose Up


CREATE TABLE users (
  id                BIGINT AUTO_INCREMENT PRIMARY KEY,
  email             VARCHAR(320) COLLATE utf8mb4_0900_as_ci UNIQUE NOT NULL,
  display_name      TEXT,
  email_verified_at DATETIME(6),
  last_login_at     DATETIME(6),
  created_at        DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6)
);

CREATE TABLE auth_identities (
  id               BIGINT AUTO_INCREMENT PRIMARY KEY,
  user_id          BIGINT NOT NULL,
  provider         VARCHAR(64) NOT NULL CHECK (provider IN ('email', 'google', 'apple')),
  provider_user_id VARCHAR(400) NOT NULL,
  created_at       DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  UNIQUE (provider, provider_user_id),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX idx_identities_user ON auth_identities(user_id);

CREATE TABLE login_tokens (
  id          BIGINT AUTO_INCREMENT PRIMARY KEY,
  email       VARCHAR(320) COLLATE utf8mb4_0900_as_ci NOT NULL,
  token_hash  VARCHAR(128) NOT NULL,
  expires_at  DATETIME(6) NOT NULL,
  consumed_at DATETIME(6),
  attempts    INT NOT NULL DEFAULT 0,
  created_at  DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6)
);
CREATE INDEX idx_login_tokens_email   ON login_tokens(email, created_at DESC);
CREATE INDEX idx_login_tokens_expires ON login_tokens(expires_at);

CREATE TABLE sessions (
  id         BIGINT AUTO_INCREMENT PRIMARY KEY,
  user_id    BIGINT NOT NULL,
  token_hash VARCHAR(128) NOT NULL UNIQUE,
  user_agent TEXT,
  ip         VARCHAR(64),
  expires_at DATETIME(6) NOT NULL,
  revoked_at DATETIME(6),
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX idx_sessions_user    ON sessions(user_id);
CREATE INDEX idx_sessions_expires ON sessions(expires_at);

CREATE TABLE artists (
  id         BIGINT AUTO_INCREMENT PRIMARY KEY,
  name       TEXT NOT NULL,
  bio        TEXT,
  image_url  TEXT,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6)
);

CREATE TABLE albums (
  id           BIGINT AUTO_INCREMENT PRIMARY KEY,
  artist_id    BIGINT NOT NULL,
  title        TEXT NOT NULL,
  cover_url    TEXT,
  release_date DATE,
  created_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at   DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  FOREIGN KEY (artist_id) REFERENCES artists(id)
);
CREATE INDEX idx_albums_artist ON albums(artist_id);

CREATE TABLE tracks (
  id               BIGINT AUTO_INCREMENT PRIMARY KEY,
  album_id         BIGINT,
  title            TEXT NOT NULL,
  duration_sec     INT CHECK (duration_sec > 0),
  track_number     INT,
  status           VARCHAR(64) NOT NULL DEFAULT 'uploaded'
                   CHECK (status IN ('uploaded', 'processing', 'ready', 'failed')),
  original_key     VARBINARY(1024) NOT NULL,
  hls_manifest_key TEXT,
  created_at       DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at       DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),

  CONSTRAINT chk_ready_playable CHECK (
    status <> 'ready' OR (hls_manifest_key IS NOT NULL AND duration_sec IS NOT NULL)
  ),
  FOREIGN KEY (album_id) REFERENCES albums(id)
);
CREATE INDEX idx_tracks_album  ON tracks(album_id);
CREATE INDEX idx_tracks_status ON tracks(status);

CREATE TABLE track_artists (
  track_id  BIGINT NOT NULL,
  artist_id BIGINT NOT NULL,
  role      VARCHAR(64) NOT NULL DEFAULT 'main' CHECK (role IN ('main', 'featured')),
  PRIMARY KEY (track_id, artist_id),
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE,
  FOREIGN KEY (artist_id) REFERENCES artists(id)
);
CREATE INDEX idx_track_artists_artist ON track_artists(artist_id);

CREATE TABLE playlists (
  id         BIGINT AUTO_INCREMENT PRIMARY KEY,
  user_id    BIGINT NOT NULL,
  name       TEXT NOT NULL,
  is_public  BOOLEAN NOT NULL DEFAULT false,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX idx_playlists_user ON playlists(user_id);

CREATE TABLE playlist_tracks (
  playlist_id BIGINT NOT NULL,
  track_id    BIGINT NOT NULL,
  position    INT NOT NULL CHECK (position >= 0),
  added_at    DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (playlist_id, track_id),
  CONSTRAINT uq_playlist_position
    UNIQUE (playlist_id, position),
  FOREIGN KEY (playlist_id) REFERENCES playlists(id) ON DELETE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE
);
CREATE INDEX idx_playlist_tracks_track ON playlist_tracks(track_id);

CREATE TABLE plays (
  id               BIGINT AUTO_INCREMENT PRIMARY KEY,
  user_id          BIGINT NOT NULL,
  track_id         BIGINT NOT NULL,
  played_at        DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  seconds_listened INT CHECK (seconds_listened >= 0),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks(id)
);
CREATE INDEX idx_plays_user_time ON plays(user_id, played_at DESC);
CREATE INDEX idx_plays_track     ON plays(track_id, played_at DESC);

CREATE TABLE track_stats_daily (
  track_id  BIGINT NOT NULL,
  day       DATE   NOT NULL,
  plays     INT    NOT NULL DEFAULT 0,
  listeners INT    NOT NULL DEFAULT 0,
  PRIMARY KEY (track_id, day),
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE
);
CREATE INDEX idx_track_stats_day ON track_stats_daily(day, plays DESC);

CREATE UNIQUE INDEX uq_tracks_original_key ON tracks(original_key);

ALTER TABLE login_tokens ADD COLUMN signup BOOLEAN NOT NULL DEFAULT false,
  ADD COLUMN signup_grant VARCHAR(128) UNIQUE;
ALTER TABLE users ADD COLUMN password_hash TEXT,
  ADD COLUMN news_opt_in BOOLEAN NOT NULL DEFAULT false,
  ADD COLUMN sharing_opt_in BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE users ADD COLUMN login_attempts integer NOT NULL DEFAULT 0,
  ADD COLUMN login_window DATETIME(6);
ALTER TABLE login_tokens ADD COLUMN password_reset boolean NOT NULL DEFAULT false;

ALTER TABLE login_tokens ADD COLUMN reset_grant VARCHAR(128) UNIQUE;

ALTER TABLE artists ADD COLUMN owner_id bigint UNIQUE,
  ADD COLUMN username VARCHAR(32) UNIQUE CHECK (username REGEXP '^[a-z0-9_]{3,32}$'),
  ADD FOREIGN KEY (owner_id) REFERENCES users(id);

ALTER TABLE tracks ADD COLUMN owner_id bigint,
  ADD COLUMN description TEXT NOT NULL DEFAULT (''),
  ADD COLUMN visibility VARCHAR(64) NOT NULL DEFAULT 'private' CHECK (visibility IN ('private','public')),
  ADD COLUMN published_at DATETIME(6),
  ADD COLUMN rights_confirmed_at DATETIME(6),
  ADD COLUMN removed_at DATETIME(6),
  ADD FOREIGN KEY (owner_id) REFERENCES users(id);

CREATE INDEX tracks_owner ON tracks(owner_id,id DESC);

CREATE TABLE uploads (
  id VARCHAR(191) PRIMARY KEY,
  user_id bigint NOT NULL,
  object_key VARBINARY(1024) NOT NULL UNIQUE,
  content_type TEXT NOT NULL,
  size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 1 AND 209715200),
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  expires_at DATETIME(6) NOT NULL,
  track_id bigint UNIQUE,
  cleaned_at DATETIME(6),
  FOREIGN KEY (user_id) REFERENCES users(id),
  FOREIGN KEY (track_id) REFERENCES tracks(id)
);
CREATE INDEX uploads_user ON uploads(user_id,created_at DESC);
CREATE INDEX uploads_expiry ON uploads(expires_at);

CREATE INDEX plays_dedupe ON plays(user_id,track_id,played_at DESC);
CREATE INDEX plays_recent ON plays(played_at DESC,track_id);
CREATE TABLE reports (
 id BIGINT AUTO_INCREMENT PRIMARY KEY,
 reporter_id bigint NOT NULL,
 track_id bigint NOT NULL,
 reason TEXT NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 1000),
 created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
 UNIQUE(reporter_id,track_id),
  FOREIGN KEY (reporter_id) REFERENCES users(id),
  FOREIGN KEY (track_id) REFERENCES tracks(id)
);

CREATE TABLE liked_tracks (
  user_id bigint NOT NULL,
  track_id bigint NOT NULL,
  liked_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (user_id, track_id),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE
);
CREATE INDEX liked_tracks_recent ON liked_tracks(user_id, liked_at DESC, track_id DESC);
CREATE INDEX liked_tracks_track ON liked_tracks(track_id);

CREATE TABLE artist_follows (
  user_id bigint NOT NULL,
  artist_id bigint NOT NULL,
  followed_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (user_id,artist_id),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
  FOREIGN KEY (artist_id) REFERENCES artists(id) ON DELETE CASCADE
);
CREATE INDEX artist_follows_recent ON artist_follows(user_id,followed_at DESC,artist_id DESC);
CREATE INDEX artist_follows_artist ON artist_follows(artist_id);
CREATE INDEX tracks_new_releases ON tracks(published_at DESC,id DESC);

ALTER TABLE tracks
  ADD COLUMN cover_url TEXT CHECK (trim(cover_url) <> ''),
  ADD COLUMN release_date date,
  ADD COLUMN language_code VARCHAR(64) CHECK (language_code REGEXP '^[a-z]{2,3}$'),
  ADD COLUMN country_code VARCHAR(64) CHECK (country_code REGEXP '^[A-Z]{2}$'),
  ADD COLUMN is_explicit boolean;

CREATE TABLE genres (
  id BIGINT AUTO_INCREMENT PRIMARY KEY,
  name VARCHAR(320) COLLATE utf8mb4_0900_as_ci NOT NULL UNIQUE CHECK (char_length(trim(name)) BETWEEN 1 AND 80)
);
CREATE TABLE moods (
  id BIGINT AUTO_INCREMENT PRIMARY KEY,
  name VARCHAR(320) COLLATE utf8mb4_0900_as_ci NOT NULL UNIQUE CHECK (char_length(trim(name)) BETWEEN 1 AND 80)
);
CREATE TABLE track_genres (
  track_id bigint NOT NULL,
  genre_id bigint NOT NULL,
  PRIMARY KEY (track_id, genre_id),
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE,
  FOREIGN KEY (genre_id) REFERENCES genres(id) ON DELETE CASCADE
);
CREATE INDEX track_genres_by_genre ON track_genres(genre_id, track_id);
CREATE TABLE track_moods (
  track_id bigint NOT NULL,
  mood_id bigint NOT NULL,
  PRIMARY KEY (track_id, mood_id),
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE,
  FOREIGN KEY (mood_id) REFERENCES moods(id) ON DELETE CASCADE
);
CREATE INDEX track_moods_by_mood ON track_moods(mood_id, track_id);

INSERT INTO genres(name) VALUES ('Pop'), ('Hip-Hop'), ('R&B'), ('Rock'), ('Electronic'),
  ('Acoustic'), ('Indie'), ('Jazz'), ('Classical'), ('K-Pop'), ('Khmer Pop');
INSERT INTO moods(name) VALUES ('Chill'), ('Focus'), ('Driving'), ('Party'),
  ('Workout'), ('Romantic'), ('Happy'), ('Sad'), ('Sleep');

CREATE TABLE track_lyrics (
  track_id bigint PRIMARY KEY,
  lyrics MEDIUMTEXT NOT NULL CHECK (trim(lyrics) <> ''),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE
);

CREATE TABLE featured_playlists (
  playlist_id bigint PRIMARY KEY,
  position integer NOT NULL UNIQUE CHECK (position >= 0),
  FOREIGN KEY (playlist_id) REFERENCES playlists(id) ON DELETE CASCADE
);

CREATE TABLE playback_state (
  user_id bigint PRIMARY KEY,
  track_id bigint NOT NULL,
  position_ms bigint NOT NULL DEFAULT 0 CHECK (position_ms >= 0),
  shuffle_enabled boolean NOT NULL DEFAULT false,
  repeat_mode VARCHAR(64) NOT NULL DEFAULT 'off' CHECK (repeat_mode IN ('off','one','all')),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE
);
CREATE INDEX playback_state_track ON playback_state(track_id);

CREATE TABLE listening_sessions (
  user_id bigint NOT NULL,
  session_id CHAR(36) NOT NULL,
  started_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  ended_at DATETIME(6), CHECK (ended_at >= started_at),

  country_code VARCHAR(64) CHECK (country_code REGEXP '^[A-Z]{2}$'),
  PRIMARY KEY (user_id, session_id),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX listening_sessions_recent ON listening_sessions(user_id, started_at DESC);

CREATE TABLE listening_events (
  user_id bigint NOT NULL,
  event_id CHAR(36) NOT NULL,
  session_id CHAR(36) NOT NULL,
  track_id bigint NOT NULL,
  event_type VARCHAR(64) NOT NULL CHECK (event_type IN
    ('play_started','play_qualified','play_completed','play_skipped','track_replayed','play_paused','play_resumed')),
  source TEXT CHECK (char_length(trim(source)) BETWEEN 1 AND 100),
  position_ms bigint NOT NULL DEFAULT 0 CHECK (position_ms >= 0),
  listened_ms bigint NOT NULL DEFAULT 0 CHECK (listened_ms >= 0),
  occurred_at DATETIME(6) NOT NULL,
  received_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (user_id, event_id),
  FOREIGN KEY (user_id, session_id) REFERENCES listening_sessions(user_id, session_id) ON DELETE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE
);
CREATE INDEX listening_events_session ON listening_events(user_id, session_id, occurred_at);
CREATE INDEX listening_events_recent ON listening_events(user_id, occurred_at DESC);
CREATE INDEX listening_events_track ON listening_events(track_id, occurred_at DESC);

CREATE TABLE search_history (
  id BIGINT AUTO_INCREMENT PRIMARY KEY,
  user_id bigint NOT NULL,
  query TEXT NOT NULL CHECK (char_length(trim(query)) BETWEEN 1 AND 500),
  searched_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX search_history_recent ON search_history(user_id, searched_at DESC, id DESC);

CREATE TABLE user_artist_preferences (
  user_id bigint NOT NULL,
  artist_id bigint NOT NULL,
  score numeric(14,4) NOT NULL,
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  PRIMARY KEY (user_id, artist_id),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
  FOREIGN KEY (artist_id) REFERENCES artists(id) ON DELETE CASCADE
);
CREATE INDEX artist_preferences_rank ON user_artist_preferences(user_id, score DESC, artist_id);
CREATE INDEX artist_preferences_artist ON user_artist_preferences(artist_id);

CREATE TABLE user_genre_preferences (
  user_id bigint NOT NULL,
  genre_id bigint NOT NULL,
  score numeric(14,4) NOT NULL,
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  PRIMARY KEY (user_id, genre_id),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
  FOREIGN KEY (genre_id) REFERENCES genres(id) ON DELETE CASCADE
);
CREATE INDEX genre_preferences_rank ON user_genre_preferences(user_id, score DESC, genre_id);
CREATE INDEX genre_preferences_genre ON user_genre_preferences(genre_id);

CREATE TABLE artist_similarity (
  artist_id bigint NOT NULL,
  similar_artist_id bigint NOT NULL,
  score DOUBLE NOT NULL CHECK (score BETWEEN 0 AND 1),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  PRIMARY KEY (artist_id, similar_artist_id),
  CHECK (artist_id <> similar_artist_id),
  FOREIGN KEY (artist_id) REFERENCES artists(id) ON DELETE CASCADE,
  FOREIGN KEY (similar_artist_id) REFERENCES artists(id) ON DELETE CASCADE
);
CREATE INDEX artist_similarity_rank ON artist_similarity(artist_id, score DESC, similar_artist_id);
CREATE INDEX artist_similarity_target ON artist_similarity(similar_artist_id);

CREATE TABLE generated_mixes (
  id BIGINT AUTO_INCREMENT PRIMARY KEY,
  user_id bigint NOT NULL,
  title TEXT NOT NULL CHECK (trim(title) <> ''),
  cover_url TEXT,
  generated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  expires_at DATETIME(6), CHECK (expires_at > generated_at),
  UNIQUE (user_id, id),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);
CREATE INDEX generated_mixes_recent ON generated_mixes(user_id, generated_at DESC, id DESC);
CREATE TABLE generated_mix_tracks (
  mix_id bigint NOT NULL,
  track_id bigint NOT NULL,
  position integer NOT NULL CHECK (position >= 0),
  PRIMARY KEY (mix_id, track_id),
  UNIQUE (mix_id, position),
  FOREIGN KEY (mix_id) REFERENCES generated_mixes(id) ON DELETE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE
);
CREATE INDEX generated_mix_tracks_track ON generated_mix_tracks(track_id);

CREATE TABLE recommendation_impressions (
  user_id bigint NOT NULL,
  impression_id CHAR(36) NOT NULL DEFAULT (UUID()),
  section VARCHAR(100) NOT NULL CHECK (char_length(trim(section)) BETWEEN 1 AND 100),
  position integer NOT NULL CHECK (position >= 0),
  track_id bigint,
  artist_id bigint,
  album_id bigint,
  playlist_id bigint,
  mix_id bigint,
  shown_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (user_id, impression_id),
  FOREIGN KEY (user_id, mix_id) REFERENCES generated_mixes(user_id, id) ON DELETE CASCADE,
  CHECK (((track_id IS NOT NULL)+( artist_id IS NOT NULL)+( album_id IS NOT NULL)+( playlist_id IS NOT NULL)+( mix_id IS NOT NULL)) = 1),
  FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE,
  FOREIGN KEY (artist_id) REFERENCES artists(id) ON DELETE CASCADE,
  FOREIGN KEY (album_id) REFERENCES albums(id) ON DELETE CASCADE,
  FOREIGN KEY (playlist_id) REFERENCES playlists(id) ON DELETE CASCADE
);
CREATE INDEX impressions_recent ON recommendation_impressions(user_id, shown_at DESC);
CREATE INDEX impressions_section ON recommendation_impressions(section, shown_at DESC);
CREATE INDEX impressions_track ON recommendation_impressions(track_id);
CREATE INDEX impressions_artist ON recommendation_impressions(artist_id);
CREATE INDEX impressions_album ON recommendation_impressions(album_id);
CREATE INDEX impressions_playlist ON recommendation_impressions(playlist_id);
CREATE INDEX impressions_mix ON recommendation_impressions(mix_id);

CREATE TABLE recommendation_feedback (
  user_id bigint NOT NULL,
  impression_id CHAR(36) NOT NULL,
  action VARCHAR(64) NOT NULL CHECK (action IN ('clicked','played','skipped','liked','saved','followed','not_interested')),
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  PRIMARY KEY (user_id, impression_id, action),
  FOREIGN KEY (user_id, impression_id)
    REFERENCES recommendation_impressions(user_id, impression_id) ON DELETE CASCADE
);
CREATE INDEX feedback_recent ON recommendation_feedback(user_id, created_at DESC);

ALTER TABLE plays ADD COLUMN country_code VARCHAR(64) CHECK (country_code REGEXP '^[A-Z]{2}$');
CREATE INDEX plays_market_recent ON plays(country_code, played_at DESC, track_id);

ALTER TABLE uploads
  ADD COLUMN cancelled_at DATETIME(6),
  ADD COLUMN failed_at DATETIME(6),
  ADD COLUMN recovered_at DATETIME(6);
CREATE INDEX uploads_cleaned ON uploads(cleaned_at);

ALTER TABLE tracks ADD COLUMN scheduled_at DATETIME(6),
  ADD CONSTRAINT scheduled_track_ready CHECK (scheduled_at IS NULL OR
    (owner_id IS NOT NULL AND status='ready' AND visibility='private'
     AND removed_at IS NULL AND rights_confirmed_at IS NOT NULL));
CREATE INDEX tracks_due ON tracks(scheduled_at);

CREATE TABLE engagement_history (
  singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton=1),
  started_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6)
);
INSERT INTO engagement_history () VALUES ();
CREATE TABLE engagement_changes (
  artist_id bigint,
  track_id bigint,
  changed_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  delta smallint NOT NULL CHECK (delta IN (-1,1)),
  CHECK (((artist_id IS NOT NULL)+(track_id IS NOT NULL))=1),
  FOREIGN KEY (artist_id) REFERENCES artists(id) ON DELETE CASCADE,
  FOREIGN KEY (track_id) REFERENCES tracks(id) ON DELETE CASCADE
);
CREATE INDEX follow_changes ON engagement_changes(artist_id,changed_at);
CREATE INDEX like_changes ON engagement_changes(track_id,changed_at);


CREATE VIEW published_tracks AS SELECT * FROM tracks WHERE visibility='public' AND published_at IS NOT NULL AND status='ready' AND removed_at IS NULL;
CREATE VIEW public_featured_playlists AS SELECT f.playlist_id,f.position FROM featured_playlists f JOIN playlists p ON p.id=f.playlist_id WHERE p.is_public;
CREATE VIEW discarded_uploads AS SELECT u.id,u.object_key,u.track_id,u.expires_at FROM uploads u LEFT JOIN tracks t ON t.id=u.track_id
 WHERE u.cleaned_at IS NULL AND u.expires_at < NOW(6)-INTERVAL 1 HOUR
 AND (u.track_id IS NULL OR t.removed_at < NOW(6)-INTERVAL 1 HOUR OR (t.removed_at IS NOT NULL AND t.status='failed' AND u.failed_at<=NOW(6)-INTERVAL 24 HOUR));
CREATE TABLE transaction_locks (lock_key VARBINARY(32) PRIMARY KEY);
CREATE TABLE transcode_jobs (track_id BIGINT PRIMARY KEY, attempts INT NOT NULL DEFAULT 0, available_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6), INDEX (available_at), FOREIGN KEY(track_id) REFERENCES tracks(id) ON DELETE CASCADE);
CREATE TRIGGER artist_follows_INSERT AFTER INSERT ON artist_follows FOR EACH ROW INSERT INTO engagement_changes(artist_id,delta) VALUES (NEW.artist_id,1);
CREATE TRIGGER artist_follows_DELETE AFTER DELETE ON artist_follows FOR EACH ROW INSERT INTO engagement_changes(artist_id,delta) VALUES (OLD.artist_id,-1);
CREATE TRIGGER liked_tracks_INSERT AFTER INSERT ON liked_tracks FOR EACH ROW INSERT INTO engagement_changes(track_id,delta) VALUES (NEW.track_id,1);
CREATE TRIGGER liked_tracks_DELETE AFTER DELETE ON liked_tracks FOR EACH ROW INSERT INTO engagement_changes(track_id,delta) VALUES (OLD.track_id,-1);
CREATE TABLE migration_receipt (id INT PRIMARY KEY, imported_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6));
