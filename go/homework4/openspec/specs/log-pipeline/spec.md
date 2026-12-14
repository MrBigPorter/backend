# log-pipeline Specification

## Purpose

让本地与生产以同一套可观测性 Compose 配置采集应用容器日志，集中存储到 Loki 并在 Grafana 查询，同时保证观测端口和凭据的暴露边界可控。

## Requirements

### Requirement: 共享可观测栈配置
系统 SHALL 只维护一份 `deploy/observability/compose.observability.yml`，定义 `loki`、`alloy`、`grafana`、`prometheus`、`alertmanager` 五个 profile 为 `observability` 的服务；根 `docker-compose.yml` 与 `deploy/compose.base.yml` MUST 通过 `include` 复用该文件，配置目录路径 MUST 由各包含方显式提供，不依赖默认相对路径行为。

#### Scenario: 根与部署组合均可解析
- **WHEN** 分别对根 compose 与 `deploy/` 的 base+prod 组合执行 `docker compose config --quiet`
- **THEN** 两条命令均退出 0，且解析结果都包含五个可观测服务和 profile `observability`

#### Scenario: 配置路径不随包含层级漂移
- **WHEN** 从仓库根或 `deploy/` 目录以任意工作目录执行 compose 命令
- **THEN** 各服务挂载的 Loki、Alloy、Prometheus、Alertmanager、Grafana 配置均指向实际存在的文件

### Requirement: 容器日志采集与过滤
系统 SHALL 通过 Alloy 从 Docker API 读取容器 stdout/stderr 并写入 Loki。Alloy MUST 只采集带 `blog_logs=api` 标签的 `api` 容器，不采集其它项目或其它服务的容器；写入 Loki 的日志 MUST 至少带 `service="api"`、`project`、`container` 标签。共享配置 MUST NOT 包含无认证的 Mailpit 服务。

#### Scenario: 只采集标记的 api 容器
- **WHEN** 同一 Docker 主机同时运行带与不带 `blog_logs=api` 标签的多个容器
- **THEN** Loki 中只出现 `{service="api"}` 的日志，其它容器日志不写入

#### Scenario: 日志字段可查询
- **WHEN** 应用以 JSON 格式输出一条访问日志
- **THEN** Loki 查询 `{service="api"}` 能取到该条日志，且可按 JSON 字段过滤 `status`、`request_id` 等字段

### Requirement: 日志保留与可视化
Loki MUST 使用单机文件存储并启用保留期 7 天的清理；Prometheus MUST 配置 15 天保留期；数据卷 MUST 在 `docker compose down` 后保留并在 `up` 后重新可用。Grafana MUST 预置 Loki 与 Prometheus 数据源，并预置包含 QPS、5xx 比例、p95、inflight、数据库连接池、日志量与最近 5xx 日志的看板。

#### Scenario: 重启后数据与看板保留
- **WHEN** 观测栈完成一次 `down` 再 `up`
- **THEN** Grafana 数据源与看板仍存在，已写入 Loki/Prometheus 卷的数据仍可查询

#### Scenario: 看板可查询核心指标
- **WHEN** 应用处理若干请求并产生日志后打开 Grafana 看板
- **THEN** QPS、5xx 比例、p95、inflight、数据库连接池与日志量面板均返回有效数据

### Requirement: 观测端口与凭据安全
所有可观测服务发布的宿主端口 MUST 只绑定 `127.0.0.1`（或显式回环地址），并 MUST 支持通过环境变量覆盖宿主端口以避免同机多环境冲突。生产共享配置 MUST NOT 将 api 的 `9091` 端口发布到宿主；Grafana 管理员密码 MUST 只来自 `GRAFANA_ADMIN_PASSWORD`，仓库与配置文件中 MUST NOT 出现真实密码或 SMTP 凭据。

#### Scenario: 端口仅本机可达
- **WHEN** 用 `docker compose config --format json` 检查根与部署组合的所有宿主观测端口
- **THEN** 每个发布端口的 `host_ip` 都是 `127.0.0.1`，没有 `0.0.0.0` 或空绑定

#### Scenario: 凭据不落入仓库
- **WHEN** 静态扫描观测配置与仓库文件
- **THEN** 不出现真实 SMTP 密码或 Grafana 密码字面量，Alertmanager 配置只引用环境变量

### Requirement: 本地容器化 api 与网络隔离
根 compose SHALL 提供 profile 为 `observability` 的 `api` 服务（构建 target `api`），使用容器内服务名连接 db/redis/kafka，以 JSON 日志运行并暴露回环端口 `127.0.0.1:8081:8080` 与 `127.0.0.1:9091:9091`。根与 deploy 均 MUST 声明独立的 `observability` 网络供观测服务访问 `api:9091`；`alertmanager` MUST 额外能访问 SMTP 出口。

#### Scenario: 本地日志链路与生产一致
- **WHEN** 启动本地 `observability` profile 的 api 与观测服务并访问业务接口
- **THEN** 请求日志经 Alloy 进入 Loki，`api` 的 `9091` 指标可被 Prometheus 抓取，且 db/redis/kafka 连接正常

#### Scenario: 观测网络不依赖默认网络
- **WHEN** 生产环境中 db/redis/kafka 只在 `internal` 网络、api 同时加入 `observability` 网络
- **THEN** Prometheus 能抓取 `api:9091`，但数据库等服务仍不暴露到观测宿主端口
