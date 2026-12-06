# syntax=docker/dockerfile:1
#
# Container image of the tcplens agent. The eBPF objects are generated and committed, so the
# build needs only Go; it cross-compiles on the build platform for every target platform:
#
#   docker buildx build --platform linux/amd64,linux/arm64 -t ghcr.io/mehdi124/tcplens:dev .

ARG GO_VERSION=1.26

FROM --platform=$BUILDPLATFORM golang:${GO_VERSION} AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w \
        -X github.com/mehdi124/tcplens/internal/version.Version=${VERSION} \
        -X github.com/mehdi124/tcplens/internal/version.Commit=${COMMIT} \
        -X github.com/mehdi124/tcplens/internal/version.Date=${DATE}" \
      -o /out/tcplens-agent ./cmd/tcplens-agent

# The agent runs as root with only CAP_BPF, CAP_PERFMON and CAP_SYS_RESOURCE (set by the Helm
# chart); distroless/static has no shell or package manager.
FROM gcr.io/distroless/static-debian12:latest
ARG VERSION=dev
LABEL org.opencontainers.image.title="tcplens" \
      org.opencontainers.image.description="eBPF TCP latency and retransmit metrics for every Kubernetes pod" \
      org.opencontainers.image.source="https://github.com/mehdi124/tcplens" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="${VERSION}"
COPY --from=build /out/tcplens-agent /usr/bin/tcplens-agent
EXPOSE 9890
ENTRYPOINT ["/usr/bin/tcplens-agent"]
