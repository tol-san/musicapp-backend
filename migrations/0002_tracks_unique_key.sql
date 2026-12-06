-- +goose Up
CREATE UNIQUE INDEX uq_tracks_original_key ON tracks(original_key);

-- +goose Down
DROP INDEX uq_tracks_original_key;
