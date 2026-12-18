-- +goose Up
CREATE INDEX plays_dedupe ON plays(user_id,track_id,played_at DESC);
CREATE INDEX plays_recent ON plays(played_at DESC,track_id);
CREATE TABLE reports (
 id bigserial PRIMARY KEY,
 reporter_id bigint NOT NULL REFERENCES users(id),
 track_id bigint NOT NULL REFERENCES tracks(id),
 reason text NOT NULL CHECK (length(reason) BETWEEN 1 AND 1000),
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(reporter_id,track_id)
);

-- +goose Down
DROP TABLE reports;
DROP INDEX plays_recent;
DROP INDEX plays_dedupe;
