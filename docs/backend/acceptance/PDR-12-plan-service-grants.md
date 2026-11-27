# PDR-12 授权 OAuth 服务客户端申请生产草案

项目所有者可以授权一个 OAuth 客户端，为指定的测试或预发布来源计划和生产部署单元申请晋级草案。相同客户端在其他项目或其他生产单元上的访问需要单独授权。生产审批和部署沿用发布中心原有流程。

## 配置授权

1. 在实例的 OAuth 管理中启用服务端，准备一个已启用的机密客户端，允许 `client_credentials` 和 `service` 作用域。将客户端 ID 提供给项目所有者，将客户端密钥保存在调用方的凭据库。
2. 打开「我的项目 → 配置 → 服务客户端授权 → 新建授权」。填写授权名称和客户端 ID，选择来源计划与生产部署单元。配置页会固定目标快照。
3. 在「授权详情」复制 POST 地址。项目归档后仍可撤销已有授权。备份恢复隔离会撤销旧授权，已有回执保留用于追溯。

## 服务调用

通过 HTTPS 向 `POST /api/oidc/server/token` 发送 HTTP Basic 客户端认证，以 `application/x-www-form-urlencoded` 提交 `grant_type=client_credentials&scope=service`。使用响应中的访问令牌调用授权详情给出的地址。每个新事件使用一个小写 UUID，网络重试沿用相同 UUID。

```http
POST /api/project-service-grants/{grantId}/drafts HTTP/1.1
Authorization: Bearer <access_token>
Content-Type: application/json

{"idempotencyKey":"fce648de-4a7e-4368-9ceb-9f474cb6fb6d"}
```

首次成功会返回 `planId` 和 `replayed: false`，重复调用返回同一草案和 `replayed: true`。已删除草案对应的事件仍为已消费。服务端使用令牌所属客户端的身份识别授权，并按委托人的当前权限和调用方 IP 重新检查两端资产。当前修订缺少成功回执、配置漂移或已存在相同晋级时，可在发布中心核对冲突原因。成功审计同时关联客户端、委托人、授权、请求与草案。

项目管理接口位于 `/api/projects/{id}/plan-service-grants`。GET 列出授权，POST 创建。撤销使用 `POST /api/projects/{id}/plan-service-grants/{grantId}/revoke` 并提交当前 `version`。

## 验收

隔离 PostgreSQL 与 Linux TLS Agent 提供已验证的源制品。测试使用实例自身的 OAuth 接口注册客户端、签发访问令牌，调用草案接口并核对一次成功审计、一个草案、零生产运行和零审批记录。还覆盖客户端不匹配、用户访问令牌、会话、资产 IP 策略、停用及撤销。两份授权向不同生产单元投递同一 UUID 时分别取得各自的草案，删除其中一份草案后各自的已消费回执仍可区分。[服务调用验收](../../../backend/internal/application/project_service_grant_draft_linux_test.go) · [管理与幂等验收](../../../backend/internal/application/project_plan_service_grants_linux_test.go)

Edge 使用真实前端和模拟 HTTP 接口验证 UUID 输入、来源筛选、归档撤销、版本冲突和角色降级。完整与控制面备份均核对服务客户端授权及草案回执。[迁移与恢复测试](../../../tests/project_release_migration_test.py)
