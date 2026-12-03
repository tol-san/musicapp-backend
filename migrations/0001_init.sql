-- +goose Up
-- =====================================================================
-- Music app: final schema (PostgreSQL 14+)
-- Auth: email code + Google + Apple (passwordless)
-- Media: HLS on Cloudflare R2 + CDN
-- Run once on an empty database. Wrapped in a transaction.
-- Note: the River queue creates its own tables via its own migrations.
-- =====================================================================


CREATE EXTENSION IF NOT EXISTS citext;

-- =====================================================================
-- AUTH
-- =====================================================================

CREATE TABLE users (
  id                BIGSERIAL PRIMARY KEY,
  email             CITEXT UNIQUE NOT NULL,
  display_name      TEXT,                          -- from Google/Apple, or asked later
  email_verified_at TIMESTAMPTZ,
  last_login_at     TIMESTAMPTZ,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE auth_identities (
  id               BIGSERIAL PRIMARY KEY,
  user_id          BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  provider         TEXT NOT NULL CHECK (provider IN ('email', 'google', 'apple')),
  provider_user_id TEXT NOT NULL,                  -- google/apple: OIDC "sub"; email: normalized email
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (provider, provider_user_id)
);
CREATE INDEX idx_identities_user ON auth_identities(user_id);

CREATE TABLE login_tokens (                        -- email method only
  id          BIGSERIAL PRIMARY KEY,
  email       CITEXT NOT NULL,
  token_hash  TEXT NOT NULL,                       -- hash of the code, never the raw code
  expires_at  TIMESTAMPTZ NOT NULL,
  consumed_at TIMESTAMPTZ,
  attempts    INT NOT NULL DEFAULT 0,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_login_tokens_email   ON login_tokens(email, created_at DESC);
CREATE INDEX idx_login_tokens_expires ON login_tokens(expires_at);

CREATE TABLE sessions (
  id         BIGSERIAL PRIMARY KEY,
  user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  token_hash TEXT NOT NULL UNIQUE,
  user_agent TEXT,
  ip         INET,
  expires_at TIMESTAMPTZ NOT NULL,
  revoked_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_sessions_user    ON sessions(user_id);
CREATE INDEX idx_sessions_expires ON sessions(expires_at);

-- =====================================================================
-- CATALOG
-- =====================================================================

CREATE TABLE artists (
  id         BIGSERIAL PRIMARY KEY,
  name       TEXT NOT NULL,
  bio        TEXT,
  image_url  TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE albums (
  id           BIGSERIAL PRIMARY KEY,
  artist_id    BIGINT NOT NULL REFERENCES artists(id),
  title        TEXT NOT NULL,
  cover_url    TEXT,
  release_date DATE,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_albums_artist ON albums(artist_id);

CREATE TABLE tracks (
  id               BIGSERIAL PRIMARY KEY,
  album_id         BIGINT REFERENCES albums(id),   -- NULL = single
  title            TEXT NOT NULL,
  duration_sec     INT CHECK (duration_sec > 0),   -- filled by the transcode job
  track_number     INT,
  status           TEXT NOT NULL DEFAULT 'uploaded'
                   CHECK (status IN ('uploaded', 'processing', 'ready', 'failed')),
  original_key     TEXT NOT NULL,                  -- private R2 bucket: uploaded original
  hls_manifest_key TEXT,                           -- media bucket: hls/{track_id}/master.m3u8
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  -- a track marked ready must be playable
  CONSTRAINT chk_ready_playable CHECK (
    status <> 'ready' OR (hls_manifest_key IS NOT NULL AND duration_sec IS NOT NULL)
  )
);
CREATE INDEX idx_tracks_album  ON tracks(album_id);
CREATE INDEX idx_tracks_status ON tracks(status) WHERE status <> 'ready';  -- find pending/failed jobs

CREATE TABLE track_artists (
  track_id  BIGINT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  artist_id BIGINT NOT NULL REFERENCES artists(id),
  role      TEXT NOT NULL DEFAULT 'main' CHECK (role IN ('main', 'featured')),
  PRIMARY KEY (track_id, artist_id)
);
CREATE INDEX idx_track_artists_artist ON track_artists(artist_id);

-- =====================================================================
-- USER CONTENT
-- =====================================================================

CREATE TABLE playlists (
  id         BIGSERIAL PRIMARY KEY,
  user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       TEXT NOT NULL,
  is_public  BOOLEAN NOT NULL DEFAULT false,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_playlists_user ON playlists(user_id);

CREATE TABLE playlist_tracks (
  playlist_id BIGINT NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
  track_id    BIGINT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  position    INT NOT NULL CHECK (position >= 0),
  added_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (playlist_id, track_id),
  CONSTRAINT uq_playlist_position
    UNIQUE (playlist_id, position) DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX idx_playlist_tracks_track ON playlist_tracks(track_id);

-- =====================================================================
-- PLAY HISTORY & ANALYTICS
-- =====================================================================

CREATE TABLE plays (
  id               BIGSERIAL PRIMARY KEY,
  user_id          BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  track_id         BIGINT NOT NULL REFERENCES tracks(id),
  played_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  seconds_listened INT CHECK (seconds_listened >= 0)
);
CREATE INDEX idx_plays_user_time ON plays(user_id, played_at DESC);
CREATE INDEX idx_plays_track     ON plays(track_id, played_at DESC);

-- Filled nightly by the aggregate_daily job
CREATE TABLE track_stats_daily (
  track_id  BIGINT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  day       DATE   NOT NULL,
  plays     INT    NOT NULL DEFAULT 0,
  listeners INT    NOT NULL DEFAULT 0,
  PRIMARY KEY (track_id, day)
);
CREATE INDEX idx_track_stats_day ON track_stats_daily(day, plays DESC);  -- "top tracks of the day"

-- =====================================================================
-- updated_at trigger
-- =====================================================================

-- +goose StatementBegin
CREATE FUNCTION set_updated_at() RETURNS trigger AS $$
BEGIN
  NEW.updated_at = now();
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd


CREATE TRIGGER trg_artists_updated   BEFORE UPDATE ON artists   FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER trg_albums_updated    BEFORE UPDATE ON albums    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER trg_tracks_updated    BEFORE UPDATE ON tracks    FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE TRIGGER trg_playlists_updated BEFORE UPDATE ON playlists FOR EACH ROW EXECUTE FUNCTION set_updated_at();


-- +goose Down

DROP TRIGGER IF EXISTS trg_playlists_updated ON playlists;
DROP TRIGGER IF EXISTS trg_tracks_updated ON tracks;
DROP TRIGGER IF EXISTS trg_albums_updated ON albums;
DROP TRIGGER IF EXISTS trg_artists_updated ON artists;

DROP FUNCTION IF EXISTS set_updated_at();

DROP TABLE IF EXISTS track_stats_daily;
DROP TABLE IF EXISTS plays;
DROP TABLE IF EXISTS playlist_tracks;
DROP TABLE IF EXISTS playlists;
DROP TABLE IF EXISTS track_artists;
DROP TABLE IF EXISTS tracks;
DROP TABLE IF EXISTS albums;
DROP TABLE IF EXISTS artists;
DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS login_tokens;
DROP TABLE IF EXISTS auth_identities;
DROP TABLE IF EXISTS users;