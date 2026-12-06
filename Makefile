-include .env
export

.PHONY: up down migrate migrate-down migrate-river status run-api run-worker

up:
	docker compose -f deploy/compose.yaml up -d

down:
	docker compose -f deploy/compose.yaml down

ps:
	docker compose -f deploy/compose.yaml ps

migrate:
	goose -dir migrations postgres "$(DATABASE_URL)" up

migrate-down:
	goose -dir migrations postgres "$(DATABASE_URL)" down

migrate-river:
	go run ./cmd/river-migrate

status:
	goose -dir migrations postgres "$(DATABASE_URL)" status

run-api:
	go run ./cmd/api

run-worker:
	go run ./cmd/worker