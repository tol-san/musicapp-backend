-- +goose Up
ALTER TABLE login_tokens ADD COLUMN signup BOOLEAN NOT NULL DEFAULT false,
  ADD COLUMN signup_grant TEXT UNIQUE;
ALTER TABLE users ADD COLUMN password_hash TEXT,
  ADD COLUMN news_opt_in BOOLEAN NOT NULL DEFAULT false,
  ADD COLUMN sharing_opt_in BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE users DROP COLUMN password_hash, DROP COLUMN news_opt_in, DROP COLUMN sharing_opt_in;
ALTER TABLE login_tokens DROP COLUMN signup, DROP COLUMN signup_grant;
