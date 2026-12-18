# One file, two runtime targets: admin and api (the default, last). Build one with
#   docker build --target <name> -t <image> api-go
# The api target does not depend on Node; only the admin target builds the admin assets.
ARG GO_VERSION=1.27.4
ARG NODE_VERSION=26.13.1

FROM golang:${GO_VERSION}-alpine AS go-base
RUN apk add --no-cache git ca-certificates
WORKDIR /build
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY . .

# Admin assets (DataTables, jQuery, Tiptap). npm ci --ignore-scripts uses the committed lockfile and runs no install
# scripts; npm run build writes assets/vendor, which the admin binary embeds.
FROM node:${NODE_VERSION}-alpine AS admin-assets
WORKDIR /src
COPY internal/admin/package.json internal/admin/package-lock.json ./
RUN npm ci --ignore-scripts
COPY internal/admin/ ./
RUN npm run build

FROM go-base AS build-admin
COPY --from=admin-assets /src/assets/vendor ./internal/admin/assets/vendor
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -tags nodynamic -ldflags="-s -w" -o /out/admin ./cmd/admin

FROM go-base AS build-api
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -tags nodynamic -ldflags="-s -w" -o /out/api-go ./cmd/api

FROM alpine:3.24 AS admin
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build-admin /out/admin /usr/local/bin/admin
ENV ADMIN_LISTEN=0.0.0.0:8082
EXPOSE 8082
CMD ["admin", "serve"]

# Default target: the public API. It applies pending migrations at start.
FROM alpine:3.24 AS api
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build-api /out/api-go /usr/local/bin/api-go
# config.yaml is read from the working directory or /etc/api-go; environment variables override it.
COPY --from=go-base /build/config.yaml /etc/api-go/config.yaml
WORKDIR /etc/api-go
EXPOSE 8081
CMD ["api-go"]
