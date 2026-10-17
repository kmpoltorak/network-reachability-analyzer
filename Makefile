.PHONY: web build test check format

web:
	cd web && corepack pnpm install --frozen-lockfile && corepack pnpm build

build: web
	go build -trimpath -o bin/controller ./cmd/controller
	go build -trimpath -o bin/agent ./cmd/agent
	go build -trimpath -o bin/loadgen ./cmd/loadgen

test:
	go test -race ./...
	cd web && corepack pnpm test

check:
	go vet ./...
	cd web && corepack pnpm format:check

format:
	gofmt -w cmd internal tests web/embed.go
	cd web && corepack pnpm format
