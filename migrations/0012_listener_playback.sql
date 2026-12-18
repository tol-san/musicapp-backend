-- +goose Up
CREATE TABLE playback_state (
  user_id bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  track_id bigint NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  position_ms bigint NOT NULL DEFAULT 0 CHECK (position_ms >= 0),
  shuffle_enabled boolean NOT NULL DEFAULT false,
  repeat_mode text NOT NULL DEFAULT 'off' CHECK (repeat_mode IN ('off','one','all')),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX playback_state_track ON playback_state(track_id);
CREATE TRIGGER playback_state_updated BEFORE UPDATE ON playback_state
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE listening_sessions (
  user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  session_id uuid NOT NULL,
  started_at timestamptz NOT NULL DEFAULT now(),
  ended_at timestamptz CHECK (ended_at >= started_at),
  -- Listener market, distinct from a track's country of origin.
  country_code text CHECK (country_code ~ '^[A-Z]{2}$'),
  PRIMARY KEY (user_id, session_id)
);
CREATE INDEX listening_sessions_recent ON listening_sessions(user_id, started_at DESC);

-- Client event IDs allow offline batches to be retried without double counting.
-- Raw events do not increment plays; the existing qualification rules still apply.
CREATE TABLE listening_events (
  user_id bigint NOT NULL,
  event_id uuid NOT NULL,
  session_id uuid NOT NULL,
  track_id bigint NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
  event_type text NOT NULL CHECK (event_type IN
    ('play_started','play_qualified','play_completed','play_skipped','track_replayed','play_paused','play_resumed')),
  source text CHECK (length(btrim(source)) BETWEEN 1 AND 100),
  position_ms bigint NOT NULL DEFAULT 0 CHECK (position_ms >= 0),
  listened_ms bigint NOT NULL DEFAULT 0 CHECK (listened_ms >= 0),
  occurred_at timestamptz NOT NULL,
  received_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, event_id),
  FOREIGN KEY (user_id, session_id) REFERENCES listening_sessions(user_id, session_id) ON DELETE CASCADE
);
CREATE INDEX listening_events_session ON listening_events(user_id, session_id, occurred_at);
CREATE INDEX listening_events_recent ON listening_events(user_id, occurred_at DESC);
CREATE INDEX listening_events_track ON listening_events(track_id, occurred_at DESC);

-- +goose Down
DROP TABLE listening_events;
DROP TABLE listening_sessions;
DROP TABLE playback_state;
