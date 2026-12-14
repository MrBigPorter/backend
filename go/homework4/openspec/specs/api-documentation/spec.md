# api-documentation Specification

## Purpose
为对外 HTTP 接口提供可浏览、可交互且与代码同步的接口文档，并通过配置控制生产环境的可见性，避免文档漂移或意外暴露管理端接口说明。

## Requirements

### Requirement: 接口文档托管

启用文档时，系统 SHALL 在 `/swagger/index.html` 提供可交互的 API 文档页面，并在 `/swagger/doc.json` 提供可解析的 OpenAPI 描述。文档 MUST 覆盖所有公开接口、管理端接口与文件上传接口的请求与响应契约。

#### Scenario: 访问文档页面

- **WHEN** 文档开关开启，客户端请求 `GET /swagger/index.html`
- **THEN** 返回 `200` 与可浏览的接口文档页面

#### Scenario: 获取 OpenAPI 描述

- **WHEN** 文档开关开启，客户端请求 `GET /swagger/doc.json`
- **THEN** 返回合法 JSON，且包含公开、管理端与上传接口路径

#### Scenario: 文档不含敏感信息

- **WHEN** 检查生成的 OpenAPI 描述
- **THEN** 不包含示例真实密钥、验证 token、密码或个人数据

### Requirement: 文档开关与生产默认隐藏

文档可见性 MUST 由配置项 `swagger_enabled` 控制：开发与测试配置默认开启，生产配置默认关闭。关闭时文档页面与描述文件 MUST 返回 `404`，不得重定向到其他页面。

#### Scenario: 关闭时不可访问

- **WHEN** 文档开关关闭，客户端请求 `/swagger/index.html` 或 `/swagger/doc.json`
- **THEN** 两者均返回 `404`

#### Scenario: 开发配置默认开启

- **WHEN** 使用开发配置启动且未显式覆盖 `swagger_enabled`
- **THEN** 文档页面返回 `200`

#### Scenario: 生产配置默认关闭

- **WHEN** 使用生产配置启动且未显式覆盖 `swagger_enabled`
- **THEN** 文档页面返回 `404`

### Requirement: 文档生成与代码同步

仓库 MUST 提供固定命令重新生成接口文档，生成结果 MUST 是可重复的静态文件；CI MUST 检查重新生成后工作区无差异，防止接口改动而文档未更新。

#### Scenario: 重新生成无差异

- **WHEN** 在代码未改动时执行文档生成命令
- **THEN** 命令成功退出且仓库中的生成文件无改动

#### Scenario: 文档漂移被拦截

- **WHEN** handler 注解已更新但未重新生成文档就提交
- **THEN** CI 检测到生成文件与命令输出不一致并失败
