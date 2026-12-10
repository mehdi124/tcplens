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

comma := ,
space := $(empty) $(empty)

BUILDER_IMAGE ?= tcplens-builder
GOMODCACHE    ?= $(shell $(GO) env GOMODCACHE)
# Extra `docker run` flags, e.g. to mount a local Go toolchain: DOCKER_EXTRA="-v /path/go:/usr/local/go:ro"
DOCKER_EXTRA  ?=
DOCKER_RUN    := docker run --rm --privileged -v $(CURDIR):/src -v $(GOMODCACHE):/root/go/pkg/mod $(DOCKER_EXTRA) $(BUILDER_IMAGE)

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

.PHONY: docs
docs: ## Generate docs/metrics.md from the agent's metric definitions
	$(GO) run ./hack/metricsdoc -o docs/metrics.md

.PHONY: generate
generate: ## Generate Go bindings for eBPF programs (needs clang)
	$(GO) generate ./...

.PHONY: test-bpf
test-bpf: ## Run eBPF tests against the running kernel (Linux, root)
	sudo -E env "PATH=$$PATH" TCPLENS_BPF_TESTS=1 $(GO) test -count=1 -v ./internal/bpf/...

.PHONY: e2e-standalone
e2e-standalone: build ## Run the standalone end-to-end test against the running kernel (Linux, root)
	sudo hack/e2e/standalone.sh $(BIN_DIR)/tcplens-agent

##@ End-to-end tests

E2E_CLUSTER        ?= tcplens-e2e
E2E_AGENT_IMAGE    ?= $(IMAGE):e2e
E2E_WORKLOAD_IMAGE ?= tcplens-e2e-workload:dev
E2E_GOARCH         ?= $(shell docker version --format '{{.Server.Arch}}' 2>/dev/null || $(GO) env GOARCH)

.PHONY: e2e-images
e2e-images: ## Build the agent and traffic generator images for the e2e tests
	$(MAKE) image TAG=e2e IMAGE=$(IMAGE)
	CGO_ENABLED=0 GOOS=linux GOARCH=$(E2E_GOARCH) $(GO) build -o test/e2e/workload/workload ./test/e2e/workload
	docker build -q -t $(E2E_WORKLOAD_IMAGE) test/e2e/workload

.PHONY: e2e
e2e: e2e-images ## Run the end-to-end tests on a new kind cluster (E2E_KEEP_CLUSTER=1 keeps it)
	E2E_CLUSTER=$(E2E_CLUSTER) E2E_AGENT_IMAGE=$(E2E_AGENT_IMAGE) E2E_WORKLOAD_IMAGE=$(E2E_WORKLOAD_IMAGE) \
		$(GO) test -tags e2e -count=1 -timeout 25m -v ./test/e2e/

##@ Benchmarks

BENCH_RATE     ?= 10000
BENCH_DURATION ?= 30
BENCH_MODE     ?= tcp
BENCH_AGENT_ARGS ?=

.PHONY: bench
bench: build ## Measure the agent's overhead under connection load (Linux, root)
	$(GO) build -o $(BIN_DIR)/load ./test/bench/load
	sudo MODE=$(BENCH_MODE) AGENT_ARGS="$(BENCH_AGENT_ARGS)" test/bench/run.sh $(BIN_DIR)/$(BINARY) $(BIN_DIR)/load $(BENCH_RATE) $(BENCH_DURATION)

.PHONY: docker-bench
docker-bench: ## Run the overhead benchmark inside a privileged builder container
	$(DOCKER_RUN) bash -c 'go build -o /tmp/tcplens-agent ./cmd/tcplens-agent && go build -o /tmp/load ./test/bench/load && \
		MODE=$(BENCH_MODE) AGENT_ARGS="$(BENCH_AGENT_ARGS)" test/bench/run.sh /tmp/tcplens-agent /tmp/load $(BENCH_RATE) $(BENCH_DURATION)'

##@ Docker (eBPF from macOS)

.PHONY: docker-builder
docker-builder: ## Build the eBPF builder image
	docker build -t $(BUILDER_IMAGE) hack/builder

.PHONY: docker-generate
docker-generate: ## Run `make generate` inside the builder image
	$(DOCKER_RUN) go generate ./...

.PHONY: docker-test-bpf
docker-test-bpf: ## Run eBPF tests inside a privileged builder container
	$(DOCKER_RUN) env TCPLENS_BPF_TESTS=1 go test -count=1 -v ./internal/bpf/...

.PHONY: docker-e2e-standalone
docker-e2e-standalone: ## Run the standalone end-to-end test inside a privileged builder container
	$(DOCKER_RUN) bash -c 'go build -o /tmp/tcplens-agent ./cmd/tcplens-agent && hack/e2e/standalone.sh /tmp/tcplens-agent'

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

IMAGE_ARGS = --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg DATE=$(DATE)

.PHONY: image
image: ## Build the container image for the current platform and load it into Docker
	docker buildx build $(IMAGE_ARGS) --load -t $(IMAGE):$(TAG) .

.PHONY: image-all
image-all: ## Build the container image for every platform in PLATFORMS (add PUSH=1 to push)
	docker buildx build $(IMAGE_ARGS) --platform $(subst $(space),$(comma),$(PLATFORMS)) \
		$(if $(PUSH),--push,--output type=cacheonly) -t $(IMAGE):$(TAG) .

.PHONY: clean
clean: ## Remove build output
	rm -rf $(BIN_DIR) dist coverage.out

##@ Deploy

CHART := deploy/helm/tcplens

.PHONY: helm-lint
helm-lint: ## Lint the Helm chart
	helm lint --strict $(CHART)

.PHONY: helm-test
helm-test: ## Run the Helm chart unit tests (needs the helm-unittest plugin)
	helm unittest $(CHART)

.PHONY: manifests
manifests: ## Copy the Grafana dashboard into the chart and render plain manifests into deploy/manifests
	@cp deploy/grafana/tcplens.json $(CHART)/dashboards/tcplens.json
	@mkdir -p deploy/manifests
	@{ echo "# Generated by \`make manifests\` from the Helm chart with default values. Do not edit."; \
	   echo "# kubectl apply -f deploy/manifests/tcplens.yaml"; \
	   echo "---"; \
	   echo "apiVersion: v1"; echo "kind: Namespace"; echo "metadata:"; echo "  name: tcplens"; \
	   echo "  labels:"; echo "    pod-security.kubernetes.io/enforce: privileged"; \
	   helm template tcplens $(CHART) --namespace tcplens; } > deploy/manifests/tcplens.yaml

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
