# syntax=docker/dockerfile:1

# ---- 1) React-Frontend (läuft nativ auf der Build-Plattform) ----
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
# vite.config.ts schreibt nach ../internal/web/dist
RUN npm run build

# ---- 2) Go-Binary (Cross-Compile, kein QEMU nötig) ----
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY --from=web /src/internal/web/dist internal/web/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/mailarchiv ./cmd/mailarchiv

# ---- 3) Minimales Runtime-Image ----
FROM alpine:3.21 AS certs
RUN apk add --no-cache ca-certificates

FROM scratch
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/mailarchiv /mailarchiv
ENV DATA_DIR=/data \
    LISTEN_ADDR=:8080 \
    MEM_LIMIT_MB=64
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/mailarchiv", "healthcheck"]
ENTRYPOINT ["/mailarchiv"]
