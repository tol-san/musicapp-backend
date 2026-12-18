-- +goose Up
CREATE TABLE search_history (
  id bigserial PRIMARY KEY,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  query text NOT NULL CHECK (length(btrim(query)) BETWEEN 1 AND 500),
  searched_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX search_history_recent ON search_history(user_id, searched_at DESC, id DESC);

-- Signed scores allow dislikes and skips to reduce affinity.
CREATE TABLE user_artist_preferences (
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  artist_id bigint NOT NULL REFERENCES artists(id) ON DELETE CASCADE,
  score numeric(14,4) NOT NULL CHECK (score <> 'NaN'::numeric),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, artist_id)
);
CREATE INDEX artist_preferences_rank ON user_artist_preferences(user_id, score DESC, artist_id);
CREATE INDEX artist_preferences_artist ON user_artist_preferences(artist_id);
CREATE TRIGGER artist_preferences_updated BEFORE UPDATE ON user_artist_preferences
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE user_genre_preferences (
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  genre_id bigint NOT NULL REFERENCES genres(id) ON DELETE CASCADE,
  score numeric(14,4) NOT NULL CHECK (score <> 'NaN'::numeric),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, genre_id)
);
CREATE INDEX genre_preferences_rank ON user_genre_preferences(user_id, score DESC, genre_id);
CREATE INDEX genre_preferences_genre ON user_genre_preferences(genre_id);
CREATE TRIGGER genre_preferences_updated BEFORE UPDATE ON user_genre_preferences
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Directed rankings allow each artist to have a different set of neighbors.
CREATE TABLE artist_similarity (
  artist_id bigint NOT NULL REFERENCES artists(id) ON DELETE CASCADE,
  similar_artist_id bigint NOT NULL REFERENCES artists(id) ON DELETE CASCADE,
  score double precision NOT NULL CHECK (score BETWEEN 0 AND 1),
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (artist_id, similar_artist_id),
  CHECK (artist_id <> similar_artist_id)
);
CREATE INDEX artist_similarity_rank ON artist_similarity(artist_id, score DESC, similar_artist_id);
CREATE INDEX artist_similarity_target ON artist_similarity(similar_artist_id);
CREATE TRIGGER artist_similarity_updated BEFORE UPDATE ON artist_similarity
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE generated_mixes (
  id bigserial PRIMARY KEY,
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title text NOT NULL CHECK (btrim(title) <> ''),
  cover_url text,
  generated_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz CHECK (expires_at > generated_at),
  UNIQUE (user_id, id)
);
CREATE INDEX generated_mixes_recent ON generated_mixes(user_id, generated_at DESC, id DESC);
CREATE TABLE generated_mix_tracks (
  mix_id bigint NOT NULL REFERENCES generated_mixes(id) ON DELETE CASCADE,
  track_id bigint NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  position integer NOT NULL CHECK (position >= 0),
  PRIMARY KEY (mix_id, track_id),
  UNIQUE (mix_id, position) DEFERRABLE INITIALLY DEFERRED
);
CREATE INDEX generated_mix_tracks_track ON generated_mix_tracks(track_id);

-- Exactly one item per impression. Use the same listener for private mixes and feedback.
CREATE TABLE recommendation_impressions (
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  impression_id uuid NOT NULL DEFAULT gen_random_uuid(),
  section text NOT NULL CHECK (length(btrim(section)) BETWEEN 1 AND 100),
  position integer NOT NULL CHECK (position >= 0),
  track_id bigint REFERENCES tracks(id) ON DELETE CASCADE,
  artist_id bigint REFERENCES artists(id) ON DELETE CASCADE,
  album_id bigint REFERENCES albums(id) ON DELETE CASCADE,
  playlist_id bigint REFERENCES playlists(id) ON DELETE CASCADE,
  mix_id bigint,
  shown_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, impression_id),
  FOREIGN KEY (user_id, mix_id) REFERENCES generated_mixes(user_id, id) ON DELETE CASCADE,
  CHECK (num_nonnulls(track_id, artist_id, album_id, playlist_id, mix_id) = 1)
);
CREATE INDEX impressions_recent ON recommendation_impressions(user_id, shown_at DESC);
CREATE INDEX impressions_section ON recommendation_impressions(section, shown_at DESC);
CREATE INDEX impressions_track ON recommendation_impressions(track_id) WHERE track_id IS NOT NULL;
CREATE INDEX impressions_artist ON recommendation_impressions(artist_id) WHERE artist_id IS NOT NULL;
CREATE INDEX impressions_album ON recommendation_impressions(album_id) WHERE album_id IS NOT NULL;
CREATE INDEX impressions_playlist ON recommendation_impressions(playlist_id) WHERE playlist_id IS NOT NULL;
CREATE INDEX impressions_mix ON recommendation_impressions(mix_id) WHERE mix_id IS NOT NULL;

CREATE TABLE recommendation_feedback (
  user_id bigint NOT NULL,
  impression_id uuid NOT NULL,
  action text NOT NULL CHECK (action IN ('clicked','played','skipped','liked','saved','followed','not_interested')),
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, impression_id, action),
  FOREIGN KEY (user_id, impression_id)
    REFERENCES recommendation_impressions(user_id, impression_id) ON DELETE CASCADE
);
CREATE INDEX feedback_recent ON recommendation_feedback(user_id, created_at DESC);

-- +goose Down
DROP TABLE recommendation_feedback;
DROP TABLE recommendation_impressions;
DROP TABLE generated_mix_tracks;
DROP TABLE generated_mixes;
DROP TABLE artist_similarity, user_genre_preferences, user_artist_preferences, search_history;
