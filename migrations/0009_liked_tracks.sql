-- +goose Up
CREATE TABLE liked_tracks (
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  track_id bigint NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  liked_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, track_id)
);
CREATE INDEX liked_tracks_recent ON liked_tracks(user_id, liked_at DESC, track_id DESC);
CREATE INDEX liked_tracks_track ON liked_tracks(track_id);

-- Share a public catalog projection without exposing original or manifest keys.
CREATE VIEW library_tracks AS
SELECT t.id, t.title, t.album_id, t.duration_sec,
       COALESCE((SELECT string_agg(a.name, ', ' ORDER BY ta.role='main' DESC, a.name)
                 FROM track_artists ta JOIN artists a ON a.id=ta.artist_id
                 WHERE ta.track_id=t.id), '') AS artists
FROM published_tracks t;

-- +goose Down
DROP VIEW library_tracks;
DROP TABLE liked_tracks;
