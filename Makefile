.PHONY: all build install install-release uninstall clean ci fmt check-fmt vet lint test test-race coverage release rerelease

ifeq ($(OS),Windows_NT)
EXE := .exe
endif
APP_NAME := yawn$(EXE)
INSTALL_NAME := yawn-debug$(EXE)
export OUTPUT_DIR ?= $(CURDIR)
GOBIN ?= $(HOME)/.local/bin
quoted_bin := '$(subst ','"'"',$(GOBIN))'
install install-release uninstall: export INSTALL_DIR := $(shell cygpath -u $(quoted_bin) 2>/dev/null || printf '%s' $(quoted_bin))
VERSION ?= $(shell git describe --tags --abbrev=0 2>/dev/null || echo "dev")
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "")
build install: export LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)

GO := go

all: build

build:
	$(GO) build -ldflags="$$LDFLAGS" -o "$${OUTPUT_DIR:?}/$(APP_NAME)" ./cmd/yawn

install: ci
	@mkdir -p -- "$${INSTALL_DIR:?}"
	$(GO) build -ldflags="$$LDFLAGS" -o "$${INSTALL_DIR:?}/$(INSTALL_NAME)" ./cmd/yawn

install-release:
	@: "$${INSTALL_DIR:?}"
	@sh scripts/install-release.sh
	@"$(MAKE)" --no-print-directory uninstall

uninstall:
	@rm -f -- "$${INSTALL_DIR:?}/yawn-debug" "$${INSTALL_DIR:?}/yawn-debug.exe"
	mise reshim

clean:
	$(GO) clean
	rm -f -- "$${OUTPUT_DIR:?}/$(APP_NAME)" coverage.out

ci: check-fmt vet lint test

fmt:
	$(GO) fmt ./...

check-fmt:
	@set -e; files=$$(gofmt -l cmd internal); \
	if [ -n "$$files" ]; then echo "Run make fmt for:"; echo "$$files"; exit 1; fi

vet:
	$(GO) vet ./...

lint:
	$(GO) tool golangci-lint run ./...

test:
	$(GO) test ./...

test-race:
	$(GO) test -race -cover ./...

coverage:
	$(GO) test -v -race -coverprofile=coverage.out -covermode=atomic ./...
	$(GO) tool cover -html=coverage.out

release rerelease: export MAKE := $(MAKE)

release:
	@sh scripts/release.sh

rerelease:
	@sh scripts/release.sh --replace
