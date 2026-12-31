.PHONY: up down prod-up prod-down deps dev build test tidy package-ext

up:
	docker compose up --build -d

down:
	docker compose down

prod-up:
	docker compose --env-file .env.prod -f docker-compose.prod.yml up -d --build

prod-down:
	docker compose --env-file .env.prod -f docker-compose.prod.yml down

deps:
	docker compose up -d postgres redis

dev:
	go run ./cmd/server

build:
	go build -o bin/godriving ./cmd/server

test:
	go test -v -race ./...

tidy:
	go mod tidy

# Usage: make package-ext PUBLIC_URL=https://twojadomena.pl
package-ext:
	./scripts/package-extension.sh "$(PUBLIC_URL)"
