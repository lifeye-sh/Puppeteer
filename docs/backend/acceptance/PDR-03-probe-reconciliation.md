# PDR-03 未知结果人工核对与占用解除

日期：2026-11-18。分支 dev；schema 126、能力版本 105、beta0.12 源码候选。未提交、发布或部署。

## 交付

- 仅对已过执行截止时间的 unknown 只读主机探测提供核对入口，保留原始状态、原因和请求。
- 当前项目维护者、资产权限与访问策略、密码/MFA、固定快照、明确核对确认及说明共同控制解除。
- 核对元数据、状态事件和审计在同一事务提交；幂等且不可覆盖。解除后允许新建探测，旧回执和旧运行不能重启或覆盖结果。
- 计划运行详情显示占用是否已解除、核对时间和按当前资产权限过滤的说明。表单成功、失败和取消均清除密码/口令。
- 升级、完整/控制面备份恢复保留核对记录与部分唯一索引语义；未核对 unknown 仍占用资产。

## 验证

`TestProjectProbeReconciliationAtomicity`：要求调用者事务；queued/running 及未到期 unknown 拒绝；说明、确认与摘要校验；审计失败全回滚；并发重复核对只产生一个事件和审计；拒绝说明覆盖；旧回执拒绝；新运行正常获得占用且后续竞争仍被拒绝；数据库完整性约束；恢复隔离保留已核对记录。

`TestProjectProbeReconciliationHTTP`：Origin、项目角色、非成员、资产撤权、错误密码、缺失/已消费 MFA、归档项目收尾、本人标记、详情/历史说明脱敏、审计不复制私密输入。专项测试通过。

`tests/project_release_migration_test.py`：110→126 升级，原记录核对字段默认空；完整与控制面 dump/restore 保留核对时间、人和说明；恢复后的活动资产索引允许新 queued 与已核对 unknown 共存，拒绝再次占用。133.563 秒通过。

以下验证通过：

```sh
go test ./internal/application -run 'TestProject|TestAgentProbeBinding|TestR11Maintenance|TestR11RestoreQuarantine|TestR16RestoreServices' -count=1
go test ./internal/modules/projectrelease ./internal/platform/projectrunner ./internal/modules/backup -count=1
go vet ./internal/modules/projectrelease ./internal/application ./internal/modules/backup
npx tsc --noEmit -p tsconfig.app.json
npx vite build --mode production --outDir .local/pdr/probe-review-build --logLevel warn
node scripts/version.mjs --check
git -c core.safecrlf=false diff --check
```

完整 application 回归 406.591 秒通过。前端构建仅有既有大块体积提示。浏览器在独立会话、临时后端及过期未知记录上验证：取消弹窗后说明、确认勾选、密码/MFA 均清空；填写说明并通过确认和密码校验后，状态仍显示结果未知，额外显示占用已人工解除、本人核对及保存的说明，旧运行开始/取消按钮禁用。密码输入已移除，页面无错误；控制台仅有既有 i18next zh 语言提示。临时测试还在数据库复核保存结果，443.099 秒通过，未向真实资产执行任何命令。

全局文档生成检查仍被既有 `Missing official default provenance: mail-enabled` 阻断；本轮另行检查 M19 二十张表的唯一所有权、新增端口及文档相对链接。临时浏览器页、Vite、后端、测试容器与构建输出在验收后清理。

## 边界

这是只读探测占用的人工处理，不代表远端已停止或探测成功，不自动重发，也不开放部署。Windows Agent 安装、运行事件历史及完整远端部署/回滚仍待完成。
