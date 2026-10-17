FROM node:22-alpine AS frontend
WORKDIR /src/web
RUN npm install --global pnpm@10.34.7
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:1.27.2-alpine AS backend
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=frontend /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/controller ./cmd/controller \
    && CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/agent ./cmd/agent

FROM alpine:3.23 AS runtime
RUN apk add --no-cache ca-certificates \
    && addgroup -g 65532 nra \
    && adduser -D -u 65532 -G nra nra \
    && mkdir -p /var/lib/nra \
    && chown nra:nra /var/lib/nra
USER 65532:65532
WORKDIR /var/lib/nra

FROM runtime AS controller
COPY --from=backend /out/controller /usr/local/bin/nra-controller
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=20s --retries=5 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/readyz || exit 1
ENTRYPOINT ["/usr/local/bin/nra-controller"]

FROM runtime AS agent
COPY --from=backend /out/agent /usr/local/bin/nra-agent
ENTRYPOINT ["/usr/local/bin/nra-agent"]
