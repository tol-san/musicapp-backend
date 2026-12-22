.DEFAULT_GOAL := help
VM ?= musicapp-aws
SSH = ssh -F "$(HOME)/.ssh/config" -o StrictHostKeyChecking=yes "$(VM)"
DOCKERHUB_USERNAME ?= mrtol
ENV_FILE ?= .env.production
COMPOSE = docker compose --env-file "$(ENV_FILE)" -f deploy/compose.yaml
export VERSION

.PHONY: help up down ps logs migrate migrate-down status run-api run-worker \
        test check-version build push publish install-deploy vm-status deploy release

help:
	@echo 'make release VERSION=1.0.2   Test, build, push both images and deploy to EC2'
	@echo 'make publish VERSION=1.0.2   Test, build and push only'
	@echo 'make deploy VERSION=1.0.2    Deploy existing Docker Hub images'
	@echo 'make install-deploy          Install/update the script on EC2'
	@echo 'make vm start                Start the Sydney EC2 instance'
	@echo 'make vm stop                 Stop the Sydney EC2 instance'
	@echo 'make vm status               Show EC2 containers and check API health'
	@echo 'make vm-status               Alias for make vm status'
	@echo 'Local Compose: up down ps logs (ENV_FILE=.env.production)'
	@echo 'Development: test run-api run-worker run-media migrate migrate-down status'

up:
	$(COMPOSE) up -d
down:
	$(COMPOSE) down
ps:
	$(COMPOSE) ps -a
logs:
	$(COMPOSE) logs --tail=100 api worker migrate

# Keep "make status" for database migrations. Reject mixed VM commands.
ifneq ($(filter vm,$(MAKECMDGOALS)),)
ifneq ($(words $(MAKECMDGOALS)),2)
$(error Usage: make vm start|stop|status)
endif
ifneq ($(firstword $(MAKECMDGOALS)),vm)
$(error Usage: make vm start|stop|status)
endif
VM_ACTION := $(filter start stop status,$(lastword $(MAKECMDGOALS)))
ifeq ($(VM_ACTION),)
$(error Usage: make vm start|stop|status)
endif
.PHONY: vm $(VM_ACTION)
ifeq ($(VM_ACTION),status)
vm: vm-status
else
vm:
	./deploy/aws-setup.sh vm-$(VM_ACTION)
endif
$(VM_ACTION):
	@:
else
# Go services load .env themselves. Keep development credentials out of Compose.
ifneq ($(filter migrate migrate-down status,$(MAKECMDGOALS)),)
-include .env
endif
migrate migrate-down status: export GOOSE_DRIVER = mysql
migrate migrate-down status: export GOOSE_DBSTRING = $(DATABASE_URL)
migrate migrate-down status:
	@test -n "$$GOOSE_DBSTRING" || { echo 'Set DATABASE_URL in .env'; exit 1; }
	goose -dir mysql $(if $(filter migrate,$@),up,$(if $(filter migrate-down,$@),down,status))
endif
run-api:
	go run ./cmd/api
run-worker:
	go run ./cmd/worker
test:
	go test ./...

check-version:
	@bash -c '[[ $$VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+$$ ]]' || { echo 'Specify VERSION=x.y.z'; exit 1; }

build push deploy: export DOCKERHUB_USERNAME := $(DOCKERHUB_USERNAME)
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
	$(SSH) 'cd /opt/musicapp && file=$$(mktemp .deploy.XXXXXX) && cat > "$$file" && bash -n "$$file" && chmod 750 "$$file" && mv -T "$$file" deploy.sh' < deploy/deploy.sh

vm-status:
	$(SSH) '/opt/musicapp/deploy.sh status'

deploy: check-version
	@bash -c '[[ $$DOCKERHUB_USERNAME =~ ^[a-z0-9][a-z0-9_-]*$$ ]]' || { echo "Invalid Docker Hub username"; exit 1; }
	@$(SSH) 'cd /opt/musicapp && cmp -s compose.yaml -' < deploy/compose.yaml || { \
		echo 'Cannot verify matching Compose files. Check SSH and compare deploy/compose.yaml with /opt/musicapp/compose.yaml before retrying.' >&2; exit 1; }
	$(SSH) "/opt/musicapp/deploy.sh $$VERSION $$DOCKERHUB_USERNAME"

release: publish
	$(MAKE) deploy

.PHONY: run-media
run-media:
	go run ./cmd/dev-media
