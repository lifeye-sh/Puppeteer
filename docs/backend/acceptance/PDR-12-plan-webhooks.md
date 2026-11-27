# PDR-12 用签名 Webhook 申请生产晋级草案

项目所有者可以把一个测试或预发布计划绑定到一个生产部署单元，让 CI 在发布验证通过后申请生产草案。回调使用该规则固定的制品、配置和项目密钥版本。生产预检、审批与执行仍由原发布流程处理。

## 从 CI 投递

1. 准备同一项目内的源计划和匹配的生产部署单元。在项目密钥中建立签名用密钥，把相同的值保存在 CI 凭据库。签名按原值的 UTF-8 字节计算，长度至少 32 字节。
2. 打开「我的项目 → 配置 → 发布计划 Webhook → 新建 Webhook」，选择生产单元、源计划及签名密钥版本。从「接入说明」复制投递地址，确保 CI 可以通过 HTTPS 访问这个地址。
3. 在 CI 中将密钥映射到环境变量 `NT_PLAN_WEBHOOK_SECRET`，以 `HOOK_URL` 传入投递地址，以 `DELIVERY_ID` 传入本次事件的小写 UUID。同一事件重试时复用这个 UUID。

   ```sh
   python scripts/project-release/send-plan-webhook.py "$HOOK_URL" "$DELIVERY_ID"
   ```

   使用内部 CA 时可加 `--ca-file /path/to/ca.pem`。脚本校验服务器证书，成功后输出 `planId` 和 `replayed`。CI 可以记录这两个字段。首次创建返回 `replayed=false`，重复投递返回同一计划和 `replayed=true`。

4. 在生产单元的发布计划中核对该草案，然后按生产环境策略申请审批。轮换密钥时使用新的规则名和新密钥版本创建规则，将 CI 切到新地址并停用旧规则。归档期间可停用已有规则。备份恢复后须重新配置有效规则。

## 签名协议

向 `POST /api/project-hooks/{hookId}/deliver` 发送 `Content-Type: application/json`，请求体为 `{"event":"promote"}`。附加以下请求头。

| 请求头 | 值 |
|---|---|
| `X-NT-Delivery` | 同一规则下的事件 UUID |
| `X-NT-Timestamp` | 当前 Unix 秒，服务端接受五分钟以内的时钟偏差 |
| `X-NT-Signature` | `sha256=` 后接 HMAC-SHA256 的小写十六进制值 |

使用固定版本的项目密钥，对下列内容按顺序签名。前四行均以单个 LF 字节结尾。最后追加实际发送的原始请求体字节。重试可更新请求时间及签名，同时保留最初的事件 ID 和请求体。

```text
pdr-plan-v1
<hookId>
<deliveryId>
<timestamp>
<raw request body>
```

创建草案时服务端重新检查所有者权限、项目状态、固定配置和源计划成功回执。资产的访问策略按发送端 IP 检查。源计划尚未完成时可先注册规则，待源目标全部通过再投递。配置已变化时应核对新目标再注册规则。首次成功投递将草案、回执和审计一同提交。网络超时后，CI 可重发原事件。如果操作员已删除该草案，重发会返回 HTTP 409，事件继续保留为已消费。

## 验收

- GitHub Actions 的成功构建经本地中继投递，Jenkins 作业在内网直接投递。两条路径使用同一份已在测试环境成功发布的制品，各创建一份生产草案，重发原事件均返回原草案。源运行、制品摘要、作业标识和服务端计数见[上游实测记录](PDR-12-upstream-promotion.md)。
- 真实 PostgreSQL 和 Linux TLS Agent 完成源计划文件发布。随后通过实际 HTTP 路由并发投递同一事件，产出一份生产草案、一条回执及一条成功审计，生产环境仍需独立审批。[后端集成测试](../../../backend/internal/application/project_plan_hooks_linux_test.go)
- 验证失效签名、固定密钥版本、停用用户、维护模式、归档期间撤销、删除草案后重发及控制面恢复隔离。备份迁移用例核对完整和控制面两种恢复后的绑定及历史回执。[迁移与恢复测试](../../../tests/project_release_migration_test.py)
- Edge 使用真实配置页和前端 API 客户端连接模拟 HTTP 接口，覆盖规则创建、来源筛选、签名说明、并发版本冲突、归档停用及撤权。CI 脚本通过独立回环 HTTPS 接收器验签，重复投递使用同一 UUID。客户端拒绝明文 HTTP 和无效证书，且不会向重定向目标转发签名。

[CI 投递脚本](../../../scripts/project-release/send-plan-webhook.py) · [源计划与晋级要求](PDR-12-plan-promotion.md)
