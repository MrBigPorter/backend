.PHONY: migrate-up migrate-down migrate-version migrate-force test test-unit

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
	@test -n "$(TEST_DATABASE_URL)" || (echo "TEST_DATABASE_URL 未设置，数据库用例会全部 skip；请指向独立测试库 blog_test" >&2; exit 1)
	go test -race -count=1 ./...

# 不依赖数据库的单元测试入口
test-unit:
	go test -race -count=1 ./config ./pkg/...
