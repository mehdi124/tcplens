# tcplens Makefile. Run `make help` for the list of targets.

SHELL         := /usr/bin/env bash -o pipefail
.SHELLFLAGS   := -ec
.DEFAULT_GOAL := help

MODULE   := github.com/mehdi124/tcplens
BINARY   := tcplens-agent
BIN_DIR  := bin

VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT   ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE     ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS  := -s -w \
	-X $(MODULE)/internal/version.Version=$(VERSION) \
	-X $(MODULE)/internal/version.Commit=$(COMMIT) \
	-X $(MODULE)/internal/version.Date=$(DATE)

GO        ?= go
GOFLAGS   ?= -trimpath
PLATFORMS ?= linux/amd64 linux/arm64

IMAGE    ?= ghcr.io/mehdi124/tcplens
TAG      ?= $(VERSION)

LIMA_VM  ?= tcplens

##@ General

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"; printf "Usage: make \033[36m<target>\033[0m\n"} \
		/^[a-zA-Z0-9_.-]+:.*?##/ { printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2 } \
		/^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)

##@ Development

.PHONY: fmt
fmt: ## Format Go code
	$(GO) fmt ./...

.PHONY: tidy
tidy: ## Tidy go.mod and go.sum
	$(GO) mod tidy

.PHONY: lint
lint: ## Run golangci-lint
	golangci-lint run ./...

.PHONY: test
test: ## Run unit tests with the race detector
	$(GO) test -race -count=1 -coverprofile=coverage.out ./...

.PHONY: cover
cover: test ## Open the unit test coverage report
	$(GO) tool cover -html=coverage.out

.PHONY: generate
generate: ## Generate Go bindings for eBPF programs (needs clang)
	$(GO) generate ./...

.PHONY: vmlinux
vmlinux: ## Regenerate bpf/headers/vmlinux.h from the running kernel (Linux)
	bpftool btf dump file /sys/kernel/btf/vmlinux format c > bpf/headers/vmlinux.h

##@ Build

.PHONY: build
build: ## Build the agent for the current platform
	CGO_ENABLED=0 $(GO) build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o $(BIN_DIR)/$(BINARY) ./cmd/$(BINARY)

.PHONY: build-all
build-all: ## Build the agent for every Linux platform in PLATFORMS
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		echo "building $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build $(GOFLAGS) -ldflags '$(LDFLAGS)' \
			-o $(BIN_DIR)/$(BINARY)-$$os-$$arch ./cmd/$(BINARY); \
	done

.PHONY: image
image: ## Build the container image
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(TAG) .

.PHONY: clean
clean: ## Remove build output
	rm -rf $(BIN_DIR) dist coverage.out

##@ Local VM (macOS)

.PHONY: dev-vm
dev-vm: ## Create and start a Linux VM with the eBPF toolchain (Lima)
	limactl start --name=$(LIMA_VM) --tty=false hack/lima.yaml

.PHONY: dev-shell
dev-shell: ## Open a shell in the dev VM at this repository
	limactl shell --workdir $(CURDIR) $(LIMA_VM)

.PHONY: dev-vm-delete
dev-vm-delete: ## Delete the dev VM
	limactl delete --force $(LIMA_VM)
