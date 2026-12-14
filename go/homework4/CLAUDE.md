# 项目约定（Claude Code 必须遵守）

- 任何新功能/变更：先在对应 `openspec/changes/<change>/tasks.md` 的「集成验收与对抗性反查」下新增 `### 测试矩阵`，再写实现或规划细节。
- 功能完成 = 代码 + 测试 + 矩阵 + 报告：新增/修改功能必须同时新增或更新测试；新增包必须有 `*_test.go`（`blog/smoke` 例外，只有 smoke 构建标签）。
- 矩阵固定七行：正例、反例、并发、异常故障、生命周期、数据量、安全。
- 每行状态只能是「覆盖」或「不适用」：
  - 覆盖：验证列写具体测试名、命令或 tasks 编号，不能只写「已测试」；已开工变更里的 `TestXxx` 必须真实存在。
  - 不适用：验证列写具体原因，不能留空或写「无」「N/A」「待补」。
- 提交前运行 `make check-matrix` 与 `make check-tests`；全量审计用 `make check-matrix ALL=1`。`make verify` = 矩阵门禁 + 包级测试门禁（`TEST_LOG` 非空时再核对测试报告）。
- 测试报告的数字只能由 `scripts/test-report-stats.sh <log>` 从日志生成；提交报告改动前跑 `make check-report TEST_LOG=<log>`，它要求统计块逐字一致、日志里的用例都出现、报告里的测试名都存在。
- 可选一次性启用 pre-commit：在 homework4 执行 `git config core.hooksPath "$(pwd)/.githooks"`（含 Swagger 文档自动重生成、矩阵检查与 `_test.go` 静态检查）。
- 规则细节见 `docs/adversarial-checklist.md` §0.5 与 `docs/testing.md` §5.7。
- 文档与规格用简体中文；助手写规划、文档与测试，产品代码由用户编写。
