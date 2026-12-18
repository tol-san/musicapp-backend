.DEFAULT_GOAL := help
VM ?= musicapp
DOCKERHUB_USERNAME ?= mrtol
ENV_FILE ?= .env.production
COMPOSE = docker compose --env-file "$(ENV_FILE)" -f deploy/compose.yaml
export VERSION

.PHONY: help up down ps logs migrate migrate-down migrate-river status run-api run-worker \
        test check-version build push publish install-deploy vm-status deploy release

help:
	@echo 'make release VERSION=1.0.2   Test, build, push both images and deploy to the VM'
	@echo 'make publish VERSION=1.0.2   Test, build and push only'
	@echo 'make deploy VERSION=1.0.2    Deploy existing Docker Hub images'
	@echo 'make install-deploy          Install/update the script on the VM'
	@echo 'make vm-status               Show VM containers and check API health'
	@echo 'Local Compose: up down ps logs (ENV_FILE=.env.production)'
	@echo 'Development: test run-api run-worker run-media migrate migrate-down migrate-river status'

up:
	$(COMPOSE) up -d
down:
	$(COMPOSE) down
ps:
	$(COMPOSE) ps -a
logs:
	$(COMPOSE) logs --tail=100 api worker migrate

# Go services load .env themselves. Keep development credentials out of Compose.
ifneq ($(filter migrate migrate-down status,$(MAKECMDGOALS)),)
-include .env
endif
migrate migrate-down status: export GOOSE_DRIVER = postgres
migrate migrate-down status: export GOOSE_DBSTRING = $(DATABASE_URL)
migrate migrate-down status:
	@test -n "$$GOOSE_DBSTRING" || { echo 'Set DATABASE_URL in .env'; exit 1; }
	goose -dir migrations $(if $(filter migrate,$@),up,$(if $(filter migrate-down,$@),down,status))
migrate-river:
	go run ./cmd/river-migrate
run-api:
	go run ./cmd/api
run-worker:
	go run ./cmd/worker
test:
	go test ./...

check-version:
	@bash -c '[[ $$VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+$$ ]]' || { echo 'Specify VERSION=x.y.z'; exit 1; }

build push: export DOCKERHUB_USERNAME := $(DOCKERHUB_USERNAME)
build: check-version
	docker build -t "$$DOCKERHUB_USERNAME/musicapp-api:$$VERSION" .
	docker build -f Dockerfile.worker -t "$$DOCKERHUB_USERNAME/musicapp-worker:$$VERSION" .

push: check-version
	docker push "$$DOCKERHUB_USERNAME/musicapp-api:$$VERSION"
	docker push "$$DOCKERHUB_USERNAME/musicapp-worker:$$VERSION"

publish: check-version test
	$(MAKE) build
	$(MAKE) push

install-deploy:
	bash -n deploy/deploy.sh
	ssh "$(VM)" 'cd /opt/musicapp && file=$$(mktemp .deploy.XXXXXX) && cat > "$$file" && bash -n "$$file" && chmod 750 "$$file" && mv -T "$$file" deploy.sh' < deploy/deploy.sh

vm-status:
	ssh "$(VM)" '/opt/musicapp/deploy.sh status'

deploy: check-version
	@ssh "$(VM)" 'cd /opt/musicapp && cmp -s compose.yaml -' < deploy/compose.yaml || { \
		echo 'Cannot verify matching Compose files. Check SSH and compare deploy/compose.yaml with /opt/musicapp/compose.yaml before retrying.' >&2; exit 1; }
	ssh "$(VM)" "/opt/musicapp/deploy.sh $$VERSION"

release: publish
	$(MAKE) deploy

.PHONY: run-media
run-media:
	go run ./cmd/dev-media
