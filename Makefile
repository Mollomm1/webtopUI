# webtopUI developer tasks. `make help` lists them.

VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
IMAGE    ?= webtopui
PLATFORMS ?= linux/amd64,linux/arm64
GO       ?= go
NPM      ?= npm
LDFLAGS  := -s -w -X main.version=$(VERSION)
# web/node_modules can contain stray Go packages; keep them out of ./...
PKGS     = $(shell $(GO) list ./... | grep -v /node_modules/)

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "} {printf "  %-14s %s\n", $$1, $$2}'

.PHONY: web
web: ## Build the SPA into web/dist
	cd web && $(NPM) ci --no-audit --no-fund && $(NPM) run build

.PHONY: web-check
web-check: ## Regenerate API types, typecheck and lint the SPA
	cd web && $(NPM) run gen:api && $(NPM) run typecheck && $(NPM) run lint
	git diff --exit-code -- web/src/api/schema.d.ts

.PHONY: build
build: web ## Build bin/webtopui with the SPA embedded
	CGO_ENABLED=0 $(GO) build -trimpath -tags embedui -ldflags "$(LDFLAGS)" -o bin/webtopui ./cmd/webtopui

.PHONY: agent
agent: ## Build bin/webtopui-agent (the host agent; the main binary also runs it with `agent`)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/webtopui-agent ./cmd/webtopui-agent

.PHONY: build-dev
build-dev: ## Build bin/webtopui without the SPA (API only; use `npm run dev`)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/webtopui ./cmd/webtopui

.PHONY: fmt
fmt: ## Format Go code
	gofmt -w cmd internal test

.PHONY: lint
lint: ## Vet Go code and check formatting
	@test -z "$$(gofmt -l cmd internal test)" || (gofmt -l cmd internal test; exit 1)
	$(GO) vet $(PKGS)
	$(GO) vet -tags integration ./test/...

.PHONY: test
test: ## Run Go unit tests
	$(GO) test -race $(PKGS)

.PHONY: integration
integration: ## Run Selkies policy tests against a real image (needs Docker)
	$(GO) test -tags integration -count=1 -v ./test/integration/

.PHONY: e2e
e2e: ## Run the Playwright end-to-end suite against a running stack (see e2e/README.md)
	cd e2e && $(NPM) ci --no-audit --no-fund && npx playwright test

.PHONY: image
image: ## Build the container image for the local platform
	docker buildx build --load --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) -t $(IMAGE):latest .

.PHONY: image-multiarch
image-multiarch: ## Build and push the multi-arch image (IMAGE=registry/name)
	docker buildx build --push --platform $(PLATFORMS) --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) .

.PHONY: up
up: ## Start the compose stack in deploy/ (build the image first)
	cd deploy && docker compose up -d

.PHONY: down
down: ## Stop the compose stack (sessions are cleaned up on next start)
	cd deploy && docker compose down

.PHONY: clean
clean: ## Remove build outputs
	rm -rf bin web/dist
