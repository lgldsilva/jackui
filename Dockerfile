# The build stages run on the BUILDER's platform ($BUILDPLATFORM) and
# cross-compile: the frontend bundle is platform-independent and Go is pure Go
# (no C toolchain in the image, so cgo was already off), so a multi-arch build
# no longer runs npm and `go build` under QEMU. Only the final stage is
# per-platform (its package manager must install the target's ffmpeg).

# Stage 1: Build frontend
FROM --platform=$BUILDPLATFORM node:24-alpine@sha256:116b800c3754b440ee0aa3ed2f20f5bf3d99a554bfd9adeea09ea8017f6e85f5 AS frontend


WORKDIR /app/web

COPY web/package.json web/package-lock.json* ./
RUN npm ci --ignore-scripts

COPY web/ ./


ARG BUILD_TIMESTAMP
RUN echo "Build at $BUILD_TIMESTAMP" && npm run build
# Output goes to /app/ui/dist (configured in vite.config.ts)

# Stage 2: Build backend
FROM --platform=$BUILDPLATFORM golang:1.27.4-alpine3.24@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS backend
ENV GOTOOLCHAIN=auto

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY ui/ ./ui/
COPY --from=frontend /app/ui/dist ./ui/dist

# Build metadata injected into internal/version (served by GET /status). The
# build runs from a tree WITHOUT .git, so the commit arrives as a build-arg
# (CI passes $GIT_COMMIT; the Makefile passes `git rev-parse HEAD`).
ARG GIT_COMMIT=unknown
ARG BUILD_TIMESTAMP=unknown
ARG APP_VERSION=dev
# Set by BuildKit from --platform: the binary is built for the image's
# platform. Without these ARG lines they are empty and an arm64 image would
# silently ship an amd64 binary, hence the guard and the check of the result.
ARG TARGETOS
ARG TARGETARCH
# go mod verify: defence in depth, re-checks the module cache (possibly
# restored from the layer cache) for changes since download.
RUN test -n "$TARGETOS" && test -n "$TARGETARCH" && \
    go mod verify && \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags "-s -w \
      -X github.com/lgldsilva/jackui/internal/version.Commit=${GIT_COMMIT} \
      -X github.com/lgldsilva/jackui/internal/version.BuildTime=${BUILD_TIMESTAMP} \
      -X github.com/lgldsilva/jackui/internal/version.Version=${APP_VERSION}" \
      -o jackui ./cmd/server && \
    go version -m jackui | grep -Eq "^[[:space:]]+build[[:space:]]+GOARCH=${TARGETARCH}\$" && \
    go version -m jackui | grep -Eq "^[[:space:]]+build[[:space:]]+CGO_ENABLED=0\$"

# Stage 3: Final image
FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS runtime

RUN apk add --no-cache ca-certificates ffmpeg libheif-tools tzdata && \
    addgroup -g 1000 jackui && \
    adduser -u 1000 -G jackui -h /app -s /bin/sh -D jackui

WORKDIR /app
COPY --from=backend /app/jackui .

# Transfer ownership of execution folder to the unprivileged user
RUN chown -R jackui:jackui /app

USER jackui

EXPOSE 8989

HEALTHCHECK --interval=30s --timeout=10s --start-period=15s --retries=3 \
  CMD ["/app/jackui", "healthcheck"]

ENTRYPOINT ["./jackui"]
