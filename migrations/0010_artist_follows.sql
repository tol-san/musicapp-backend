-- +goose Up
CREATE TABLE artist_follows (
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  artist_id bigint NOT NULL REFERENCES artists(id) ON DELETE CASCADE,
  followed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id,artist_id)
);
CREATE INDEX artist_follows_recent ON artist_follows(user_id,followed_at DESC,artist_id DESC);
CREATE INDEX artist_follows_artist ON artist_follows(artist_id);
CREATE INDEX tracks_new_releases ON tracks(published_at DESC,id DESC)
  WHERE visibility='public' AND status='ready' AND removed_at IS NULL AND published_at IS NOT NULL;

-- +goose Down
DROP INDEX tracks_new_releases;
DROP TABLE artist_follows;
