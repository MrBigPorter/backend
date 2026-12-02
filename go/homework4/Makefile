.PHONY: migrate-up migrate-down migrate-version migrate-force test test-unit check-matrix verify

N ?= 1
V ?= 0
ALL ?= 0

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

# 测试矩阵门禁：默认只查暂存区，ALL=1 查所有活动变更。
# 不并入 test，保持 Go 测试语义，避免未写矩阵时阻断 TDD。
check-matrix:
	@if [ "$(ALL)" = "1" ]; then \
		./scripts/check-test-matrix.sh --all; \
	else \
		./scripts/check-test-matrix.sh --staged; \
	fi

# 提交前自检：矩阵 + 完整 Go 测试
verify: check-matrix test
