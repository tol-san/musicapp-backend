-- +goose Up
-- Legacy catalog entries have no owner. Never attach them by display name.
ALTER TABLE artists ADD COLUMN owner_id bigint UNIQUE REFERENCES users(id),
  ADD COLUMN username text UNIQUE CHECK (username ~ '^[a-z0-9_]{3,32}$');

ALTER TABLE tracks ADD COLUMN owner_id bigint REFERENCES users(id),
  ADD COLUMN description text NOT NULL DEFAULT '',
  ADD COLUMN visibility text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private','public')),
  ADD COLUMN published_at timestamptz,
  ADD COLUMN rights_confirmed_at timestamptz,
  ADD COLUMN removed_at timestamptz;
UPDATE tracks SET visibility='public', published_at=created_at;
CREATE INDEX tracks_owner ON tracks(owner_id,id DESC);

CREATE VIEW published_tracks AS SELECT * FROM tracks
 WHERE visibility='public' AND published_at IS NOT NULL AND status='ready' AND removed_at IS NULL;

CREATE TABLE uploads (
  id text PRIMARY KEY,
  user_id bigint NOT NULL REFERENCES users(id),
  object_key text NOT NULL UNIQUE,
  content_type text NOT NULL,
  size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 1 AND 209715200),
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  track_id bigint UNIQUE REFERENCES tracks(id),
  cleaned_at timestamptz
);
CREATE INDEX uploads_user ON uploads(user_id,created_at DESC);
CREATE INDEX uploads_expiry ON uploads(expires_at) WHERE track_id IS NULL AND cleaned_at IS NULL;

-- Only self-service uploads can be collected. Never purge the legacy catalog.
CREATE VIEW discarded_uploads AS
 SELECT u.id,u.object_key,u.track_id,u.expires_at FROM uploads u
 LEFT JOIN tracks t ON t.id=u.track_id
 WHERE u.cleaned_at IS NULL AND u.expires_at < now()-interval '1 hour'
 AND (u.track_id IS NULL OR t.removed_at < now()-interval '1 hour');

-- +goose Down
DROP VIEW discarded_uploads;
DROP TABLE uploads;
DROP VIEW published_tracks;
ALTER TABLE tracks DROP COLUMN owner_id, DROP COLUMN description, DROP COLUMN visibility,
  DROP COLUMN published_at, DROP COLUMN rights_confirmed_at, DROP COLUMN removed_at;
ALTER TABLE artists DROP COLUMN owner_id, DROP COLUMN username;
