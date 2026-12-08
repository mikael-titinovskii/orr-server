# orr-server — Go API (app/), React UI (web/) and the Docker stack.
#
# Ports: the API is 8788, the dev UI 5173, and the local stack
# publishes PostgreSQL on 5433 for a native `make api`.
#
# compose.yaml + compose.override.yaml publish the DB for local development.

# GNU make on Windows ignores a POSIX SHELL name and runs recipes through
# cmd.exe, where `VAR=value cmd` and `trap` do not exist. sh.exe ships with Git
# for Windows but is not on the default PATH, so locate it through git itself.
ifeq ($(OS),Windows_NT)
GIT_EXEC_PATH := $(shell git --exec-path)
ifeq ($(GIT_EXEC_PATH),)
$(error git --exec-path returned nothing; Git for Windows is required to run make)
else
GIT_BIN := $(patsubst %/mingw64/libexec/git-core,%/bin,$(GIT_EXEC_PATH))
GIT_USR_BIN := $(patsubst %/mingw64/libexec/git-core,%/usr/bin,$(GIT_EXEC_PATH))
SHELL := $(GIT_BIN)/sh.exe
# make runs a recipe line without the shell when it has no shell syntax, and
# looks the command up on this PATH — which lacks Git's Unix tools (mkdir, rm).
ifneq ($(findstring ;,$(PATH)),)
export PATH := $(GIT_USR_BIN);$(PATH)
endif
endif
else
SHELL := /bin/sh
endif

COMPOSE := docker compose

# Production-shaped files: API image as built, UI built once and served by nginx.
# Naming the files explicitly also skips compose.override.yaml (the dev server).
LEAN_COMPOSE := $(COMPOSE) -f compose.yaml -f compose.lean.yaml

WEB_PORT ?= 5173

.DEFAULT_GOAL := help
.PHONY: help install build dev lean-api lean-api-ui \
        api api-watch api-build api-test api-vet api-lint api-lint-changed api-fmt \
        web web-build web-test web-lint \
        db-up db-shell \
        up down restart logs ps \
        clean clean-volumes

help: ## list targets
	@grep -hE '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}'

install: ## fetch frontend dependencies and build the API binary
	cd web && pnpm install
	$(MAKE) api-build

# --- API (Go) ---------------------------------------------------------------

api-build: ## build the API binary to app/bin/orr.exe
	cd app && go build -o bin/orr.exe ./cmd/orr

api: db-up api-build ## run the API natively against the published Postgres
	cd app && ./bin/orr.exe serve

api-watch: db-up ## run the API with hot reload (rebuild + restart on Go changes)
	cd app && sh dev.sh

api-test: ## run the Go test suite (hermetic; no database needed)
	cd app && go test ./...

api-vet: ## run go vet
	cd app && go vet ./...

api-lint: ## run golangci-lint over the API (reports all findings, incl. known debt)
	cd app && golangci-lint run --timeout 10m ./...

api-lint-changed: ## run golangci-lint on changed code only (what CI gates on)
	cd app && golangci-lint run --new --timeout 10m ./...

api-fmt: ## format changed Go files
	cd app && gofmt -l -w cmd internal

# --- UI (React) -------------------------------------------------------------

web-build: ## typecheck and bundle the frontend
	cd web && pnpm build

web-test: ## run the frontend unit tests (vitest)
	cd web && pnpm test

web-lint: ## lint the frontend (eslint)
	cd web && pnpm lint

web: ## run the Vite dev server
	cd web && pnpm dev --port $(WEB_PORT)

# --- combined ---------------------------------------------------------------

build: api-build web-build ## build both sides

dev: db-up ## run the hot-reloading API and the dev UI together (stop the app and web containers first)
	@if curl -fsS --max-time 2 http://127.0.0.1:8788/api/v2/auth >/dev/null 2>&1; then \
		echo "8788 is already in use - stop the other server first (make down, or Ctrl-C in the other make dev)"; \
		exit 1; \
	fi
	@trap 'kill 0' EXIT INT TERM; \
	( cd app && sh dev.sh ) & \
	( cd web && pnpm dev --port $(WEB_PORT) ) & \
	wait

# The lean pair runs the containers as they ship: the API from docker/app.Dockerfile
# (CGO off, trimpath) and the UI built once and served by nginx. No dev server, no
# watchers, no published database — and Docker detaches, so the terminal returns.
# `make down` stops either. Both refuse to start over another server, and answer
# with an error if Docker comes up without binding the published port.
lean-api: ## run the API production-shaped (containers, no dev UI)
	@if curl -fsS --max-time 2 http://127.0.0.1:8788/api/v2/auth >/dev/null 2>&1; then \
		echo "8788 is already in use - stop the other server first (make down, or Ctrl-C in make dev)"; \
		exit 1; \
	fi
	$(COMPOSE) -f compose.yaml up --build -d --wait app
	@curl -fsS --max-time 5 http://127.0.0.1:8788/api/v2/auth >/dev/null 2>&1 || { \
		echo "8788 does not answer after start - restart Docker Desktop, then retry"; exit 1; }

lean-api-ui: ## run the API and the built UI production-shaped (containers)
	@for u in 127.0.0.1:8788/api/v2/auth localhost:$(WEB_PORT)/; do \
		if curl -fsS --max-time 2 "http://$$u" >/dev/null 2>&1; then \
			echo "port already in use for $$u - stop the other server first (make down, or Ctrl-C in make dev)"; \
			exit 1; \
		fi; \
	done
	$(LEAN_COMPOSE) up --build -d --wait
	@for u in 127.0.0.1:8788/api/v2/auth localhost:$(WEB_PORT)/; do \
		curl -fsS --max-time 5 "http://$$u" >/dev/null 2>&1 || { \
			echo "$$u does not answer after start - restart Docker Desktop, then retry"; exit 1; }; \
	done

# --- local database ---------------------------------------------------------

db-up: ## start (and publish) the local Postgres
	$(COMPOSE) up -d --wait postgres

db-shell: ## open psql on the local database
	$(COMPOSE) exec postgres psql -U orr -d orr

# --- containers -------------------------------------------------------------

up: ## build and start the whole stack (app + postgres)
	$(COMPOSE) up --build -d --wait

down: ## stop the stack (volumes survive)
	$(LEAN_COMPOSE) down

restart: ## rebuild and recreate the app service
	$(COMPOSE) up -d --build --wait app

logs: ## follow the stack logs
	$(LEAN_COMPOSE) logs -f

ps: ## show the stack's container status
	$(LEAN_COMPOSE) ps

# --- cleanup ----------------------------------------------------------------

clean: ## remove build output
	rm -rf app/bin web/dist

clean-volumes: ## stop everything and delete volumes (DESTROYS data)
	$(COMPOSE) down -v
