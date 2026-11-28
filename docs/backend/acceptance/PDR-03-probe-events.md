# PDR-03 探测运行事件历史

日期：2026-11-18。分支 dev；schema 126、能力版本 106、beta0.12 源码候选。未提交、发布或部署。

## 交付范围

- 运行详情在同一事务读取当前状态和已持久化的事件链，按记录顺序展示时间线。
- 区分开始发送、实际回执、发送前取消、发送后停止等待、排队/分发超时、恢复隔离和人工解除占用，不推断远端已停止或部署就绪。
- 只返回运行内顺序、状态、固定原因及时间；全局事件 ID、内部请求、凭据、执行端身份和自由文本不进入事件响应。
- 当前单次探测最多四个事件；读取检查完整状态链、当前状态/原因及核对标记，异常返回冲突，不伪造或截断。
- 项目成员权限实时复查；资产撤权后状态过程可见，但资产、证据及核对说明保持隐藏。

## 验证范围

`TestProjectProbeEventsHTTP`：queued/running/succeeded、三种失败原因、重复完成不重复事件、发送前取消、排队过期、发送后未知及人工解除；时间回拨不重排；数据库大整数事件 ID 不外泄；查看者、非成员、跨项目和成员撤权；资产授权/撤权后的说明隐藏；缺失核对事件和超量事件拒绝。

`TestProjectProbeEventsRestoreAndExpiry`：分发超时、恢复前 queued/running 的不同处理路径，事件与恢复后的状态保持一致。

以下验证通过：

```sh
go test ./internal/application -run 'TestProjectProbe|TestAgentProbeBinding|TestR11RestoreQuarantine|TestR16RestoreServices' -count=1
go test ./internal/modules/projectrelease ./internal/platform/projectrunner ./internal/modules/backup -count=1
go vet ./internal/modules/projectrelease ./internal/application
npx tsc --noEmit -p tsconfig.app.json
npx vite build --mode production --outDir .local/pdr/probe-events-build --logLevel warn
node scripts/version.mjs --check
git -c core.safecrlf=false diff --check
```

application 所选探测、绑定及恢复回归 129.943 秒通过。生产构建仅有既有大块体积提示。schema 未变化，本轮不重复数据库迁移验收；schema 126 的升级与备份恢复结果见[人工核对验收](PDR-03-probe-reconciliation.md)。

浏览器在独立会话和临时后端验证：计划详情显示两条探测记录；已取消记录的时间线包含创建和发送前取消；人工解除记录包含创建、开始发送、结果无法确认、人工解除四步，状态仍为未知且原始结果未被覆盖。两条详情切换正确，页面无错误；控制台仅有既有 i18next zh 语言提示。临时测试后端、浏览器页、Vite、容器与构建输出均在验收后清理；未连接真实资产或执行远端命令。

全局文档生成检查仍被既有 `Missing official default provenance: mail-enabled` 阻断；本轮另外核对 M19 二十张表的唯一所有权、Inspect 端口及文档相对链接。

## 后续

Windows Agent 私有 ACL 安装、服务生命周期及真实远端部署/回滚；远端程序输出日志尚未接入，本时间线不冒充执行日志。
