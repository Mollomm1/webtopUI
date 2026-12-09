# syntax=docker/dockerfile:1.7
# Multi-arch build: the web and Go stages run on the build platform and
# cross-compile, so `docker buildx build --platform linux/amd64,linux/arm64`
# needs no emulation.

FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY api/openapi.yaml /src/api/openapi.yaml
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -tags embedui -ldflags "-s -w -X main.version=${VERSION}" -o /out/webtopui ./cmd/webtopui

# distroless/static has CA certificates and tzdata, and nothing else.
# The manager talks to the Docker socket, which is root-equivalent anyway, so
# it runs as root inside its container (like other Docker orchestrators).
FROM gcr.io/distroless/static-debian12
ARG VERSION=dev
LABEL org.opencontainers.image.title="webtopUI" \
      org.opencontainers.image.description="Kasm-style orchestrator for linuxserver/webtop and Selkies desktops" \
      org.opencontainers.image.licenses="WTFPL" \
      org.opencontainers.image.version="${VERSION}"
COPY --from=build /out/webtopui /usr/local/bin/webtopui
ENV WEBTOPUI_DATA_DIR=/data
VOLUME /data
# 8080: dashboard, API and gateway; 8444: host agents (mutual TLS).
EXPOSE 8080 8444
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s CMD ["/usr/local/bin/webtopui", "-healthcheck"]
ENTRYPOINT ["/usr/local/bin/webtopui"]
