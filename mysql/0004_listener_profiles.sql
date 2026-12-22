-- +goose Up
ALTER TABLE users ADD COLUMN bio VARCHAR(500) NOT NULL DEFAULT '',
                  ADD COLUMN avatar_url TEXT NULL;

-- +goose Down
ALTER TABLE users DROP COLUMN avatar_url, DROP COLUMN bio;
