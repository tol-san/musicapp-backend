-- +goose Up
ALTER TABLE track_lyrics ADD COLUMN playback JSON NULL;

-- +goose Down
ALTER TABLE track_lyrics DROP COLUMN playback;
