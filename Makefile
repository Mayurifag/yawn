.PHONY: all build install install-release uninstall clean ci fmt check-fmt vet lint test test-race coverage release rerelease _create_tag

# Variables
APP_NAME := yawn
INSTALL_NAME := yawn-debug
CMD_PATH := ./cmd/$(APP_NAME)
# Append .exe on Windows
ifeq ($(OS),Windows_NT)
INSTALL_NAME := $(INSTALL_NAME).exe
APP_NAME := $(APP_NAME).exe
endif
export OUTPUT_DIR ?= $(CURDIR)
GOBIN ?= $(HOME)/.local/bin
# Normalize Windows-style paths (e.g. from GOBIN env var set by mise on Windows)
override GOBIN := $(shell cygpath -u '$(GOBIN)' 2>/dev/null || echo '$(GOBIN)')
VERSION ?= $(shell git describe --tags --abbrev=0 2>/dev/null || echo "dev")
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "")
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)

# Go commands
GO := go
GOBUILD := $(GO) build
GOCLEAN := $(GO) clean
GOFMT := $(GO) fmt
GOLINT := $(GO) tool golangci-lint run
GOTEST := $(GO) test
GOTOOL := $(GO) tool

# Default target
all: build

# Build the application
build:
	$(GOBUILD) -ldflags="$(LDFLAGS)" -o "$${OUTPUT_DIR:?}/$(APP_NAME)" $(CMD_PATH)

# Install the application to GOBIN
install: ci
	@echo "==> Installing $(INSTALL_NAME) to $(GOBIN)..."
	@mkdir -p $(GOBIN)
	$(GOBUILD) -ldflags="$(LDFLAGS)" -o $(GOBIN)/$(INSTALL_NAME) $(CMD_PATH)

# Install latest release via mise
install-release:
	@sh scripts/install-release.sh
	@"$(MAKE)" --no-print-directory uninstall

# Uninstall the application from GOBIN
uninstall:
	@echo "==> Uninstalling yawn-debug from $(GOBIN)..."
	@rm -f "$(GOBIN)/yawn-debug" "$(GOBIN)/yawn-debug.exe"
	mise reshim

# Clean build artifacts
clean:
	$(GOCLEAN)
	rm -f -- "$${OUTPUT_DIR:?}/$(APP_NAME)" coverage.out

ci: check-fmt vet lint test

fmt:
	$(GOFMT) ./...

check-fmt:
	@set -e; files=$$(gofmt -l cmd internal); \
	if [ -n "$$files" ]; then echo "Run make fmt for:"; echo "$$files"; exit 1; fi

vet:
	$(GO) vet ./...

# Lint code
lint:
	$(GOLINT) ./...

# Run tests
test:
	$(GOTEST) ./...

test-race:
	$(GOTEST) -race -cover ./...

# Run tests with coverage report
coverage:
	$(GOTEST) -v -race -coverprofile=coverage.out -covermode=atomic ./...
	$(GOTOOL) cover -html=coverage.out

# Internal function to create and push a tag
_create_tag:
	@test -n "$$TAG" || { echo "Error: TAG variable is required"; exit 1; }
	@echo "Creating tag: $$TAG"
	@git tag -a "$$TAG" -m "Release $$TAG"
	@git push origin "$$TAG"

release rerelease: export MAKE := $(MAKE)

release:
	@sh scripts/release.sh

rerelease:
	@sh scripts/release.sh --replace
