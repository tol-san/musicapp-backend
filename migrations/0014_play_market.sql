-- +goose Up
-- Listener-reported market at play time. Unknown markets count globally only.
ALTER TABLE plays ADD COLUMN country_code text CHECK (country_code ~ '^[A-Z]{2}$');
CREATE INDEX plays_market_recent ON plays(country_code, played_at DESC, track_id)
  WHERE country_code IS NOT NULL;

-- +goose Down
DROP INDEX plays_market_recent;
ALTER TABLE plays DROP COLUMN country_code;
