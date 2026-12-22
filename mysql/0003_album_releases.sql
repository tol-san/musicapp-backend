-- +goose NO TRANSACTION
-- +goose Up
ALTER TABLE albums ADD COLUMN published_at DATETIME(6),
  ADD COLUMN scheduled_at DATETIME(6), ADD INDEX albums_due (scheduled_at);

-- Preserve albums listeners could already browse. Old track schedules
-- alone do not establish that the artist intended to publish an album.
UPDATE albums a JOIN (SELECT album_id,MIN(published_at) first_release
  FROM published_tracks WHERE album_id IS NOT NULL GROUP BY album_id) p
  ON p.album_id=a.id SET a.published_at=p.first_release;

-- A public single remains playable while its album is hidden. All public
-- catalog, search, playlist and history queries use this projection.
CREATE OR REPLACE VIEW published_tracks AS
SELECT t.id,a.id AS album_id,t.title,t.duration_sec,
  IF(a.id IS NULL,NULL,t.track_number) AS track_number,t.status,t.original_key,
  t.hls_manifest_key,t.created_at,t.updated_at,t.owner_id,t.description,
  t.visibility,t.published_at,t.rights_confirmed_at,t.removed_at,t.cover_url,
  t.release_date,t.language_code,t.country_code,t.is_explicit,t.scheduled_at
FROM tracks t LEFT JOIN albums a ON a.id=t.album_id AND a.published_at IS NOT NULL
WHERE t.visibility='public' AND t.published_at IS NOT NULL AND t.status='ready' AND t.removed_at IS NULL;

-- +goose Down
CREATE OR REPLACE VIEW published_tracks AS SELECT * FROM tracks WHERE visibility='public' AND published_at IS NOT NULL AND status='ready' AND removed_at IS NULL;
ALTER TABLE albums DROP INDEX albums_due, DROP COLUMN scheduled_at, DROP COLUMN published_at;
