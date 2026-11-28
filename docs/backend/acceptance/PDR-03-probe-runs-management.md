# PDR-03 用户只读探测运行管理

日期：2026-11-18。分支：dev。schema 125，能力版本 104，beta0.12 源码候选；未提交、发布或部署。

## 交付范围

- 计划内创建单目标 queued 记录，固定快照摘要和 UUID 幂等标识；创建不会发送请求。
- 原发起人显式开始探测，通过已有受认证 Agent 通道采集真实主机事实。发送前提交，最大 15 秒同步请求，发送后失败保留 unknown 占用，无自动重试。
- queued 取消释放占用；running 停止等待转 unknown，保留占用，不断言远端停止。归档和资产撤权不妨碍维护者安全清理。
- 按计划分页历史（每页 25 条）与单条详情。当前项目角色、资产权限和访问策略共同控制可见性；撤权隐藏资产身份与历史证据。内部请求、设备身份、令牌和回执绑定不进入浏览器 DTO。
- 计划详情页面提供目标选择、创建、显式开始、取消、状态和证据查看，每 5 秒刷新，错误时禁用不安全操作。创建响应不明时在当前面板内保留相同目标的幂等意图。
- 新能力 projects.probes / readonly-host-probe-v1；projects.deploy 仍不可用。成功只代表采集完成，不是部署就绪。

## 已验证

`TestProjectProbesHTTP`：Origin 拒绝、重复创建同一记录、变更意图冲突、活动资产互斥、无绑定时不发送、真实 TLS Agent 完成、完成后不可再执行、任意命令字段拒绝、敏感绑定不出现在响应、禁止缓存、27 条历史分页无重复、非法页号拒绝。

`TestProjectProbesHTTPPermissionsAndCleanup`：查看者不能创建/取消、维护者无资产权限不能创建、非成员不可查看、授权后可读证据、撤权后列表和详情隐藏证据、归档后的维护者可停止等待、unknown 保留占用、移除成员后禁止读取。

以下通过：

```sh
go test ./internal/application -run 'TestProject|TestAgentProbeBinding|TestR11Maintenance|TestR11RestoreQuarantine|TestR16RestoreServices' -count=1
go test ./internal/modules/projectrelease ./internal/platform/projectrunner ./internal/modules/backup -count=1
go vet ./internal/modules/projectrelease ./internal/application ./internal/modules/backup
npx tsc --noEmit -p tsconfig.app.json
npx vite build --mode production --outDir .local/pdr/probe-runs-build --logLevel warn
node scripts/version.mjs --check
git -c core.safecrlf=false diff --check
```

后端使用独立 PostgreSQL 18 测试容器和临时 schema。完整 application 回归 236.342 秒通过。前端构建仅有既有大块体积提示。M19 二十张表的唯一所有权、新增端口及文档相对链接检查通过。全局文档生成检查仍被既有 `Missing official default provenance: mail-enabled` 阻断。

浏览器在独立会话及临时测试后端完成：选择计划目标 → 创建待开始记录 → 手动开始 → 真实 TLS Agent 回执 → 显示 linux/amd64 与实际服务管理器探测结果；完成后开始/取消按钮禁用。再次创建并确认发送前取消，显示已取消、无开始时间、原因发送前取消。页面无错误，控制台仅有既有 i18next zh 语言提示。临时后端、Agent、Vite、浏览器页和测试容器均在验收后清理。

## 尚未开放

未知结果人工核对/占用解除、运行事件历史、Windows Agent 私有 ACL 安装和生命周期、完整运行环境预检、审批、文件/服务/IIS 部署写操作及回滚。Windows 仅沿用此前的原生只读采集验证，本轮不宣称完成 Windows Agent 端到端发布。
