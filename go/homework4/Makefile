.PHONY: migrate-up migrate-down migrate-version migrate-force test

N ?= 1
V ?= 0

migrate-up:
	go run ./cmd/migrate up

migrate-down:
	go run ./cmd/migrate down $(N)

migrate-version:
	go run ./cmd/migrate version

migrate-force:
	go run ./cmd/migrate force $(V)

test:
	go test -race ./...
