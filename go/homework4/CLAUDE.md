# 项目约定（Claude Code 必须遵守）

- 任何新功能/变更：先在对应 `openspec/changes/<change>/tasks.md` 的「集成验收与对抗性反查」下新增 `### 测试矩阵`，再写实现或规划细节。
- 矩阵固定七行：正例、反例、并发、异常故障、生命周期、数据量、安全。
- 每行状态只能是「覆盖」或「不适用」：
  - 覆盖：验证列写具体测试名、命令或 tasks 编号，不能只写「已测试」。
  - 不适用：验证列写具体原因，不能留空或写「无」「N/A」「待补」。
- 提交前运行 `make check-matrix`；全量审计用 `make check-matrix ALL=1`；`make verify` = 矩阵门禁 + `make test`。
- 可选一次性启用 pre-commit：在 homework4 执行 `git config core.hooksPath "$(pwd)/.githooks"`。
- 规则细节见 `docs/adversarial-checklist.md` §0.5。
- 文档与规格用简体中文；助手写规划、文档与测试，产品代码由用户编写。
