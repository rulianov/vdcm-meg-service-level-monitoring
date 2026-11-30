# Builds the monitor image from source: the web UI, then the Go binary with the UI embedded, then a small runtime.
# Used for Kubernetes (deploy/kubernetes). The lab Compose stack uses deploy/compose/Dockerfile.prebuilt instead,
# which only wraps a binary built on the developer's machine.
#
#   docker build -f deploy/docker/Dockerfile -t registry.example.com/vdcm-monitor:1.0.0 --build-arg VERSION=1.0.0 .
#   docker buildx build --platform linux/amd64,linux/arm64 ... (multi-architecture: the build is pure Go, CGO off)
#
# Run it from the repository root: the build context is the whole repository (see .dockerignore).
ARG NODE_VERSION=24
ARG GO_VERSION=1.27

FROM node:${NODE_VERSION}-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:${GO_VERSION}-alpine AS build
ARG VERSION=dev
ARG TARGETOS=linux
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# The Go binary embeds the UI from internal/webui/dist (the Makefile's `web` target does the same copy).
RUN rm -rf internal/webui/dist && mkdir -p internal/webui/dist
COPY --from=web /src/web/dist/ internal/webui/dist/
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH:-amd64} go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" -o /out/vdcm-monitor ./cmd/vdcm-monitor

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S -g 10001 vdcm && adduser -S -u 10001 -G vdcm -H -s /sbin/nologin vdcm \
 && install -d -o 10001 -g 10001 -m 700 /var/lib/vdcm-monitor/tls
COPY --from=build /out/vdcm-monitor /usr/local/bin/vdcm-monitor
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/vdcm-monitor"]
