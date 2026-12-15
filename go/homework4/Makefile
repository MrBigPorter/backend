.PHONY: migrate-up migrate-down migrate-version migrate-force db-drill seed-large test test-unit bench bench-profile check-matrix check-tests check-report verify mutation kafka-up kafka-topics worker outbox-relay mail-worker mailpit swagger observability-config

N ?= 1
V ?= 0
ALL ?= 0
TEST_FLAGS ?=
TEST_LOG ?=
COUNT ?= 3
BENCHTIME ?= 1s
PROFILE ?= cpu
TARGET ?= BenchmarkGetPost

migrate-up:
	go run ./cmd/migrate up

migrate-down:
	go run ./cmd/migrate down $(N)

migrate-version:
	go run ./cmd/migrate version

migrate-force:
	go run ./cmd/migrate force $(V)

# 000005 迁移演练：造数 → 迁移计时 → 注入失败 → 恢复 → 验收。
# 只对独立演练库执行（默认 blog_mig005），可用 DRILL_DATABASE_URL 覆盖。
db-drill:
	bash scripts/db-drill.sh

# 造 10 万文章 + 20 万评论，供分页/搜索/热门/索引验证。
# 只对独立测试库执行，必须显式给 SEED_DATABASE_URL。
seed-large:
	@test -n "$(SEED_DATABASE_URL)" || (echo "SEED_DATABASE_URL 未设置；请指向独立测试库 blog_test" >&2; exit 1)
	bash scripts/seed-large.sh "$(SEED_DATABASE_URL)" $(if $(POSTS),$(POSTS),100000) $(if $(COMMENTS),$(COMMENTS),200000)

test:
	@test -n "$(TEST_DATABASE_URL)" || (echo "TEST_DATABASE_URL 未设置，数据库用例会全部 skip；请指向独立测试库 blog_test" >&2; exit 1)
	go test -race -count=1 $(TEST_FLAGS) ./...

# 不依赖数据库的单元测试入口
test-unit:
	go test -race -count=1 ./config ./pkg/...

# 压测基线：只使用独立测试库 TEST_DATABASE_URL（库名需以 _test 结尾）。
# 按需执行，不加入 verify/CI；产物写入被忽略的 tmp/bench/。
bench:
	TEST_DATABASE_URL="$(TEST_DATABASE_URL)" COUNT="$(COUNT)" BENCHTIME="$(BENCHTIME)" bash scripts/bench-baseline.sh

# 按需 pprof 采样：PROFILE=cpu|heap|block|mutex，TARGET=BenchmarkGetPost|BenchmarkCreateComment。
bench-profile:
	TEST_DATABASE_URL="$(TEST_DATABASE_URL)" PROFILE="$(PROFILE)" TARGET="$(TARGET)" BENCHTIME="$(BENCHTIME)" bash scripts/bench-profile.sh

# 测试矩阵门禁：默认只查暂存区，ALL=1 查所有活动变更。
# 不并入 test，保持 Go 测试语义，避免未写矩阵时阻断 TDD。
check-matrix:
	@if [ "$(ALL)" = "1" ]; then \
		./scripts/check-test-matrix.sh --all; \
	else \
		./scripts/check-test-matrix.sh --staged; \
	fi

# 包级测试门禁：每个包必须有测试，覆盖率不能是 0.0%，service ≥ 70%。
check-tests:
	./scripts/check-package-tests.sh

# 测试报告核对：报告统计块必须与日志一致，跑过的用例不能漏写，测试名必须存在。
check-report:
	@test -n "$(TEST_LOG)" || (echo "TEST_LOG 未设置；请指向一次 go test -v 的完整日志" >&2; exit 1)
	./scripts/check-test-report.sh docs/test-report.md "$(TEST_LOG)"

# 提交前自检：矩阵 + 包级测试门禁；给了 TEST_LOG 时再核对测试报告。
verify: check-matrix check-tests
	@if [ -n "$(TEST_LOG)" ]; then \
		./scripts/check-test-report.sh docs/test-report.md "$(TEST_LOG)"; \
	fi

# mutation 抽检：默认只跑 ./repository，需要独立测试库。按需执行，不并入 verify。
# 例：make mutation PKG=./repository THRESHOLD=80
mutation:
	PKG="$(PKG)" TIMEOUT="$(TIMEOUT)" WORKERS="$(WORKERS)" THRESHOLD="$(THRESHOLD)" REPORT_DIR="$(REPORT_DIR)" bash scripts/mutation-check.sh

# 起单节点 Kafka，并同步建好业务 topic（转码与邮件各一对）再返回。
kafka-up:
	docker compose up -d --wait kafka
	docker compose run --rm kafka-init

# 只列业务 topic，隐藏 __consumer_offsets 等内部 topic。
kafka-topics:
	docker compose exec -T kafka /opt/kafka/bin/kafka-topics.sh \
		--bootstrap-server localhost:9092 --list | grep -v '^__'

# 构建并后台启动；这两个进程会一直跑，日志用 docker compose logs 看。
worker:
	docker compose up -d --build transcode-worker

outbox-relay:
	docker compose up -d --build outbox-relay

# 邮件链路：Mailpit（收信 UI :8025）+ mail-worker。先 make kafka-up 建好 topic。
mail-worker:
	docker compose up -d --build mailpit mail-worker

mailpit:
	docker compose up -d mailpit

# 重新生成 Swagger 文档到 docs/swagger/；swag 版本由 go.mod 的 tool 项钉死。
swagger:
	go tool swag init -g main.go -o docs/swagger --parseInternal

# 观测配置静态校验：根/deploy compose、端口、告警规则、保留期与数据源。不启动容器。
observability-config:
	bash scripts/check-observability-config.sh

# 日志缓冲演练栈静态校验：解析 deploy/log-pipeline compose/Vector/Kafka/Loki/Grafana 配置，不启动容器。
log-pipeline-config:
	bash scripts/check-log-pipeline-config.sh

# 日志缓冲演练配置负例：只改临时副本，验证静态校验能拦截错误配置。
log-pipeline-test-config:
	bash scripts/test-log-pipeline-config.sh

# 日志缓冲演练脚本自测：生成器与离线校验脚本逻辑。
log-pipeline-test-scripts:
	PYTHONDONTWRITEBYTECODE=1 python3 -m unittest deploy/log-pipeline/generator/test_generate_logs.py -v
	PYTHONDONTWRITEBYTECODE=1 python3 scripts/log-pipeline/test_verify_offline.py -v

# 隔离日志缓冲演练（D0–D5）；STAGE=d0..d5 或留空跑全流程。
# 只操作 Compose 项目 blog-log-pipeline，不自动清理或删除共享资源。
log-pipeline-drill:
	bash scripts/log-pipeline/run_drill.sh $(STAGE)
