# Generated artifacts (templ *_templ.go, web/static/css/app.css,
# web/static/js/quorum.js) are
# committed so `go build ./...` works with no tools installed; the
# targets below regenerate them and CI fails if they drift.

GO      ?= go
BIN     := bin/quorum
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

TOOLS := .tools

TAILWIND_VERSION := v4.3.5
UNAME_S := $(shell uname -s)
UNAME_M := $(shell uname -m)
ifeq ($(UNAME_S),Darwin)
	TAILWIND_OS := macos
else
	TAILWIND_OS := linux
endif
ifeq ($(UNAME_M),x86_64)
	TAILWIND_ARCH := x64
else
	TAILWIND_ARCH := arm64
endif
TAILWIND := $(TOOLS)/tailwindcss-$(TAILWIND_VERSION)

GOLANGCI_VERSION := v2.16.0
GOLANGCI := $(TOOLS)/golangci/$(GOLANGCI_VERSION)/golangci-lint

.PHONY: build run dev test test-postgres lint generate css js clean screenshots

build: generate css
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o $(BIN) ./cmd/quorum

run: build
	./$(BIN)

# Live-reload loop: tailwind rebuilds the CSS on change, templ rebuilds
# the templates and restarts the server on change.
dev: $(TAILWIND)
	@trap 'kill 0' EXIT INT TERM; \
	$(TAILWIND) -i web/styles/input.css -o web/static/css/app.css --watch=always & \
	QUORUM_LOG_FORMAT=text $(GO) tool templ generate --watch --cmd "$(GO) run ./cmd/quorum"

test: generate
	$(GO) test ./...

# Runs the same suite against a throwaway PostgreSQL container: the
# proof that the single SQL source stays in the common dialect subset.
PG_TEST_URL := postgres://quorum:quorum@127.0.0.1:5433/quorum_test?sslmode=disable
test-postgres: generate
	docker run -d --rm --name quorum-pg-test \
		-e POSTGRES_USER=quorum -e POSTGRES_PASSWORD=quorum -e POSTGRES_DB=quorum_test \
		-p 127.0.0.1:5433:5432 postgres:16-alpine >/dev/null
	@until docker exec quorum-pg-test pg_isready -U quorum -q; do sleep 0.5; done
	TEST_DATABASE_URL='$(PG_TEST_URL)' $(GO) test ./... || (docker stop quorum-pg-test >/dev/null; exit 1)
	docker stop quorum-pg-test >/dev/null

lint: $(GOLANGCI)
	$(GOLANGCI) run

# Regenerates the README images from a throwaway seeded instance, using
# the Chrome already on the machine (no Node, no automation library).
# Override the browser with `make screenshots CHROME=/path/to/chromium`.
screenshots: build
	$(GO) run ./cmd/screenshots $(if $(CHROME),-chrome "$(CHROME)")

generate: js
	$(GO) tool templ generate
# sqlc arrives with M1:
	@if [ -f sqlc.yaml ]; then $(GO) tool sqlc generate; fi

# Hand-written JS ships without comments or indentation (budget: what
# browsers download stays < 15 KB, checked by cmd/jsmin's test).
js:
	$(GO) run ./cmd/jsmin -in web/scripts/quorum.js -out web/static/js/quorum.js

css: $(TAILWIND)
	$(TAILWIND) -i web/styles/input.css -o web/static/css/app.css --minify

clean:
	rm -rf bin

$(TAILWIND):
	mkdir -p $(TOOLS)
	curl -fsSL -o $@ https://github.com/tailwindlabs/tailwindcss/releases/download/$(TAILWIND_VERSION)/tailwindcss-$(TAILWIND_OS)-$(TAILWIND_ARCH)
	chmod +x $@

$(GOLANGCI):
	mkdir -p $(dir $@)
	curl -fsSL https://raw.githubusercontent.com/golangci/golangci-lint/HEAD/install.sh | sh -s -- -b $(dir $@) $(GOLANGCI_VERSION)
