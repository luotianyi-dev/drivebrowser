BINARY ?= drivebrowser
DIST_DIR ?= dist
GO ?= go
BUILDINFO_PKG := drivebrowser/internal/buildinfo

VERSION ?= $(shell git describe --tags --exact-match 2>/dev/null || true)
BRANCH ?= $(shell git symbolic-ref --short HEAD 2>/dev/null || true)
COMMIT ?= $(shell git rev-parse --short=7 HEAD 2>/dev/null || true)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS := -s -w -X '$(BUILDINFO_PKG).Version=$(VERSION)' -X '$(BUILDINFO_PKG).Branch=$(BRANCH)' -X '$(BUILDINFO_PKG).Commit=$(COMMIT)' -X '$(BUILDINFO_PKG).BuildTime=$(BUILD_TIME)'
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

.DEFAULT_GOAL := build
.PHONY: build build-all test lint clean help

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) .

build-all:
	mkdir -p $(DIST_DIR)
	@for platform in $(PLATFORMS); do \
		os=$${platform%/*}; \
		arch=$${platform#*/}; \
		ext=""; \
		if [ "$$os" = "windows" ]; then ext=".exe"; fi; \
		echo "Building $(DIST_DIR)/$(BINARY)-$$os-$$arch$$ext"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o "$(DIST_DIR)/$(BINARY)-$$os-$$arch$$ext" .; \
	done

test:
	$(GO) test ./...

lint:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "Files need gofmt:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi
	$(GO) vet ./...

clean:
	rm -rf $(BINARY) $(DIST_DIR)

help:
	@echo "Targets:"
	@echo "  build      Build binary for the current host platform"
	@echo "  build-all  Cross-compile binaries for: $(PLATFORMS)"
	@echo "  test       Run Go tests"
	@echo "  lint       Check gofmt formatting and run go vet"
	@echo "  clean      Remove built binaries and $(DIST_DIR)/"
