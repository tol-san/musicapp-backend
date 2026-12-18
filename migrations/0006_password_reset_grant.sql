-- +goose Up
ALTER TABLE login_tokens ADD COLUMN reset_grant TEXT UNIQUE;

-- +goose Down
ALTER TABLE login_tokens DROP COLUMN reset_grant;
