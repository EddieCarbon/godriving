.PHONY: up down dev build test tidy

up:
	docker compose up --build -d

down:
	docker compose down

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
