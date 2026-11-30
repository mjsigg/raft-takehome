# Local development. `make up` needs only Docker; the -ai targets also need Bitwarden (bws).
APP_PORT      ?= 8080
POSTGRES_PORT ?= 5433
APP_USERNAME  ?= $(shell id -un)
export APP_PORT POSTGRES_PORT APP_USERNAME

DATABASE_URL := postgres://raft:raft@127.0.0.1:$(POSTGRES_PORT)/raft?sslmode=disable

# Reads the bws token from macOS Keychain for one command; nothing is printed or stored.
BWS = BWS_ACCESS_TOKEN="$$(security find-generic-password -a "$$USER" -s bws-access-token -w)" bws run --

.PHONY: help up up-ai down logs db build run run-ai test answer-key
.DEFAULT_GOAL := help

help: ## List targets
	@grep -hE '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F ':.*## ' '{printf "  %-11s %s\n", $$1, $$2}'

up: ## Build and start the full stack without AI keys
	TYPESAFE_API_KEY= ANTHROPIC_API_KEY= docker compose up --build -d
	@echo "http://localhost:$(APP_PORT)"

up-ai: ## Build and start the full stack with keys from bws
	@$(BWS) 'docker compose up --build -d'
	@echo "http://localhost:$(APP_PORT)"

down: ## Stop the stack and keep its data
	docker compose down

logs: ## Follow app logs
	docker compose logs -f app

db: ## Start only Postgres
	docker compose up -d postgres

build: ## Typecheck and build the frontend
	cd frontend && npm ci && npm run build

run: db build ## Run the server on the host without AI keys
	@mkdir -p backend/logs
	cd backend && TYPESAFE_API_KEY= ANTHROPIC_API_KEY= PORT=$(APP_PORT) DATABASE_URL='$(DATABASE_URL)' go run . 2>&1 | tee -a logs/server.log

run-ai: db build ## Run the server on the host with keys from bws
	@mkdir -p backend/logs
	@cd backend && $(BWS) "PORT=$(APP_PORT) DATABASE_URL='$(DATABASE_URL)' go run ." 2>&1 | tee -a logs/server.log

answer-key: ## Grade Claude extraction against the labeled offers (calls Claude)
	@cd backend && $(BWS) 'ANSWER_KEY_LIVE=$(or $(RUNS),1) go test ./ingest -run TestAnswerKeyLive -v -count=1 -timeout 20m'

test: ## Vet and test the backend, typecheck the frontend
	cd backend && go vet ./... && go test -race ./...
	cd frontend && npx tsc --noEmit
