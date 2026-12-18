-- +goose Up
ALTER TABLE users ADD COLUMN login_attempts integer NOT NULL DEFAULT 0,
  ADD COLUMN login_window timestamptz;
ALTER TABLE login_tokens ADD COLUMN password_reset boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE login_tokens DROP COLUMN password_reset;
ALTER TABLE users DROP COLUMN login_attempts, DROP COLUMN login_window;
