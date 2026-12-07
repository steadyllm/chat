.PHONY: build run test test-billing test-billing-integration test-billing-integration-local-postgres test-navigation lint fmt swagger tidy sync-version check-version catalog-snapshot

VERSION ?= $(shell cat ../VERSION 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -X github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/buildinfo.Version=$(VERSION) -X github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/buildinfo.Commit=$(COMMIT) -X github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/buildinfo.BuildTime=$(BUILD_TIME)

sync-version:
	node ../scripts/sync-version.mjs backend

check-version:
	node ../scripts/sync-version.mjs --check backend

build: check-version
	mkdir -p ../.cache/deeix-chat
	go build -trimpath -ldflags "$(LDFLAGS)" -o ../.cache/deeix-chat/deeix-chat ./cmd/server

run:
	go run -ldflags "$(LDFLAGS)" ./cmd/server

test:
	go test ./...

# Focused subscription/usage regression tests with low parallelism for developer machines.
test-billing:
	go test -p 1 ./internal/domain/billing ./internal/application/billing ./internal/application/conversation ./internal/infra/persistence/postgres/billing ./internal/transport/http/billing ./internal/transport/http/conversation ./internal/transport/http

# External commercial integration: dedicated HTTP, transactional and optional PostgreSQL tests.
test-billing-integration:
	go test -p 1 -v -run 'TestExternal|TestIntegrationHandler|TestBillingIntegrationEngineLifecycle' ./internal/infra/persistence/postgres/billing ./internal/transport/http/billing ./internal/transport/http

# Start and tear down an isolated local PostgreSQL cluster; no inherited DSN.
test-billing-integration-local-postgres:
	bash ./scripts/test-external-billing-local-postgres.sh

# Branding and public navigation configuration/API regression tests.
test-navigation:
	go test -p 1 ./internal/infra/config ./internal/transport/http/settings ./internal/transport/http

lint:
	bash ./scripts/check-go-quality.sh

fmt:
	gofmt -w $(shell find . -name '*.go' -type f)

swagger:
	cd .. && pnpm api:generate

tidy:
	go mod tidy

# 刷新随二进制内置的 models.dev 推理目录快照（发版前执行）。
# 刷新随二进制发布的外部目录快照（models.dev 模型目录、OpenRouter 官方定价）。
catalog-snapshot:
	go run ./cmd/catalog-snapshot
