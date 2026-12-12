.PHONY: build web test dev
build: web
	mkdir -p bin
	go build -o bin/relay ./cmd/relay
web:
	cd web && npm ci && npm run build
test:
	go test ./...
dev:
	./scripts/dev.sh
