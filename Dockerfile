# Cross-compile natively on the build host (e.g. arm64) to the target arch.
# Base images are pinned by digest so Dependabot (docker ecosystem) can bump them.
# Go's tag names the patch release: Dependabot drops a new digest under a tag whose pull request was once closed.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS build
WORKDIR /src
# Modules stay in this layer (not a cache mount) so the registry/GHA layer cache
# restores them across CI runs; the compile cache below only helps local rebuilds.
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
ARG TARGETOS TARGETARCH VERSION=dev
# No -s: without the symbol table govulncheck reports every vulnerability of a module, called or not.
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-w -X main.version=${VERSION}" -o /immich-exporter ./cmd/immich-exporter

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
COPY --from=build /immich-exporter /immich-exporter
EXPOSE 8000
USER 65532:65532
ENTRYPOINT ["/immich-exporter"]
