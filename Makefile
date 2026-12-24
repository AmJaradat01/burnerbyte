.PHONY: dev-env run-api run-smtp build lint test web-test e2e docker-up docker-infra docker-down docker-logs migrate-up migrate-down migrate-create migrate-test migrate-test-db

# Stamped into main.Version. The nearest tag, not the full `git describe`:
# git-flow back-merges each release into develop, so develop always sits one
# commit past its tag and a plain describe reads "v1.17.0-1-gcc5c815". A "-dirty"
# marker is appended when the tree has uncommitted changes, so a modified build
# never claims to be a clean release. A release pipeline can pass VERSION
# explicitly to stamp the exact tag it was asked to build.
VERSION ?= $(shell git describe --tags --abbrev=0 2>/dev/null || echo dev)$(shell git diff --quiet HEAD 2>/dev/null || echo -dirty)
export VERSION

# Matches the development credentials in .env.example, which `make
# docker-infra` creates Postgres with. Used only when neither the command line,
# the environment nor .env sets DATABASE_URL.
DEFAULT_DATABASE_URL := postgres://burnerbyte:burnerbyte@localhost:5432/burnerbyte?sslmode=disable

# Prefix for recipes that need the database settings. Loads .env if present,
# then lets a value given on the make command line or already in the
# environment win over it (`make migrate-up DATABASE_URL=...`), then falls back
# to DEFAULT_DATABASE_URL. TEST_DATABASE_URL has no fallback on purpose:
# migrate-test drops every table, so it must be pointed somewhere explicitly.
# Integration tests in internal/repository/postgres also read it.
define with_env
_db='$(DATABASE_URL)'; _tdb='$(TEST_DATABASE_URL)'; \
set -a; [ ! -f .env ] || . ./.env; set +a; \
[ -z "$$_db" ] || DATABASE_URL=$$_db; \
[ -z "$$_tdb" ] || TEST_DATABASE_URL=$$_tdb; \
DATABASE_URL=$${DATABASE_URL:-$(DEFAULT_DATABASE_URL)}; \
export DATABASE_URL TEST_DATABASE_URL;
endef

# ── Setup ──

# Create .env from the template with a freshly generated JWT_SECRET. Refuses to
# overwrite an existing .env.
dev-env:
	@if [ -f .env ]; then echo ".env already exists; not overwriting it." >&2; exit 1; fi
	@secret=$$(od -An -v -tx1 -N32 /dev/urandom | tr -d ' \n') && \
		sed "s/^JWT_SECRET=$$/JWT_SECRET=$$secret/" .env.example > .env && \
		chmod 600 .env && \
		echo "Wrote .env with a generated JWT_SECRET. Next: make docker-infra && make migrate-up && make run-api"

# ── Run ──
# Load .env (if present) into the environment for local `go run`. The binary
# reads config via viper env bindings (JWT_SECRET, DATABASE_URL, BB_*); nothing
# auto-loads .env, so source it here to make `cp .env.example .env` work.

run-api:
	@set -a; [ ! -f .env ] || . ./.env; set +a; go run ./cmd/api

run-smtp:
	@set -a; [ ! -f .env ] || . ./.env; set +a; go run ./cmd/smtpd

# ── Build ──

build:
	CGO_ENABLED=0 go build -ldflags "-X main.Version=$(VERSION)" -o bin/api ./cmd/api
	CGO_ENABLED=0 go build -ldflags "-X main.Version=$(VERSION)" -o bin/smtpd ./cmd/smtpd

lint:
	golangci-lint run ./...

test:
	go test -race ./...

# Frontend gates. `next build` only typechecks files in the build graph, so
# typecheck covers the test files that lint and the image build do not.
web-test:
	cd web && pnpm test && pnpm lint && pnpm typecheck

# Browser end-to-end suite (e2e/) against a throwaway stack built from this
# checkout: up, test, down. Arguments after ARGS= go to Playwright.
e2e:
	scripts/e2e.sh run $(ARGS)

# ── Docker ──

# Full stack (postgres, redis, minio, migrate, api, smtpd, frontend).
docker-up:
	docker compose up -d --build

# Infra only — for local development where the app runs via `make run-api`.
# The dev overlay publishes the postgres/redis/minio ports on 127.0.0.1, which
# the base compose file deliberately does not (see its header comment).
# minio-init creates the bucket and the application user .env signs in as; the
# two sync jobs apply credentials changed in .env to already-running services.
docker-infra:
	docker compose -f docker-compose.yml -f docker-compose.dev.yml up -d \
		postgres redis minio minio-init postgres-sync-password redis-sync-password

docker-down:
	docker compose down

docker-logs:
	docker compose logs -f

# ── Migrations ──

migrate-up:
	@$(with_env) migrate -database "$$DATABASE_URL" -path migrations up

migrate-down:
	@$(with_env) migrate -database "$$DATABASE_URL" -path migrations down 1

# Creating files needs no database connection.
migrate-create:
	@printf 'Migration name: '; read -r name; \
	migrate create -ext sql -dir migrations -seq "$$name"

# Create (if needed) and migrate the integration-test database to head. The
# repository tests fail with a pointer to this target when the schema is behind.
# The test database is created through the development database's connection
# (same server and credentials), so it needs no separate superuser login.
migrate-test-db:
	@$(with_env) \
	[ -n "$$TEST_DATABASE_URL" ] || { echo "TEST_DATABASE_URL is not set (see .env.example)." >&2; exit 1; }; \
	if ! psql "$$TEST_DATABASE_URL" -c 'SELECT 1' >/dev/null 2>&1; then \
		name=$$(basename "$$TEST_DATABASE_URL" | sed 's/?.*//'); \
		psql "$$DATABASE_URL" -c "CREATE DATABASE \"$$name\"" >/dev/null; \
	fi; \
	migrate -database "$$TEST_DATABASE_URL" -path migrations up

# Walks every migration up one at a time to head, round-tripping each step
# (down 1, up 1), then a full down and a full up. Needs TEST_DATABASE_URL;
# see scripts/migrate-test.sh.
migrate-test:
	@$(with_env) sh scripts/migrate-test.sh
